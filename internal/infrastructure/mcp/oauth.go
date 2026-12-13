package mcp

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// AuthTimeout is how long goost waits for the user to finish signing in once
// the browser has been opened.
const AuthTimeout = 5 * time.Minute

// authHTTPTimeout bounds each request goost makes to an authorization server
// (metadata, registration, token exchange and refresh), so a stalled token
// endpoint cannot hang startup.
var authHTTPTimeout = 30 * time.Second

// errSignInUnavailable is returned when a server needs a sign-in that goost
// cannot start now (in -p mode, or after startup).
var errSignInUnavailable = errors.New("sign-in required: start goost without -p to sign in")

// oauthServer wires one HTTP server to auth.AuthorizationCodeHandler: a
// loopback redirect, the browser, and a SessionStore.
type oauthServer struct {
	name string
	key  string // server URL, the store key
	cfg  OAuthConfig
	port int
	opts *Options
	http *http.Client

	// lns hold the callback port from Connect until the probe ends, so the
	// redirect URL registered with the server stays ours.
	lns     []net.Listener
	srvOnce sync.Once
	srv     *http.Server
	mu      sync.Mutex
	pending chan callbackResult
	allow   *atomic.Bool // sign-in allowed: interactive and still starting up

	// onFetch is called when the browser flow starts, so Connect can extend
	// the probe deadline while the user signs in.
	onFetch func()
}

type callbackResult struct {
	res *auth.AuthorizationResult
	err error
}

// reserve binds the callback port now: the given one, or a free one.
// 127.0.0.1 is required; [::1] on the same port is best effort, because
// browsers may resolve localhost to either.
func (o *oauthServer) reserve() error {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(o.port)))
	if err != nil {
		return fmt.Errorf("listen for the OAuth callback on port %d: %w", o.port, err)
	}
	o.port = ln.Addr().(*net.TCPAddr).Port
	o.lns = []net.Listener{ln}
	if ln6, err := net.Listen("tcp", net.JoinHostPort("::1", strconv.Itoa(o.port))); err == nil {
		o.lns = append(o.lns, ln6)
	}
	return nil
}

// release frees the callback port. Sign-in is not allowed after Connect, so
// the port is not needed again.
func (o *oauthServer) release() {
	if o.srv != nil {
		o.srv.Close()
	}
	for _, ln := range o.lns {
		ln.Close()
	}
}

func (o *oauthServer) callback(w http.ResponseWriter, r *http.Request) {
	o.mu.Lock()
	ch := o.pending
	o.pending = nil
	o.mu.Unlock()
	if ch == nil {
		http.Error(w, "no sign-in is waiting for this callback", http.StatusBadRequest)
		return
	}
	q := r.URL.Query()
	msg := "sign-in finished. You can close this tab."
	if e := q.Get("error"); e != "" {
		ch <- callbackResult{err: fmt.Errorf("authorization denied: %s %s", e, q.Get("error_description"))}
		msg = "sign-in failed: " + e + ". You can close this tab."
	} else {
		ch <- callbackResult{res: &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}}
	}
	fmt.Fprintf(w, "<!doctype html><title>goost</title><p>%s: %s</p>", html.EscapeString(o.name), html.EscapeString(msg))
}

// origin identifies the .mcp.json oauth settings a session was made with, so
// changing clientId or scopes discards it.
func (o *oauthServer) origin() string {
	return o.cfg.ClientID + "|" + strings.Join(o.cfg.Scopes, " ")
}

// tokenContext carries the auth client for refreshes. It is never cancelled:
// the token source outlives the request that created it.
func (o *oauthServer) tokenContext(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), oauth2.HTTPClient, o.http)
}

func (o *oauthServer) redirectURL() string {
	return "http://localhost:" + strconv.Itoa(o.port) + "/callback"
}

// handler builds the SDK handler, seeded with the stored session if it still
// yields a token.
func (o *oauthServer) handler() (*auth.AuthorizationCodeHandler, []string, error) {
	var notices []string
	hc := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:              o.redirectURL(),
		AuthorizationCodeFetcher: o.fetch,
		RequestRefreshToken:      true,
		// A plain client with a timeout: never the server's header client, so
		// custom headers are not sent to the authorization server.
		Client: o.http,
		NewTokenSource: func(ctx context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			ctx = o.tokenContext(ctx)
			if err := o.save(cfg, tok); err != nil {
				o.opts.Notify(fmt.Sprintf("mcp server %q: signed in, but the token was not saved to %s (sign in again next start): %v", o.name, DefaultStoreName, err))
			}
			return o.saving(cfg.TokenSource(ctx, tok), cfg, tok), nil
		},
	}
	if o.cfg.ClientID != "" {
		hc.PreregisteredClient = &oauthex.ClientCredentials{ClientID: o.cfg.ClientID}
	} else {
		hc.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
			Metadata: &oauthex.ClientRegistrationMetadata{
				ClientName:              "goost",
				RedirectURIs:            []string{o.redirectURL()},
				GrantTypes:              []string{"authorization_code", "refresh_token"},
				ResponseTypes:           []string{"code"},
				TokenEndpointAuthMethod: "none",
			},
		}
	}
	if len(o.cfg.Scopes) > 0 {
		scopes := o.cfg.Scopes
		hc.ScopeFilter = func([]string) []string { return append([]string(nil), scopes...) }
	}
	if ts, err := o.restore(); err != nil {
		notices = append(notices, fmt.Sprintf("mcp server %q: stored sign-in not used: %v", o.name, err))
	} else if ts != nil {
		hc.InitialTokenSource = ts
	}
	h, err := auth.NewAuthorizationCodeHandler(hc)
	return h, notices, err
}

// restore returns a token source from the stored session, or nil when there
// is none. A session whose token can no longer be obtained (expired and not
// refreshable) is dropped, so the server's 401 starts a new sign-in instead
// of failing every request.
func (o *oauthServer) restore() (oauth2.TokenSource, error) {
	s, err := o.opts.Store.Load(o.key)
	if err != nil || s == nil || s.Token == nil {
		return nil, err
	}
	if s.Origin != o.origin() {
		return nil, errors.New("oauth settings in .mcp.json changed, signing in again")
	}
	cfg := s.config()
	ts := o.saving(cfg.TokenSource(o.tokenContext(context.Background()), s.Token), cfg, s.Token)
	if _, err := ts.Token(); err != nil {
		return nil, fmt.Errorf("refresh failed: %w", err)
	}
	return ts, nil
}

func (o *oauthServer) save(cfg *oauth2.Config, tok *oauth2.Token) error {
	s := newSession(cfg, tok)
	s.Origin = o.origin()
	return o.opts.Store.Save(o.key, s)
}

// saving wraps ts so every new access token (after a refresh) is stored too.
func (o *oauthServer) saving(ts oauth2.TokenSource, cfg *oauth2.Config, initial *oauth2.Token) oauth2.TokenSource {
	return &savingTokenSource{src: ts, last: initial.AccessToken, save: func(t *oauth2.Token) error { return o.save(cfg, t) }}
}

type savingTokenSource struct {
	mu   sync.Mutex
	src  oauth2.TokenSource
	last string
	save func(*oauth2.Token) error
}

func (s *savingTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tok, err := s.src.Token()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken != s.last {
		s.last = tok.AccessToken
		_ = s.save(tok) // a failed save only means signing in again next start
	}
	return tok, nil
}

// gatedHandler refuses to start a sign-in when it is not allowed, before the
// SDK discovers metadata or registers a client: otherwise every -p run against
// a server without a stored session would leave an unused client registration
// behind on the authorization server.
type gatedHandler struct {
	auth.OAuthHandler
	allow *atomic.Bool
}

func (g gatedHandler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	if !g.allow.Load() {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return errSignInUnavailable
	}
	return g.OAuthHandler.Authorize(ctx, req, resp)
}

// fetch runs the browser half of the authorization code flow: it listens on
// the loopback redirect, opens the authorization URL and waits for one
// callback.
func (o *oauthServer) fetch(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
	if !o.allow.Load() {
		return nil, errSignInUnavailable
	}
	if err := checkAuthURL(args.URL); err != nil {
		return nil, err
	}
	if o.onFetch != nil {
		o.onFetch()
	}

	ch := make(chan callbackResult, 1)
	o.mu.Lock()
	o.pending = ch
	o.mu.Unlock()
	defer func() {
		o.mu.Lock()
		o.pending = nil
		o.mu.Unlock()
	}()
	o.srvOnce.Do(func() {
		mux := http.NewServeMux()
		mux.HandleFunc("/callback", o.callback)
		o.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		for _, ln := range o.lns {
			go func() { _ = o.srv.Serve(ln) }()
		}
	})

	o.opts.Notify(fmt.Sprintf("mcp server %q needs sign-in at %s. Opening the browser; if it does not open, visit:\n%s", o.name, hostOf(args.URL), args.URL))
	if err := o.opts.OpenBrowser(args.URL); err != nil {
		o.opts.Notify(fmt.Sprintf("could not open a browser: %v", err))
	}

	select {
	case r := <-ch:
		return r.res, r.err
	case <-ctx.Done():
		return nil, fmt.Errorf("sign-in not finished: %w", ctx.Err())
	}
}

// checkAuthURL accepts only https, or http on a loopback host, so a planted
// configuration cannot send the browser to an arbitrary scheme.
func checkAuthURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("authorization URL: %w", err)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" {
		if h := u.Hostname(); h == "localhost" || net.ParseIP(h).IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("refusing authorization URL %q: want https", hostOf(raw))
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return raw
}

// OpenBrowser opens u with the platform's default handler.
func OpenBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Start()
}

func hasAuthorizationHeader(h map[string]string) bool {
	for k := range h {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}

package mcp_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
	"github.com/neokn/goost/internal/infrastructure/mcp"
)

// fakeOAuth is one httptest server acting as an OAuth-protected MCP server
// and its authorization server (DCR, PKCE, refresh).
type fakeOAuth struct {
	srv *httptest.Server

	mu         sync.Mutex
	valid      map[string]bool // access tokens the resource accepts
	issued     int
	refreshes  int
	registered []string      // redirect_uris from DCR
	authHits   []string      // "path X-Api-Key" for every non-/mcp request
	scopes     []string      // scope requested at authorize (seen by the fake browser)
	expiresIn  int           // lifetime of issued access tokens, default 3600
	hangToken  chan struct{} // when set, /token blocks until it is closed
}

func newFakeOAuth(t *testing.T) *fakeOAuth {
	f := &fakeOAuth{valid: map[string]bool{"static-token": true}, expiresIn: 3600}
	mcpHandler := sdkmcp.NewStreamableHTTPHandler(pingServer, nil)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		if r.URL.Path == "/mcp" {
			f.mu.Lock()
			ok := f.valid[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
			f.mu.Unlock()
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+base+`/.well-known/oauth-protected-resource/mcp"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mcpHandler.ServeHTTP(w, r)
			return
		}
		f.mu.Lock()
		f.authHits = append(f.authHits, r.URL.Path+" "+r.Header.Get("X-Api-Key"))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			fmt.Fprintf(w, `{"resource": %q, "authorization_servers": [%q], "scopes_supported": ["ping:read", "ping:admin"]}`, base+"/mcp", base)
		case "/.well-known/oauth-authorization-server":
			fmt.Fprintf(w, `{"issuer": %q, "authorization_endpoint": %q, "token_endpoint": %q, "registration_endpoint": %q,
				"code_challenge_methods_supported": ["S256"], "scopes_supported": ["ping:read", "ping:admin", "offline_access"]}`,
				base, base+"/authorize", base+"/token", base+"/register")
		case "/register":
			var md struct {
				RedirectURIs []string `json:"redirect_uris"`
			}
			_ = json.NewDecoder(r.Body).Decode(&md)
			f.mu.Lock()
			f.registered = md.RedirectURIs
			f.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"client_id": "dyn-client", "redirect_uris": %q, "token_endpoint_auth_method": "none"}`, md.RedirectURIs)
		case "/token":
			f.mu.Lock()
			hang := f.hangToken
			f.mu.Unlock()
			if hang != nil {
				select {
				case <-hang:
				case <-r.Context().Done():
				}
				return
			}
			_ = r.ParseForm()
			grant := r.PostForm.Get("grant_type")
			if grant == "authorization_code" && (r.PostForm.Get("code") != "good-code" || r.PostForm.Get("code_verifier") == "") {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			if grant == "refresh_token" && r.PostForm.Get("refresh_token") != "rt" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			f.mu.Lock()
			f.issued++
			if grant == "refresh_token" {
				f.refreshes++
			}
			at := fmt.Sprintf("at-%d", f.issued)
			f.valid[at] = true
			exp := f.expiresIn
			f.mu.Unlock()
			fmt.Fprintf(w, `{"access_token": %q, "token_type": "Bearer", "refresh_token": "rt", "expires_in": %d}`, at, exp)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// browser plays the user: it follows the authorization URL straight to the
// loopback redirect with the given code, echoing (or tampering with) state.
func (f *fakeOAuth) browser(t *testing.T, opened *int, tamperState bool) func(string) error {
	return func(raw string) error {
		*opened++
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		q := u.Query()
		f.mu.Lock()
		f.scopes = strings.Fields(q.Get("scope"))
		f.mu.Unlock()
		state := q.Get("state")
		if tamperState {
			state = "forged"
		}
		go func() {
			resp, err := http.Get(q.Get("redirect_uri") + "?code=good-code&state=" + url.QueryEscape(state))
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
}

func (f *fakeOAuth) config(t *testing.T, extra string) mcp.Config {
	t.Helper()
	body := fmt.Sprintf(`{"mcpServers": {"remote": {"type": "http", "url": %q, "headers": {"X-Api-Key": "resource-only"}%s}}}`, f.srv.URL+"/mcp", extra)
	cfg, err := mcp.ParseConfig([]byte(body), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func callPing(t *testing.T, ts tool.Toolset) string {
	t.Helper()
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			return adktest.ToolCallResponse("c1", "ping", map[string]any{"text": "hi"}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("done"), nil },
	}}
	ag, err := adk.New(t.Context(), llm, adk.Options{Toolsets: []tool.Toolset{ts}})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	if err := ag.Send(t.Context(), "ping", func(ev assistant.Event) error {
		for _, r := range ev.ToolResults {
			got += fmt.Sprint(r.Response)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestOAuthSignInStoreAndRestore(t *testing.T) {
	f := newFakeOAuth(t)
	store := &mcp.MemoryStore{}
	opened := 0
	opts := mcp.Options{Interactive: true, Store: store, OpenBrowser: f.browser(t, &opened, false)}

	ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := callPing(t, ts); !strings.Contains(got, "pong:hi") {
		t.Fatalf("tool result after sign-in = %q", got)
	}
	ts.Close()
	if opened != 1 {
		t.Fatalf("browser opened %d times, want 1", opened)
	}
	f.mu.Lock()
	if len(f.registered) != 1 || !strings.HasPrefix(f.registered[0], "http://localhost:") || !strings.HasSuffix(f.registered[0], "/callback") {
		t.Errorf("registered redirect_uris = %v", f.registered)
	}
	for _, h := range f.authHits {
		if strings.HasSuffix(h, "resource-only") {
			t.Errorf("the server's custom header reached the authorization server: %s", h)
		}
	}
	f.mu.Unlock()
	sess, _ := store.Load(f.srv.URL + "/mcp")
	if sess == nil || sess.ClientID != "dyn-client" || sess.Token.RefreshToken != "rt" {
		t.Fatalf("stored session = %+v", sess)
	}

	// Second start: the stored token is used, no browser.
	ts, errs = mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	if got := callPing(t, ts); !strings.Contains(got, "pong:hi") {
		t.Fatalf("tool result with stored token = %q", got)
	}
	ts.Close()
	if opened != 1 {
		t.Fatalf("browser opened again (%d) despite a stored token", opened)
	}

	// Expired token: refreshed without the browser, and the new one is stored.
	sess.Token.Expiry = time.Now().Add(-time.Hour)
	old := sess.Token.AccessToken
	_ = store.Save(f.srv.URL+"/mcp", sess)
	ts, errs = mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	defer ts.Close()
	if got := callPing(t, ts); !strings.Contains(got, "pong:hi") {
		t.Fatalf("tool result after refresh = %q", got)
	}
	again, _ := store.Load(f.srv.URL + "/mcp")
	f.mu.Lock()
	refreshes := f.refreshes
	f.mu.Unlock()
	if opened != 1 || refreshes != 1 || again.Token.AccessToken == old {
		t.Fatalf("opened %d refreshes %d stored %q (old %q): want a stored refresh without the browser", opened, refreshes, again.Token.AccessToken, old)
	}
}

func TestOAuthScopesAndPreregisteredClient(t *testing.T) {
	f := newFakeOAuth(t)
	opened := 0
	opts := mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, false)}
	ts, errs := mcp.Connect(t.Context(), f.config(t, `, "oauth": {"clientId": "pre-client", "scopes": "ping:read"}`), t.TempDir(), opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	defer ts.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.registered) != 0 {
		t.Errorf("a pre-registered client must not register dynamically: %v", f.registered)
	}
	got := slices.Sorted(slices.Values(f.scopes))
	if strings.Join(got, " ") != "offline_access ping:read" {
		t.Errorf("requested scopes = %v, want the pinned scope plus offline_access", f.scopes)
	}
}

func TestOAuthRefusals(t *testing.T) {
	t.Run("non-interactive skips the server", func(t *testing.T) {
		f := newFakeOAuth(t)
		opened := 0
		ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), mcp.Options{Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, false)})
		defer ts.Close()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "sign-in required") || opened != 0 || len(ts.Servers()) != 0 {
			t.Fatalf("errs %v opened %d servers %v", errs, opened, ts.Servers())
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.registered) != 0 || len(f.authHits) != 0 {
			t.Fatalf("a refused sign-in still contacted the authorization server: %v", f.authHits)
		}
	})
	t.Run("forged state is rejected", func(t *testing.T) {
		f := newFakeOAuth(t)
		opened := 0
		ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, true)})
		defer ts.Close()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "state mismatch") {
			t.Fatalf("errs = %v, want a state mismatch", errs)
		}
	})
	t.Run("static Authorization header skips OAuth", func(t *testing.T) {
		f := newFakeOAuth(t)
		opened := 0
		body := fmt.Sprintf(`{"mcpServers": {"remote": {"type": "http", "url": %q, "headers": {"Authorization": "Bearer static-token"}}}}`, f.srv.URL+"/mcp")
		cfg, err := mcp.ParseConfig([]byte(body), func(string) (string, bool) { return "", false })
		if err != nil {
			t.Fatal(err)
		}
		ts, errs := mcp.Connect(t.Context(), cfg, t.TempDir(), mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, false)})
		defer ts.Close()
		if len(errs) != 0 || opened != 0 || !strings.Contains(callPing(t, ts), "pong:hi") {
			t.Fatalf("errs %v opened %d", errs, opened)
		}
	})
	t.Run("rejected static Authorization header does not fall back to OAuth", func(t *testing.T) {
		f := newFakeOAuth(t)
		opened := 0
		body := fmt.Sprintf(`{"mcpServers": {"remote": {"type": "http", "url": %q, "headers": {"authorization": "Bearer revoked"}}}}`, f.srv.URL+"/mcp")
		cfg, err := mcp.ParseConfig([]byte(body), func(string) (string, bool) { return "", false })
		if err != nil {
			t.Fatal(err)
		}
		ts, errs := mcp.Connect(t.Context(), cfg, t.TempDir(), mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, false)})
		defer ts.Close()
		if len(errs) != 1 || opened != 0 {
			t.Fatalf("errs %v opened %d: want the server skipped without a browser", errs, opened)
		}
	})
	t.Run("denied consent is an error", func(t *testing.T) {
		f := newFakeOAuth(t)
		deny := func(raw string) error {
			u, _ := url.Parse(raw)
			go func() {
				resp, err := http.Get(u.Query().Get("redirect_uri") + "?error=access_denied&state=" + url.QueryEscape(u.Query().Get("state")))
				if err == nil {
					resp.Body.Close()
				}
			}()
			return nil
		}
		ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: deny, ProbeTimeout: 5 * time.Second})
		defer ts.Close()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "authorization denied: access_denied") {
			t.Fatalf("errs = %v", errs)
		}
	})
	t.Run("401 after startup only skips the server", func(t *testing.T) {
		f := newFakeOAuth(t)
		opened := 0
		ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), mcp.Options{Interactive: true, Store: &mcp.MemoryStore{}, OpenBrowser: f.browser(t, &opened, false)})
		if len(errs) != 0 {
			t.Fatal(errs)
		}
		defer ts.Close()
		f.mu.Lock()
		f.valid = map[string]bool{} // revoke everything
		f.mu.Unlock()
		tools, err := mcp.ToolNames(t.Context(), ts)
		if err != nil || len(tools) != 0 || opened != 1 {
			t.Fatalf("tools %d err %v opened %d: want the server skipped without a new sign-in", len(tools), err, opened)
		}
		if p := ts.Problems(); len(p) != 1 || !strings.Contains(p[0], `"remote" skipped`) {
			t.Fatalf("problems = %v", p)
		}
	})
	t.Run("unsupported oauth keys skip the server", func(t *testing.T) {
		f := newFakeOAuth(t)
		ts, errs := mcp.Connect(t.Context(), f.config(t, `, "oauth": {"authServerMetadataUrl": "https://auth.example/.well-known/x"}`), t.TempDir(), mcp.Options{Store: &mcp.MemoryStore{}})
		defer ts.Close()
		if len(errs) != 1 || !strings.Contains(errs[0].Error(), "authServerMetadataUrl") {
			t.Fatalf("errs = %v", errs)
		}
	})
}

// A token from the browser sign-in must keep refreshing after Connect returns
// (the probe context is cancelled by then).
func TestOAuthRefreshAfterSignInInSameSession(t *testing.T) {
	f := newFakeOAuth(t)
	f.expiresIn = 11 // oauth2 treats a token as expired 10s early
	store := &mcp.MemoryStore{}
	opened := 0
	ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), mcp.Options{Interactive: true, Store: store, OpenBrowser: f.browser(t, &opened, false)})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	defer ts.Close()
	time.Sleep(2 * time.Second)
	if got := callPing(t, ts); !strings.Contains(got, "pong:hi") {
		t.Fatalf("tool result after expiry = %q (problems %v)", got, ts.Problems())
	}
	f.mu.Lock()
	refreshes := f.refreshes
	f.mu.Unlock()
	sess, _ := store.Load(f.srv.URL + "/mcp")
	if refreshes != 1 || opened != 1 || sess.Token.AccessToken != "at-2" {
		t.Fatalf("refreshes %d opened %d stored %q: want one stored refresh, no new sign-in", refreshes, opened, sess.Token.AccessToken)
	}
}

// A stalled token endpoint while restoring a stored session must not hang
// startup: that server is skipped, the others connect.
func TestOAuthStalledTokenEndpointSkipsOnlyThatServer(t *testing.T) {
	defer mcp.SetAuthHTTPTimeout(300 * time.Millisecond)()
	f := newFakeOAuth(t)
	store := &mcp.MemoryStore{}
	key := f.srv.URL + "/mcp"
	_ = store.Save(key, &mcp.Session{ClientID: "dyn-client", TokenURL: f.srv.URL + "/token", Origin: "|",
		Token: &oauth2.Token{AccessToken: "old", RefreshToken: "rt", Expiry: time.Now().Add(-time.Hour)}})
	hang := make(chan struct{})
	defer close(hang)
	f.hangToken = hang
	body := fmt.Sprintf(`{"mcpServers": {"remote": {"type": "http", "url": %q}, "static": {"type": "http", "url": %q, "headers": {"Authorization": "Bearer static-token"}}}}`, key, key)
	cfg, err := mcp.ParseConfig([]byte(body), func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ts, errs := mcp.Connect(t.Context(), cfg, t.TempDir(), mcp.Options{Store: store})
	defer ts.Close()
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("Connect took %v", d)
	}
	if got := ts.Servers(); len(got) != 1 || got[0] != "static" {
		t.Fatalf("connected %v errs %v: want only the static server", got, errs)
	}
}

// Changing clientId or scopes in .mcp.json discards the stored session.
func TestOAuthChangedSettingsSignInAgain(t *testing.T) {
	f := newFakeOAuth(t)
	store := &mcp.MemoryStore{}
	opened := 0
	opts := mcp.Options{Interactive: true, Store: store, OpenBrowser: f.browser(t, &opened, false)}
	ts, errs := mcp.Connect(t.Context(), f.config(t, ""), t.TempDir(), opts)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	ts.Close()
	ts, _ = mcp.Connect(t.Context(), f.config(t, `, "oauth": {"scopes": "ping:read"}`), t.TempDir(), opts)
	ts.Close()
	if opened != 2 {
		t.Fatalf("browser opened %d times, want a new sign-in after the scopes changed", opened)
	}
}

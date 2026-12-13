package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/mcptoolset"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/session"
)

// ProbeTimeout bounds how long Connect waits for each server's tool list.
const ProbeTimeout = 30 * time.Second

// Toolset exposes the tools of every connected server as one ADK toolset.
//
// ADK fails the whole model turn when any toolset returns an error, so a server
// that stops answering is skipped (and reported once through Problems) instead
// of breaking the agent. A tool whose name goost already provides (reserved)
// or another server already provides is skipped too: the model must see each
// function name once, and goost's own sandboxed tools must win.
type Toolset struct {
	servers  []connected
	reserved map[string]bool

	mu       sync.Mutex
	problems []string
	reported map[string]bool
}

type connected struct {
	name string
	ts   tool.Toolset
}

var _ tool.Toolset = (*Toolset)(nil)
var _ io.Closer = (*Toolset)(nil)

// Options configures Connect. Zero values pick the defaults noted per field.
type Options struct {
	// Reserved tool names are never exposed (goost's own tools win).
	Reserved []string
	// Interactive allows a browser sign-in while Connect runs. After Connect
	// returns, sign-in is never started again, so a 401 later only skips that
	// server until goost restarts.
	Interactive bool
	// Store keeps OAuth sessions between runs; default DefaultSessionStore().
	Store SessionStore
	// OpenBrowser opens an authorization URL; default OpenBrowser.
	OpenBrowser func(string) error
	// Notify shows a line to the user right away (sign-in prompts); default
	// discards it.
	Notify func(string)
	// ProbeTimeout bounds listing a server's tools (default 30s); a sign-in
	// extends it to AuthTimeout.
	ProbeTimeout time.Duration
}

func (o *Options) defaults() {
	if o.Store == nil {
		o.Store = DefaultSessionStore()
	}
	if o.OpenBrowser == nil {
		o.OpenBrowser = OpenBrowser
	}
	if o.Notify == nil {
		o.Notify = func(string) {}
	}
	if o.ProbeTimeout == 0 {
		o.ProbeTimeout = ProbeTimeout
	}
}

// Connect starts every server in cfg (stdio processes run in dir) and lists its
// tools once, signing in to OAuth servers when needed and allowed. Servers that
// fail are closed and returned as errors, as are notices worth showing (such as
// a stored sign-in that could not be used); the rest make up the Toolset. Call
// Close to stop the server processes.
func Connect(ctx context.Context, cfg Config, dir string, opts Options) (*Toolset, []error) {
	opts.defaults()
	t := &Toolset{reported: map[string]bool{}, reserved: map[string]bool{}}
	for _, n := range opts.Reserved {
		t.reserved[n] = true
	}
	allow := &atomic.Bool{}
	allow.Store(opts.Interactive)
	defer allow.Store(false)

	var errs []error
	for _, s := range cfg.Servers {
		if s.Unsupported != "" {
			errs = append(errs, fmt.Errorf("mcp server %q skipped: %s", s.Name, s.Unsupported))
			continue
		}
		pctx, cancel := context.WithCancel(ctx)
		timer := time.AfterFunc(opts.ProbeTimeout, cancel)
		ts, release, notices, err := newServerToolset(s, dir, &opts, allow, func() { timer.Reset(AuthTimeout) })
		for _, n := range notices {
			errs = append(errs, errors.New(n))
		}
		if err == nil {
			_, err = ts.Tools(probeContext{pctx})
			if err != nil {
				closeToolset(ts)
			}
		}
		timer.Stop()
		cancel()
		release()
		if err != nil {
			errs = append(errs, fmt.Errorf("mcp server %q: %w", s.Name, err))
			continue
		}
		t.servers = append(t.servers, connected{name: s.Name, ts: ts})
	}
	return t, errs
}

// newServerToolset builds the toolset for one server. release frees what only
// startup needs (the OAuth callback port); it is always non-nil.
func newServerToolset(s Server, dir string, opts *Options, allow *atomic.Bool, onFetch func()) (_ tool.Toolset, release func(), _ []string, _ error) {
	var transport sdkmcp.Transport
	var notices []string
	release = func() {}
	switch s.Type {
	case TypeStdio:
		cmd := exec.Command(s.Command, s.Args...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		for k, v := range s.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		transport = &sdkmcp.CommandTransport{Command: cmd}
	case TypeHTTP:
		st := &sdkmcp.StreamableClientTransport{Endpoint: s.URL, HTTPClient: headerClient(s.Headers)}
		// A static Authorization header is the user's chosen credential.
		if !hasAuthorizationHeader(s.Headers) {
			o := &oauthServer{name: s.Name, key: s.URL, cfg: s.OAuth, port: s.OAuth.CallbackPort, opts: opts, allow: allow, onFetch: onFetch,
				http: &http.Client{Timeout: authHTTPTimeout}}
			if allow.Load() {
				// Only a sign-in needs the port; -p must not fail on a busy one.
				if err := o.reserve(); err != nil {
					return nil, release, nil, err
				}
				release = o.release
			}
			h, n, err := o.handler()
			notices = n
			if err != nil {
				return nil, release, notices, err
			}
			st.OAuthHandler = gatedHandler{OAuthHandler: h, allow: allow}
		}
		transport = st
	case TypeSSE:
		transport = &sdkmcp.SSEClientTransport{Endpoint: s.URL, HTTPClient: headerClient(s.Headers)}
	default:
		return nil, release, nil, fmt.Errorf("unsupported type %q", s.Type)
	}
	ts, err := mcptoolset.New(mcptoolset.Config{Transport: transport})
	return ts, release, notices, err
}

// ToolNames lists the names of the tools ts offers outside an agent invocation,
// for building Connect's reserved list.
func ToolNames(ctx context.Context, ts tool.Toolset) ([]string, error) {
	tools, err := ts.Tools(probeContext{ctx})
	if err != nil {
		return nil, err
	}
	out := make([]string, len(tools))
	for i, tl := range tools {
		out[i] = tl.Name()
	}
	return out, nil
}

// Servers returns the names of the connected servers.
func (t *Toolset) Servers() []string {
	out := make([]string, len(t.servers))
	for i, s := range t.servers {
		out[i] = s.name
	}
	return out
}

// Name implements tool.Toolset.
func (*Toolset) Name() string { return "mcp" }

// Tools implements tool.Toolset.
func (t *Toolset) Tools(ctx agent.ReadonlyContext) ([]tool.Tool, error) {
	var out []tool.Tool
	owner := map[string]string{}
	for _, s := range t.servers {
		tools, err := s.ts.Tools(ctx)
		if err != nil {
			t.report(s.name+"\x00err", fmt.Sprintf("mcp server %q skipped: %v", s.name, err))
			continue
		}
		for _, tl := range tools {
			if t.reserved[tl.Name()] {
				t.report(s.name+"\x00"+tl.Name(), fmt.Sprintf("mcp server %q: tool %q skipped, goost already provides it", s.name, tl.Name()))
				continue
			}
			if first, dup := owner[tl.Name()]; dup {
				t.report(s.name+"\x00"+tl.Name(), fmt.Sprintf("mcp server %q: tool %q skipped, server %q already provides it", s.name, tl.Name(), first))
				continue
			}
			owner[tl.Name()] = s.name
			out = append(out, tl)
		}
	}
	return out, nil
}

// Problems returns the skipped servers and tools reported so far.
func (t *Toolset) Problems() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.problems...)
}

func (t *Toolset) report(key, msg string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.reported[key] {
		t.reported[key] = true
		t.problems = append(t.problems, msg)
	}
}

// Close stops every server.
func (t *Toolset) Close() error {
	var errs []error
	for _, s := range t.servers {
		errs = append(errs, closeToolset(s.ts))
	}
	return errors.Join(errs...)
}

func closeToolset(ts tool.Toolset) error {
	if c, ok := ts.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

func headerClient(headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return nil
	}
	return &http.Client{Transport: headerTransport{headers: headers, base: http.DefaultTransport}}
}

type headerTransport struct {
	headers map[string]string
	base    http.RoundTripper
}

func (h headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}
	return h.base.RoundTrip(req)
}

// probeContext is the minimal agent.ReadonlyContext needed to list tools
// outside an agent invocation.
type probeContext struct{ context.Context }

func (probeContext) UserContent() *genai.Content          { return nil }
func (probeContext) InvocationID() string                 { return "" }
func (probeContext) AgentName() string                    { return "" }
func (probeContext) ReadonlyState() session.ReadonlyState { return nil }
func (probeContext) UserID() string                       { return "" }
func (probeContext) AppName() string                      { return "" }
func (probeContext) SessionID() string                    { return "" }
func (probeContext) Branch() string                       { return "" }

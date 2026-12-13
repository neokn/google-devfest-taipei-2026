package mcp_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
	"github.com/neokn/goost/internal/infrastructure/mcp"
)

type pingIn struct {
	Text string `json:"text"`
}

func pingServer(*http.Request) *sdkmcp.Server {
	s := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "ping", Version: "v0"}, nil)
	sdkmcp.AddTool(s, &sdkmcp.Tool{Name: "ping", Description: "replies pong"},
		func(_ context.Context, _ *sdkmcp.CallToolRequest, in pingIn) (*sdkmcp.CallToolResult, any, error) {
			return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "pong:" + in.Text}}}, nil, nil
		})
	return s
}

// TestRemoteTransportsRoundTrip covers http and sse servers from .mcp.json:
// headers are expanded and sent, and the tool still answers after Connect has
// returned (its probe context is cancelled by then).
func TestRemoteTransportsRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		typ     string
		handler http.Handler
	}{
		{"http", sdkmcp.NewStreamableHTTPHandler(pingServer, nil)},
		{"sse", sdkmcp.NewSSEHandler(pingServer, nil)},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			var mu sync.Mutex
			var auth []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				auth = append(auth, r.Header.Get("Authorization"))
				mu.Unlock()
				tc.handler.ServeHTTP(w, r)
			}))
			defer srv.Close()

			t.Setenv("PING_TOKEN", "s3cret")
			body := fmt.Sprintf(`{"mcpServers": {"remote": {"type": %q, "url": %q, "headers": {"Authorization": "Bearer ${PING_TOKEN}"}}}}`, tc.typ, srv.URL)
			cfg, err := mcp.ParseConfig([]byte(body), func(k string) (string, bool) { return map[string]string{"PING_TOKEN": "s3cret"}[k], k == "PING_TOKEN" })
			if err != nil {
				t.Fatal(err)
			}
			ts, errs := mcp.Connect(t.Context(), cfg, t.TempDir(), mcp.Options{Store: &mcp.MemoryStore{}})
			if len(errs) != 0 {
				t.Fatal(errs)
			}
			defer ts.Close()

			llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
				func(*model.LLMRequest) (*model.LLMResponse, error) {
					return adktest.ToolCallResponse("c1", "ping", map[string]any{"text": "hi"}), nil
				},
				func(*model.LLMRequest) (*model.LLMResponse, error) {
					return adktest.TextResponse("done"), nil
				},
			}}
			ag, err := adk.New(t.Context(), llm, adk.Options{Toolsets: []tool.Toolset{ts}})
			if err != nil {
				t.Fatal(err)
			}
			var got string
			err = ag.Send(t.Context(), "ping", func(ev assistant.Event) error {
				for _, r := range ev.ToolResults {
					got += fmt.Sprint(r.Response)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, "pong:hi") {
				t.Fatalf("tool result = %q", got)
			}
			if p := ts.Problems(); len(p) != 0 {
				t.Fatalf("problems = %v", p)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, a := range auth {
				if a != "Bearer s3cret" {
					t.Fatalf("request without the configured header: %q (all: %v)", a, auth)
				}
			}
		})
	}
}

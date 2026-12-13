package mcp

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// The test binary doubles as a stdio MCP server: with GOOST_MCP_TEST_TOOLS set
// it serves one echo tool per comma-separated name and exits.
func TestMain(m *testing.M) {
	if names := os.Getenv("GOOST_MCP_TEST_TOOLS"); names != "" {
		serveTestTools(strings.Split(names, ","))
		return
	}
	os.Exit(m.Run())
}

type echoIn struct {
	Text string `json:"text"`
}

func serveTestTools(names []string) {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "test", Version: "v0"}, nil)
	for _, n := range names {
		prefix := n + ":"
		sdkmcp.AddTool(server, &sdkmcp.Tool{Name: n, Description: "echo"},
			func(ctx context.Context, req *sdkmcp.CallToolRequest, in echoIn) (*sdkmcp.CallToolResult, any, error) {
				return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: prefix + in.Text + ":" + os.Getenv("GOOST_MCP_TEST_ENV")}}}, nil, nil
			})
	}
	_ = server.Run(context.Background(), &sdkmcp.StdioTransport{})
}

func testServer(t *testing.T, name, tools string) Server {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return Server{Name: name, Type: TypeStdio, Command: exe, Env: map[string]string{"GOOST_MCP_TEST_TOOLS": tools, "GOOST_MCP_TEST_ENV": "from-config"}}
}

func toolNames(t *testing.T, ts *Toolset) []string {
	t.Helper()
	tools, err := ts.Tools(probeContext{t.Context()})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, tl := range tools {
		out = append(out, tl.Name())
	}
	return out
}

func TestConnectSkipsBrokenServersAndDuplicateTools(t *testing.T) {
	cfg := Config{Servers: []Server{
		testServer(t, "alpha", "greet,shared,read_file"),
		{Name: "broken", Type: TypeStdio, Command: "/nonexistent/mcp-server"},
		testServer(t, "beta", "shared,farewell"),
	}}
	ts, errs := Connect(t.Context(), cfg, t.TempDir(), Options{Reserved: []string{"read_file"}})
	t.Cleanup(func() { _ = ts.Close() })

	if len(errs) != 1 || !strings.Contains(errs[0].Error(), `"broken"`) {
		t.Fatalf("errs = %v, want one for broken", errs)
	}
	if got := strings.Join(ts.Servers(), ","); got != "alpha,beta" {
		t.Fatalf("servers = %s", got)
	}
	got := toolNames(t, ts)
	if !slices.Equal(got, []string{"greet", "shared", "farewell"}) {
		t.Fatalf("tools = %v, want beta's shared skipped", got)
	}
	if p := ts.Problems(); len(p) != 2 || !strings.Contains(p[0], `"read_file" skipped, goost already provides it`) || !strings.Contains(p[1], `"shared"`) {
		t.Fatalf("problems = %v", p)
	}
	toolNames(t, ts) // a second turn must not report them again
	if len(ts.Problems()) != 2 {
		t.Fatalf("problems repeated: %v", ts.Problems())
	}
}

func TestConnectedServerSurvivesStoppedPeer(t *testing.T) {
	ts, errs := Connect(t.Context(), Config{Servers: []Server{
		testServer(t, "alpha", "greet"),
		testServer(t, "beta", "farewell"),
	}}, t.TempDir(), Options{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	t.Cleanup(func() { _ = ts.Close() })
	// Stop beta's process: the toolset must keep serving alpha's tools.
	if err := closeToolset(ts.servers[1].ts); err != nil {
		t.Fatal(err)
	}
	if got := toolNames(t, ts); !slices.Equal(got, []string{"greet"}) {
		t.Fatalf("tools = %v, want only greet", got)
	}
	if p := ts.Problems(); len(p) != 1 || !strings.Contains(p[0], `"beta" skipped`) {
		t.Fatalf("problems = %v", p)
	}
}

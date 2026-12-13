package mcp_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
	"github.com/neokn/goost/internal/infrastructure/mcp"
)

// TestConfigRoundTrip loads a .mcp.json from a temp workspace, connects its
// stdio server (this test binary, see TestMain) and drives one tool call
// through the ADK agent loop.
func TestConfigRoundTrip(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOST_TEST_EXE", exe)
	dir := t.TempDir()
	body := `{"mcpServers": {"echo": {"command": "${GOOST_TEST_EXE}", "env": {"GOOST_MCP_TEST_TOOLS": "echo", "GOOST_MCP_TEST_ENV": "from-config"}}}}`
	if err := os.WriteFile(filepath.Join(dir, mcp.ConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := mcp.LoadConfig(filepath.Join(dir, mcp.ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	ts, errs := mcp.Connect(t.Context(), cfg, dir, mcp.Options{})
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	defer ts.Close()

	var sawTool bool
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			_, sawTool = req.Tools["echo"]
			return adktest.ToolCallResponse("c1", "echo", map[string]any{"text": "hi"}), nil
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
	err = ag.Send(t.Context(), "echo hi", func(ev assistant.Event) error {
		for _, r := range ev.ToolResults {
			if r.Name == "echo" {
				got = fmt.Sprint(r.Response)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawTool {
		t.Fatal("echo was not offered to the model")
	}
	if !strings.Contains(got, "echo:hi:from-config") {
		t.Fatalf("tool result = %q, want the server's echo with env from .mcp.json", got)
	}
}

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/adk/v2/model"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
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
		sdkmcp.AddTool(server, &sdkmcp.Tool{Name: n, Description: "echo"},
			func(ctx context.Context, req *sdkmcp.CallToolRequest, in echoIn) (*sdkmcp.CallToolResult, any, error) {
				return &sdkmcp.CallToolResult{Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: in.Text}}}, nil, nil
			})
	}
	_ = server.Run(context.Background(), &sdkmcp.StdioTransport{})
}

func TestInitRuntimeToolsRegistersUniqueSandboxTools(t *testing.T) {
	rt, err := initRuntimeTools(t.TempDir())
	if err != nil {
		t.Fatalf("initRuntimeTools failed: %v", err)
	}
	defer func() {
		if err := rt.closeFn(); err != nil {
			t.Errorf("closeFn failed: %v", err)
		}
	}()

	got := make(map[string]int, len(rt.tools))
	for _, tl := range rt.tools {
		got[tl.Name()]++
	}

	want := []string{"list_files", "edit_file", "read_file", "write_file", "run_shell"}
	if len(got) != len(want) {
		t.Fatalf("tool set = %v, want %v", got, want)
	}
	for _, name := range want {
		if got[name] != 1 {
			t.Fatalf("tool %q count = %d, want 1", name, got[name])
		}
	}
}

func TestAttachSkillsRegistersSkillToolsetWhenPresent(t *testing.T) {
	dir := t.TempDir()
	rt, err := initRuntimeTools(dir)
	if err != nil {
		t.Fatalf("initRuntimeTools failed: %v", err)
	}
	defer rt.closeFn()

	// Without a skills/ directory, attachSkills succeeds with no toolset.
	if err := attachSkills(context.Background(), rt, ""); err != nil {
		t.Fatalf("attachSkills (empty) failed: %v", err)
	}
	if len(rt.toolsets) != 0 {
		t.Fatalf("toolsets = %d, want 0", len(rt.toolsets))
	}

	// Create a valid skill under skills/ and re-attach.
	skillDir := filepath.Join(dir, "skills", "demo-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillMD := "---\nname: demo-skill\ndescription: Demo skill for tests.\n---\n# Demo\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := attachSkills(context.Background(), rt, ""); err != nil {
		t.Fatalf("attachSkills (with skill) failed: %v", err)
	}
	if len(rt.toolsets) != 1 {
		t.Fatalf("toolsets = %d, want 1", len(rt.toolsets))
	}
	list, err := rt.skills.List(context.Background())
	if err != nil {
		t.Fatalf("skills.List failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "demo-skill" {
		t.Fatalf("skills = %+v, want demo-skill", list)
	}
}

func TestAttachMCPReadsWorkspaceConfig(t *testing.T) {
	dir := t.TempDir()
	rt, err := initRuntimeTools(dir)
	if err != nil {
		t.Fatalf("initRuntimeTools failed: %v", err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })

	notices, err := attachMCP(t.Context(), rt, false)
	if err != nil || len(notices) != 0 || len(rt.toolsets) != 0 {
		t.Fatalf("without .mcp.json: notices %v err %v toolsets %d, want nothing", notices, err, len(rt.toolsets))
	}

	cfg := filepath.Join(dir, ".mcp.json")
	if err := os.WriteFile(cfg, []byte(`{"mcpServers": {"x": {"type": "websocket", "url": "ws://x"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := attachMCP(t.Context(), rt, false); err == nil {
		t.Fatal("an invalid .mcp.json must stop startup")
	}

	if err := os.WriteFile(cfg, []byte(`{"mcpServers": {"broken": {"command": "/nonexistent/server"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	notices, err = attachMCP(t.Context(), rt, false)
	if err != nil {
		t.Fatalf("a broken server must not stop startup: %v", err)
	}
	if len(notices) != 1 || !strings.Contains(notices[0], `"broken"`) {
		t.Fatalf("notices = %v, want one for the broken server", notices)
	}
}

func TestReservedToolNamesCoverBuiltinsAndSkills(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: demo\ndescription: Demo skill for tests.\n---\n\nDo nothing.\n"
	if err := os.WriteFile(filepath.Join(dir, "skills", "demo", "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := initRuntimeTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })
	if err := attachSkills(t.Context(), rt, ""); err != nil {
		t.Fatal(err)
	}
	names, err := reservedToolNames(t.Context(), rt)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"read_file", "write_file", "run_shell", "load_skill"} {
		if !slices.Contains(names, want) {
			t.Errorf("reserved %v missing %s", names, want)
		}
	}
}

// writeMCPConfig points .mcp.json at this test binary acting as a server that
// exposes the comma-separated tool names.
func writeMCPConfig(t *testing.T, dir, tools string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOST_TEST_EXE", exe)
	body := `{"mcpServers": {"fake": {"command": "${GOOST_TEST_EXE}", "env": {"GOOST_MCP_TEST_TOOLS": "` + tools + `"}}}}`
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// firstTurnTools runs one user turn through the real wiring (rootOptions over
// rt's tools and toolsets) and returns the names of the tools the model was
// offered on its first turn. It fails the test when the turn fails.
func firstTurnTools(t *testing.T, rt *runtimeTools) []string {
	t.Helper()
	var seen []string
	llm := &adktest.ScriptedLLM{ModelName: "gemini-test", Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			for name := range req.Tools {
				seen = append(seen, name)
			}
			return adktest.TextResponse("ok"), nil
		},
	}}
	ag, err := adk.New(t.Context(), llm, rootOptions(rt))
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Send(t.Context(), "use greet", func(assistant.Event) error { return nil }); err != nil {
		t.Fatalf("a turn failed: %v", err)
	}
	slices.Sort(seen)
	return seen
}

// mcpRuntime connects a fake MCP server exposing tools in a fresh workspace.
func mcpRuntime(t *testing.T, tools string) *runtimeTools {
	t.Helper()
	dir := t.TempDir()
	writeMCPConfig(t, dir, tools)
	rt, err := initRuntimeTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })
	if _, err := attachMCP(t.Context(), rt, false); err != nil {
		t.Fatal(err)
	}
	return rt
}

// TestRootOptionsCarryEveryToolAndToolset: the root agent gets the write and
// shell tools next to the read tools, the Gemini web tools, and the toolsets.
func TestRootOptionsCarryEveryToolAndToolset(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: demo\ndescription: Demo skill for tests.\n---\n\nDo nothing.\n"
	if err := os.WriteFile(filepath.Join(dir, "skills", "demo", "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMCPConfig(t, dir, "greet")
	rt, err := initRuntimeTools(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })
	// The same order as main: skills first, so MCP reserves their names.
	if err := attachSkills(t.Context(), rt, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := attachMCP(t.Context(), rt, false); err != nil {
		t.Fatal(err)
	}

	opts := rootOptions(rt)
	if opts.Instruction != adk.Instruction {
		t.Errorf("instruction = %q, want adk.Instruction", opts.Instruction)
	}
	var names []string
	for _, tl := range opts.Tools {
		names = append(names, tl.Name())
	}
	for _, want := range []string{"list_files", "read_file", "write_file", "edit_file", "run_shell", "google_search", "url_context"} {
		if !slices.Contains(names, want) {
			t.Errorf("root tools %v missing %s", names, want)
		}
	}
	if len(opts.Toolsets) != 2 || !slices.Equal(opts.Toolsets, rt.toolsets) {
		t.Errorf("root toolsets = %d, want the MCP and skills toolsets (%d)", len(opts.Toolsets), len(rt.toolsets))
	}

	got := firstTurnTools(t, rt)
	want := []string{"list_files", "edit_file", "read_file", "write_file", "run_shell", "greet", "list_skills", "load_skill", "load_skill_resource"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("root tools = %v, want %v", got, want)
	}
}

// TestMCPToolsNamedLikeGeminiWebToolsAreSkipped: the root agent already carries
// google_search and url_context, so a same-named MCP tool would reach Gemini
// next to the built-in; it is skipped and reported. The exact tool set shows
// which MCP tools are mounted and that ADK adds nothing else to the agent.
func TestMCPToolsNamedLikeGeminiWebToolsAreSkipped(t *testing.T) {
	rt := mcpRuntime(t, "greet,google_search,url_context")
	got := firstTurnTools(t, rt)
	want := []string{"list_files", "edit_file", "read_file", "write_file", "run_shell", "greet"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("root tools = %v, want %v", got, want)
	}
	for _, name := range []string{"google_search", "url_context"} {
		var skipped bool
		for _, p := range rt.mcpProblems() {
			skipped = skipped || strings.Contains(p, `"`+name+`" skipped`)
		}
		if !skipped {
			t.Errorf("problems = %v, want the skipped %s reported", rt.mcpProblems(), name)
		}
	}
}

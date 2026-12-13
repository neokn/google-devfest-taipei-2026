package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
	"github.com/neokn/goost/internal/presentation/cli"
	"github.com/neokn/goost/internal/presentation/tui"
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
	if len(rt.toolsets) != 0 || len(rt.skillToolsets) != 0 {
		t.Fatalf("toolsets = %d, skillToolsets = %d, want 0 and 0", len(rt.toolsets), len(rt.skillToolsets))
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
	if len(rt.toolsets) != 1 || len(rt.skillToolsets) != 1 {
		t.Fatalf("toolsets = %d, skillToolsets = %d, want 1 and 1", len(rt.toolsets), len(rt.skillToolsets))
	}
	if rt.toolsets[0] != rt.skillToolsets[0] {
		t.Fatal("skillToolsets must hold the same skills toolset that toolsets does")
	}
	list, err := rt.skills.List(context.Background())
	if err != nil {
		t.Fatalf("skills.List failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "demo-skill" {
		t.Fatalf("skills = %+v, want demo-skill", list)
	}
}

func TestSelectToolsPicksExactlyTheReadOnlySet(t *testing.T) {
	rt, err := initRuntimeTools(t.TempDir())
	if err != nil {
		t.Fatalf("initRuntimeTools failed: %v", err)
	}
	defer rt.closeFn()

	got, err := selectTools(rt.tools, readOnlyToolNames...)
	if err != nil {
		t.Fatalf("selectTools: %v", err)
	}
	if len(got) != 2 || got[0].Name() != "list_files" || got[1].Name() != "read_file" {
		names := make([]string, len(got))
		for i, tl := range got {
			names[i] = tl.Name()
		}
		t.Fatalf("read-only tools = %v, want [list_files read_file]", names)
	}

	if _, err := selectTools(rt.tools, "list_files", "no_such_tool"); err == nil {
		t.Fatal("expected error for an unregistered tool name")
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

// TestReservedToolNamesIncludeADKTransferTool: ADK adds transfer_to_agent to
// the executor and the planner itself, so an MCP tool of that name would fail
// every turn of both.
func TestReservedToolNamesIncludeADKTransferTool(t *testing.T) {
	rt, err := initRuntimeTools(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })
	names, err := reservedToolNames(t.Context(), rt)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names, adk.TransferToolName) {
		t.Errorf("reserved %v missing %s", names, adk.TransferToolName)
	}
}

// firstTurnTools runs one user turn through the real wiring (rt's tools and
// toolsets, subAgentOptions): the coordinator transfers to target, and the
// returned names are the tools the agent named member saw on its first model
// turn. It fails the test when any turn fails.
func firstTurnTools(t *testing.T, rt *runtimeTools, target, member string) []string {
	t.Helper()
	_, req := firstTurn(t, rt, genai.ThinkingLevelHigh, target, member)
	var seen []string
	for name := range req.Tools {
		seen = append(seen, name)
	}
	return seen
}

// firstTurn runs one user turn through the real wiring at thinking level: the
// coordinator transfers to target, and it returns the coordinator's request
// and the first request of the agent named member. It fails the test when any
// turn fails or member never runs.
func firstTurn(t *testing.T, rt *runtimeTools, level genai.ThinkingLevel, target, member string) (rootReq, memberReq *model.LLMRequest) {
	t.Helper()
	record := func(req *model.LLMRequest) (*model.LLMResponse, error) {
		if memberReq == nil {
			memberReq = req
		}
		return adktest.TextResponse("ok"), nil
	}
	transfer := func(req *model.LLMRequest) (*model.LLMResponse, error) {
		rootReq = req
		return adktest.ToolCallResponse("t1", adk.TransferToolName, map[string]any{"agent_name": target}), nil
	}
	// The executor and the planner share the coordinator's model; workflow
	// members get their own.
	root := &adktest.ScriptedLLM{ModelName: "gemini-test", Steps: []adktest.Step{transfer}}
	memberLLM := &adktest.ScriptedLLM{ModelName: "gemini-test", Steps: []adktest.Step{record}}
	if member == adk.ExecutorName || member == adk.PlannerName {
		root.Steps = append(root.Steps, record)
	}
	opts, err := subAgentOptions(rt, level)
	if err != nil {
		t.Fatal(err)
	}
	opts.ModelFor = func(name string) model.LLM {
		if name == member {
			return memberLLM
		}
		return nil
	}
	subs, err := adk.BuildSubAgents(root, opts)
	if err != nil {
		t.Fatal(err)
	}
	ag, err := adk.New(t.Context(), root, coordinatorOptions(level, subs))
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Send(t.Context(), "use greet", func(assistant.Event) error { return nil }); err != nil {
		t.Fatalf("a turn through %s failed: %v", target, err)
	}
	if rootReq == nil || memberReq == nil {
		t.Fatalf("a turn through %s never reached %s", target, member)
	}
	return rootReq, memberReq
}

// TestEffortReachesEveryAgent: the thinking level from /effort or --effort
// must reach the coordinator and every agent that does the work, not only the
// coordinator.
func TestEffortReachesEveryAgent(t *testing.T) {
	rt, err := initRuntimeTools(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })
	level := func(req *model.LLMRequest) genai.ThinkingLevel {
		if req.Config == nil || req.Config.ThinkingConfig == nil {
			return ""
		}
		return req.Config.ThinkingConfig.ThinkingLevel
	}
	for _, c := range []struct{ target, member string }{
		{adk.PlannerName, adk.PlannerName},
		{adk.ExecutorName, adk.ExecutorName},
		{adk.PlanAndReviewName, "plan_drafter"},
		{adk.ParallelReviewName, "security_reviewer"},
		{adk.ImplementAndVerifyName, "implementer"},
	} {
		rootReq, memberReq := firstTurn(t, rt, genai.ThinkingLevelMinimal, c.target, c.member)
		if got := level(rootReq); got != genai.ThinkingLevelMinimal {
			t.Errorf("coordinator thinking level = %q, want MINIMAL", got)
		}
		if got := level(memberReq); got != genai.ThinkingLevelMinimal {
			t.Errorf("%s thinking level = %q, want MINIMAL", c.member, got)
		}
	}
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

// TestMCPToolNamedLikeADKTransferToolDoesNotBreakExecutor: an MCP server that
// exposes transfer_to_agent must be skipped, not fail the model turn of the
// executor or the planner (both mount MCP and both get ADK's own
// transfer_to_agent) with ADK's "duplicate tool" error.
func TestMCPToolNamedLikeADKTransferToolDoesNotBreakExecutor(t *testing.T) {
	rt := mcpRuntime(t, "greet,"+adk.TransferToolName)
	for _, name := range []string{adk.ExecutorName, adk.PlannerName} {
		got := firstTurnTools(t, rt, name, name)
		if !slices.Contains(got, "greet") || !slices.Contains(got, adk.TransferToolName) {
			t.Fatalf("%s tools = %v, want greet and ADK's transfer_to_agent", name, got)
		}
	}
	var skipped bool
	for _, p := range rt.mcpProblems() {
		skipped = skipped || strings.Contains(p, `"transfer_to_agent" skipped`)
	}
	if !skipped {
		t.Errorf("problems = %v, want the skipped transfer_to_agent reported", rt.mcpProblems())
	}
}

// TestMCPToolsNamedLikeGeminiWebToolsAreSkipped: the executor and implementer
// already carry google_search and url_context, so a same-named MCP tool would
// reach Gemini next to the built-in; it is skipped and reported. exit_loop is
// not reserved: only the verifier has it, and the verifier mounts no MCP
// toolset (see TestVerifierGetsSkillsButNotMCP). The exact tool sets show which
// MCP tools are mounted and that ADK adds nothing else to these agents.
func TestMCPToolsNamedLikeGeminiWebToolsAreSkipped(t *testing.T) {
	rt := mcpRuntime(t, "greet,google_search,url_context,exit_loop")
	own := []string{"list_files", "edit_file", "read_file", "write_file", "run_shell"}
	readOnly := []string{"list_files", "read_file"}
	mounted := []string{"greet", "exit_loop"}
	for _, c := range []struct {
		target, member string
		want           []string
	}{
		// The executor can transfer back, so ADK adds transfer_to_agent.
		{adk.ExecutorName, adk.ExecutorName, slices.Concat(own, mounted, []string{adk.TransferToolName})},
		// The planner mounts MCP too, but only the read-only local tools, and it
		// can transfer back as well.
		{adk.PlannerName, adk.PlannerName, slices.Concat(readOnly, mounted, []string{adk.TransferToolName})},
		// Workflow members cannot transfer away.
		{adk.ImplementAndVerifyName, "implementer", slices.Concat(own, mounted)},
	} {
		got := firstTurnTools(t, rt, c.target, c.member)
		slices.Sort(got)
		want := slices.Clone(c.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s tools = %v, want %v", c.member, got, want)
		}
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

// TestVerifierGetsSkillsButNotMCP: through the real wiring, the verifier mounts
// the skills toolset and no MCP toolset. The fake MCP server also exposes
// exit_loop, so mounting MCP on the verifier would fail its turn with ADK's
// "duplicate tool" error (exit_loop is not a reserved name for that reason; see
// reservedToolNames).
func TestVerifierGetsSkillsButNotMCP(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: demo\ndescription: Demo skill for tests.\n---\n\nDo nothing.\n"
	if err := os.WriteFile(filepath.Join(dir, "skills", "demo", "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMCPConfig(t, dir, "greet,exit_loop")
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

	got := firstTurnTools(t, rt, adk.ImplementAndVerifyName, "verifier")
	slices.Sort(got)
	want := []string{"list_files", "read_file", "run_shell", "exit_loop", "list_skills", "load_skill", "load_skill_resource"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("verifier tools = %v, want %v (skills but no MCP, no write_file or edit_file)", got, want)
	}
}

func TestWithSettingsReplacesOnlyModelAndEffort(t *testing.T) {
	cfg := cli.Config{Model: "gemini-a", Effort: "high", APIKey: "k", SkillsDir: "s"}
	got := withSettings(cfg, tui.Settings{Model: "gemini-b", Effort: "low"})
	want := cli.Config{Model: "gemini-b", Effort: "low", APIKey: "k", SkillsDir: "s"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("withSettings = %+v, want %+v", got, want)
	}
}

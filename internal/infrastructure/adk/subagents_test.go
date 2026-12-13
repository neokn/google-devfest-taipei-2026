package adk

import (
	"context"
	"slices"
	"sort"
	"testing"

	"google.golang.org/genai"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

func namedTool(t *testing.T, name string) tool.Tool {
	t.Helper()
	type noArgs struct{}
	tl, err := functiontool.New(functiontool.Config{Name: name, Description: name},
		func(adkagent.Context, noArgs) (map[string]any, error) { return map[string]any{"ok": true}, nil })
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// fakeToolset is a toolset that always offers the same tools.
type fakeToolset struct {
	name  string
	tools []tool.Tool
}

func (f fakeToolset) Name() string { return f.name }

func (f fakeToolset) Tools(adkagent.ReadonlyContext) ([]tool.Tool, error) { return f.tools, nil }

// namedToolset is a toolset named name that offers one tool per toolNames entry.
func namedToolset(t *testing.T, name string, toolNames ...string) tool.Toolset {
	t.Helper()
	var tools []tool.Tool
	for _, n := range toolNames {
		tools = append(tools, namedTool(t, n))
	}
	return fakeToolset{name: name, tools: tools}
}

func TestBuildSubAgentsNamesAndValidation(t *testing.T) {
	if _, err := BuildSubAgents(nil, SubAgentOptions{}); err == nil {
		t.Fatal("expected error for nil model")
	}
	subs, err := BuildSubAgents(&adktest.ScriptedLLM{}, SubAgentOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range subs {
		names = append(names, s.Name())
	}
	want := []string{PlannerName, ExecutorName, PlanAndReviewName, ParallelReviewName, ImplementAndVerifyName}
	if !slices.Equal(names, want) {
		t.Fatalf("sub-agents = %v, want %v", names, want)
	}
}

// TestCoordinatorTransfersToPlannerWithToolsetsButNoWriteTools drives a real
// transfer: the coordinator calls transfer_to_agent, and the planner's model turn
// must see the read-only local tools, the web tools and every tool its toolsets
// offer (MCP and skills), but not write_file, edit_file or run_shell, and it
// must run at the same thinking level as the coordinator.
func TestCoordinatorTransfersToPlannerWithToolsetsButNoWriteTools(t *testing.T) {
	var (
		plannerTools   []string
		plannerThink   genai.ThinkingLevel
		rootSawPlanner bool
	)
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			_, rootSawPlanner = req.Tools["transfer_to_agent"]
			return adktest.ToolCallResponse("t1", "transfer_to_agent", map[string]any{"agent_name": PlannerName}), nil
		},
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			for name := range req.Tools {
				plannerTools = append(plannerTools, name)
			}
			if req.Config != nil && req.Config.ThinkingConfig != nil {
				plannerThink = req.Config.ThinkingConfig.ThinkingLevel
			}
			return adktest.TextResponse("1. Read go.mod\n2. Add the tool"), nil
		},
	}}

	mcpTS := namedToolset(t, "mcp", "mcp_lookup")
	skillTS := namedToolset(t, "skills", "load_skill")
	subs, err := BuildSubAgents(llm, SubAgentOptions{
		ThinkingLevel: genai.ThinkingLevelLow,
		ReadOnlyTools: []tool.Tool{namedTool(t, "list_files"), namedTool(t, "read_file")},
		Tools: []tool.Tool{
			namedTool(t, "list_files"), namedTool(t, "read_file"),
			namedTool(t, "write_file"), namedTool(t, "edit_file"), namedTool(t, "run_shell"),
		},
		Toolsets:      []tool.Toolset{mcpTS, skillTS},
		SkillToolsets: []tool.Toolset{skillTS},
		WebTools:      []tool.Tool{namedTool(t, "web_lookup")},
	})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := New(context.Background(), llm, Options{
		Instruction:   CoordinatorInstruction,
		ThinkingLevel: genai.ThinkingLevelLow,
		SubAgents:     subs,
	})
	if err != nil {
		t.Fatal(err)
	}

	var calls []string
	err = ag.Send(context.Background(), "Plan a new MCP tool", func(ev assistant.Event) error {
		for _, c := range ev.ToolCalls {
			calls = append(calls, c.Name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rootSawPlanner {
		t.Fatal("coordinator was not offered transfer_to_agent")
	}
	if len(calls) == 0 || calls[0] != "transfer_to_agent" {
		t.Fatalf("tool calls = %v, want transfer_to_agent first", calls)
	}
	// The planner may also see transfer_to_agent (to hand back); everything else
	// must be a read-only local tool, a web tool or a tool from a toolset.
	var nonTransfer []string
	for _, n := range plannerTools {
		if n != "transfer_to_agent" {
			nonTransfer = append(nonTransfer, n)
		}
	}
	sort.Strings(nonTransfer)
	want := []string{"list_files", "load_skill", "mcp_lookup", "read_file", "web_lookup"}
	if !slices.Equal(nonTransfer, want) {
		t.Fatalf("planner tools = %v, want %v", plannerTools, want)
	}
	for _, banned := range []string{"write_file", "edit_file", "run_shell"} {
		if slices.Contains(plannerTools, banned) {
			t.Errorf("planner was given %s, which can change the workspace", banned)
		}
	}
	if plannerThink != genai.ThinkingLevelLow {
		t.Fatalf("planner thinking level = %q, want %q", plannerThink, genai.ThinkingLevelLow)
	}
}

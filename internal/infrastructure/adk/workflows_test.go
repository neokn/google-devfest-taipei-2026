package adk

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

func texts(lines ...string) *adktest.ScriptedLLM {
	var steps []adktest.Step
	for _, l := range lines {
		steps = append(steps, func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse(l), nil })
	}
	return &adktest.ScriptedLLM{Steps: steps}
}

// runWorkflow transfers the coordinator to workflow, then sends a second turn,
// and returns the authors of the text replies of each turn. No toolsets are
// mounted; see runWorkflowWithToolsets.
func runWorkflow(t *testing.T, workflow string, members map[string]model.LLM) (first, second []string) {
	t.Helper()
	return runWorkflowWithToolsets(t, workflow, members, nil, nil)
}

// runWorkflowWithToolsets is runWorkflow with SubAgentOptions.Toolsets (every
// toolset) and SubAgentOptions.SkillToolsets (the skills subset) set.
func runWorkflowWithToolsets(t *testing.T, workflow string, members map[string]model.LLM, toolsets, skillToolsets []tool.Toolset) (first, second []string) {
	t.Helper()
	root := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(*model.LLMRequest) (*model.LLMResponse, error) {
			return adktest.ToolCallResponse("t1", "transfer_to_agent", map[string]any{"agent_name": workflow}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("back at goost"), nil },
	}}
	subs, err := BuildSubAgents(root, SubAgentOptions{
		ReadOnlyTools: []tool.Tool{namedTool(t, "read_file")},
		Tools:         []tool.Tool{namedTool(t, "read_file"), namedTool(t, "write_file"), namedTool(t, "run_shell")},
		Toolsets:      toolsets,
		SkillToolsets: skillToolsets,
		WebTools:      []tool.Tool{namedTool(t, "web_lookup")},
		ModelFor:      func(name string) model.LLM { return members[name] },
	})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := New(context.Background(), root, Options{Instruction: CoordinatorInstruction, SubAgents: subs})
	if err != nil {
		t.Fatal(err)
	}
	collect := func(prompt string) []string {
		var authors []string
		if err := ag.Send(context.Background(), prompt, func(ev assistant.Event) error {
			if !ev.Partial && strings.TrimSpace(ev.Text) != "" {
				authors = append(authors, ev.Author)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return authors
	}
	return collect("run " + workflow), collect("thanks")
}

func TestPlanAndReviewRunsInOrderThenReturnsToCoordinator(t *testing.T) {
	first, second := runWorkflow(t, PlanAndReviewName, map[string]model.LLM{
		"plan_drafter":  texts("1. do it"),
		"plan_reviewer": texts("revised plan"),
	})
	if !slices.Equal(first, []string{"plan_drafter", "plan_reviewer"}) {
		t.Fatalf("authors = %v, want plan_drafter then plan_reviewer", first)
	}
	if !slices.Equal(second, []string{"goost"}) {
		t.Fatalf("next turn authors = %v, want the coordinator", second)
	}
}

func TestParallelReviewRunsBothReviewers(t *testing.T) {
	first, second := runWorkflow(t, ParallelReviewName, map[string]model.LLM{
		"security_reviewer":    texts("no secrets leaked"),
		"performance_reviewer": texts("cache the lookup"),
	})
	slices.Sort(first)
	if !slices.Equal(first, []string{"performance_reviewer", "security_reviewer"}) {
		t.Fatalf("authors = %v, want each reviewer once", first)
	}
	if !slices.Equal(second, []string{"goost"}) {
		t.Fatalf("next turn authors = %v, want the coordinator", second)
	}
}

func TestImplementAndVerifyStopsAtMaxIterations(t *testing.T) {
	first, _ := runWorkflow(t, ImplementAndVerifyName, map[string]model.LLM{
		"implementer": texts("changed 1", "changed 2", "changed 3"),
		"verifier":    texts("tests fail", "tests fail", "tests fail"),
	})
	var want []string
	for range VerifyMaxIterations {
		want = append(want, "implementer", "verifier")
	}
	if !slices.Equal(first, want) {
		t.Fatalf("authors = %v, want %d rounds", first, VerifyMaxIterations)
	}
}

func TestImplementAndVerifyEndsWhenVerifierExits(t *testing.T) {
	verifier := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			if _, ok := req.Tools["exit_loop"]; !ok {
				t.Error("verifier was not given exit_loop")
			}
			if _, ok := req.Tools["web_lookup"]; !ok {
				t.Error("verifier was not given the web tools")
			}
			if _, ok := req.Tools["run_shell"]; !ok {
				t.Error("verifier was not given run_shell")
			}
			if _, ok := req.Tools["transfer_to_agent"]; ok {
				t.Error("a workflow member can transfer away mid-workflow")
			}
			return adktest.ToolCallResponse("x1", "exit_loop", map[string]any{}), nil
		},
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("verified"), nil },
	}}
	first, second := runWorkflow(t, ImplementAndVerifyName, map[string]model.LLM{
		"implementer": texts("changed"),
		"verifier":    verifier,
	})
	if len(first) == 0 || first[0] != "implementer" || len(slices.DeleteFunc(slices.Clone(first), func(a string) bool { return a != "implementer" })) != 1 {
		t.Fatalf("authors = %v, want a single round", first)
	}
	if !slices.Equal(second, []string{"goost"}) {
		t.Fatalf("next turn authors = %v, want the coordinator", second)
	}
}

// TestVerifierGetsSkillsButNotMCP: the verifier mounts SkillToolsets only, so it
// sees the skills tools but not a tool that only the MCP toolset offers, and it
// has run_shell and exit_loop but no write_file. The implementer, which mounts
// every toolset, sees both the skills and the MCP tool.
func TestVerifierGetsSkillsButNotMCP(t *testing.T) {
	mcpTS := namedToolset(t, "mcp", "mcp_lookup")
	skillTS := namedToolset(t, "skills", "load_skill")

	var implTools, verifierTools []string
	record := func(dst *[]string, response func() *model.LLMResponse) adktest.Step {
		return func(req *model.LLMRequest) (*model.LLMResponse, error) {
			if *dst == nil { // the first round is enough
				for name := range req.Tools {
					*dst = append(*dst, name)
				}
			}
			return response(), nil
		}
	}
	implementer := &adktest.ScriptedLLM{Steps: []adktest.Step{
		record(&implTools, func() *model.LLMResponse { return adktest.TextResponse("changed") }),
	}}
	verifier := &adktest.ScriptedLLM{Steps: []adktest.Step{
		record(&verifierTools, func() *model.LLMResponse {
			return adktest.ToolCallResponse("x1", "exit_loop", map[string]any{})
		}),
		func(*model.LLMRequest) (*model.LLMResponse, error) { return adktest.TextResponse("verified"), nil },
	}}
	runWorkflowWithToolsets(t, ImplementAndVerifyName, map[string]model.LLM{
		"implementer": implementer,
		"verifier":    verifier,
	}, []tool.Toolset{mcpTS, skillTS}, []tool.Toolset{skillTS})

	slices.Sort(verifierTools)
	wantVerifier := []string{"exit_loop", "load_skill", "read_file", "run_shell", "web_lookup"}
	if !slices.Equal(verifierTools, wantVerifier) {
		t.Errorf("verifier tools = %v, want %v (skills but no MCP, no write_file)", verifierTools, wantVerifier)
	}
	if slices.Contains(verifierTools, "mcp_lookup") {
		t.Error("verifier was given an MCP-only tool")
	}
	slices.Sort(implTools)
	wantImpl := []string{"load_skill", "mcp_lookup", "read_file", "run_shell", "web_lookup", "write_file"}
	if !slices.Equal(implTools, wantImpl) {
		t.Errorf("implementer tools = %v, want %v", implTools, wantImpl)
	}
}

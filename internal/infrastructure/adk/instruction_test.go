package adk

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

func TestComposeInstruction(t *testing.T) {
	if got := ComposeInstruction("base", ""); got != "base" {
		t.Fatalf("empty project rules changed base: %q", got)
	}
	got := ComposeInstruction("base", "- rule")
	want := "base\n\n" + ProjectInstructionsHeading + "\n\n- rule"
	if got != want {
		t.Fatalf("ComposeInstruction = %q, want %q", got, want)
	}
}

// systemText joins the text of the request's system instruction.
func systemText(req *model.LLMRequest) string {
	if req.Config == nil || req.Config.SystemInstruction == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range req.Config.SystemInstruction.Parts {
		if p != nil {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// The coordinator, the planner and the executor each see their own
// instruction followed by the project rules, verbatim: ADK must not treat the
// braces in AGENTS.md as session-state placeholders.
func TestProjectInstructionsReachCoordinatorPlannerAndExecutor(t *testing.T) {
	const rules = "- Reply in Traditional Chinese.\n- Example: `map[string]any{key}` and {user_name}."
	seen := map[string]string{}
	record := func(name string, next func() *model.LLMResponse) adktest.Step {
		return func(req *model.LLMRequest) (*model.LLMResponse, error) {
			seen[name] = systemText(req)
			return next(), nil
		}
	}
	transfer := func(to string) func() *model.LLMResponse {
		return func() *model.LLMResponse {
			return adktest.ToolCallResponse("t-"+to, TransferToolName, map[string]any{"agent_name": to})
		}
	}
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		record("goost", transfer(PlannerName)),
		record(PlannerName, transfer(ExecutorName)),
		record(ExecutorName, func() *model.LLMResponse { return adktest.TextResponse("done") }),
	}}

	subs, err := BuildSubAgents(llm, SubAgentOptions{ProjectInstructions: rules})
	if err != nil {
		t.Fatal(err)
	}
	ag, err := New(context.Background(), llm, Options{
		Instruction:         CoordinatorInstruction,
		ProjectInstructions: rules,
		SubAgents:           subs,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Send(context.Background(), "plan then do it", func(assistant.Event) error { return nil }); err != nil {
		t.Fatal(err)
	}

	for name, own := range map[string]string{
		"goost":      CoordinatorInstruction,
		PlannerName:  plannerInstruction,
		ExecutorName: executorInstruction,
	} {
		got, ok := seen[name]
		if !ok {
			t.Fatalf("%s never ran; seen %v", name, keys(seen))
		}
		if !strings.Contains(got, ComposeInstruction(own, rules)) {
			t.Errorf("%s system instruction lacks its own instruction followed by the rules:\n%s", name, got)
		}
	}
}

// Without project rules the agents keep their plain instruction and no heading.
func TestNoProjectInstructionsAddsNoHeading(t *testing.T) {
	var got string
	llm := &adktest.ScriptedLLM{Steps: []adktest.Step{
		func(req *model.LLMRequest) (*model.LLMResponse, error) {
			got = systemText(req)
			return adktest.TextResponse("hi"), nil
		},
	}}
	ag, err := New(context.Background(), llm, Options{Instruction: CoordinatorInstruction})
	if err != nil {
		t.Fatal(err)
	}
	if err := ag.Send(context.Background(), "hi", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, CoordinatorInstruction) || strings.Contains(got, ProjectInstructionsHeading) {
		t.Fatalf("system instruction:\n%s", got)
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

package main

import (
	"slices"
	"testing"

	"google.golang.org/adk/v2/model"

	"github.com/neokn/goost/internal/core/port/assistant"
	"github.com/neokn/goost/internal/infrastructure/adk"
	"github.com/neokn/goost/internal/infrastructure/adk/adktest"
)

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

// firstTurnTools runs one user turn through the real wiring (rootOptions over
// rt's tools) and returns the names of the tools the model was offered on its
// first turn. It fails the test when the turn fails.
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
	if err := ag.Send(t.Context(), "hello", func(assistant.Event) error { return nil }); err != nil {
		t.Fatalf("a turn failed: %v", err)
	}
	slices.Sort(seen)
	return seen
}

// TestRootOptionsCarryEveryTool: the root agent gets the write and shell tools
// next to the read tools and the Gemini web tools.
func TestRootOptionsCarryEveryTool(t *testing.T) {
	rt, err := initRuntimeTools(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.closeFn() })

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

	got := firstTurnTools(t, rt)
	want := []string{"list_files", "edit_file", "read_file", "write_file", "run_shell"}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("root tools = %v, want %v", got, want)
	}
}

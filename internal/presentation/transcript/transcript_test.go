package transcript

import (
	"reflect"
	"strings"
	"testing"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
)

func TestStreamingDoesNotDuplicate(t *testing.T) {
	var b Buffer
	first := b.Apply(partial("Hel"))
	second := b.Apply(partial("lo"))
	final := b.Apply(finished("Hello"))
	if first.Stream != "Hel" || second.Stream != "lo" || !final.StreamBreak {
		t.Fatalf("outputs: %#v %#v %#v", first, second, final)
	}
	if len(final.Lines) != 0 {
		t.Fatalf("final duplicated text: %#v", final.Lines)
	}
	if got := b.LastAssistant(); got != "Hello" {
		t.Fatalf("assistant = %q", got)
	}
	assistants := 0
	for _, line := range b.Lines {
		if line.Kind == KindAssistant {
			assistants++
		}
	}
	if assistants != 1 {
		t.Fatalf("lines: %#v", b.Lines)
	}
}

func TestFinalWithoutPartials(t *testing.T) {
	var b Buffer
	out := b.Apply(finished("Hello"))
	if len(out.Lines) != 1 || out.Lines[0].Body != "Hello" || out.Stream != "" {
		t.Fatalf("out: %#v", out)
	}
}

func TestToolCallAndResult(t *testing.T) {
	var b Buffer
	call := b.Apply(sendprompt.Event{
		ToolCalls: []sendprompt.ToolCall{{Name: "read_file", Args: map[string]any{"path": "notes.txt"}}},
	})
	result := b.Apply(sendprompt.Event{
		ToolResults: []sendprompt.ToolResult{{Name: "read_file", Response: map[string]any{"ok": true, "text": "hello"}}},
	})
	if len(call.Lines) != 1 || call.Lines[0].Kind != KindToolCall || call.Lines[0].Title != "read_file" {
		t.Fatalf("call: %#v", call.Lines)
	}
	if len(result.Lines) != 1 || result.Lines[0].Kind != KindToolResult {
		t.Fatalf("result: %#v", result.Lines)
	}
	if !strings.Contains(result.Lines[0].Body, "hello") {
		t.Fatalf("body: %s", result.Lines[0].Body)
	}
}

func TestEmptyEventProducesNoOutput(t *testing.T) {
	var b Buffer
	for _, ev := range []sendprompt.Event{{}, {Partial: true}} {
		if out := b.Apply(ev); !reflect.DeepEqual(out, Output{}) {
			t.Fatalf("Apply(%#v) = %#v, want empty Output", ev, out)
		}
	}
	if len(b.Lines) != 0 {
		t.Fatalf("lines: %#v", b.Lines)
	}
}

func TestEmptyFinalEventStillEndsStream(t *testing.T) {
	var b Buffer
	b.Apply(partial("Hel"))
	b.Apply(partial("lo"))
	out := b.Apply(sendprompt.Event{})
	if !out.StreamBreak || len(out.Lines) != 0 {
		t.Fatalf("out: %#v", out)
	}
	if got := b.LastAssistant(); got != "Hello" {
		t.Fatalf("assistant = %q", got)
	}
	if next := b.Apply(finished("Again")); next.StreamBreak || len(next.Lines) != 1 {
		t.Fatalf("stream should be closed, got %#v", next)
	}
}

func partial(text string) sendprompt.Event {
	return sendprompt.Event{Partial: true, Text: text}
}

func finished(text string) sendprompt.Event {
	return sendprompt.Event{Text: text}
}

func TestLabelCoversEveryKind(t *testing.T) {
	cases := []struct {
		name string
		line Line
		want string
	}{
		{"user", Line{Kind: KindUser, Title: "ignored"}, "you"},
		{"assistant", Line{Kind: KindAssistant}, "goost"},
		{"sub-agent", Line{Kind: KindAssistant, Title: "security_reviewer"}, "security_reviewer"},
		{"tool call", Line{Kind: KindToolCall, Title: "read_file"}, "→ read_file"},
		{"tool call without title", Line{Kind: KindToolCall}, "→ "},
		{"tool result", Line{Kind: KindToolResult, Title: "read_file"}, "← read_file"},
		{"tool result without title", Line{Kind: KindToolResult}, "← "},
		{"system with title", Line{Kind: KindSystem, Title: "note"}, "note"},
		{"system without title", Line{Kind: KindSystem}, ""},
		{"error", Line{Kind: KindError, Title: "ignored"}, "error"},
		{"diff with title", Line{Kind: KindDiff, Title: "notes.txt"}, "diff notes.txt"},
		{"diff without title", Line{Kind: KindDiff}, "diff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Label(tc.line); got != tc.want {
				t.Fatalf("Label(%#v) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

// FormatLine is built on Label; pin the plain-text shape so the refactor
// cannot drift.
func TestFormatLineUsesLabel(t *testing.T) {
	cases := []struct {
		name string
		line Line
		want string
	}{
		{"user", Line{Kind: KindUser, Body: "hi"}, "you  hi"},
		{"assistant", Line{Kind: KindAssistant, Body: "hello"}, "goost  hello"},
		{"tool call", Line{Kind: KindToolCall, Title: "read_file", Body: "{}\n{}"}, "→ read_file\n  {}\n  {}"},
		{"tool result", Line{Kind: KindToolResult, Title: "read_file", Body: "ok"}, "← read_file\n  ok"},
		{"tool result empty body", Line{Kind: KindToolResult, Title: "read_file"}, "← read_file\n  "},
		{"system", Line{Kind: KindSystem, Body: "note"}, "note"},
		{"system with title", Line{Kind: KindSystem, Title: "t", Body: "note"}, "t  note"},
		{"error", Line{Kind: KindError, Body: "boom"}, "error  boom"},
		{"diff", Line{Kind: KindDiff, Body: "-a\n+b"}, "diff\n-a\n+b"},
		{"diff with title", Line{Kind: KindDiff, Title: "f.go", Body: "-a\n+b"}, "diff f.go\n-a\n+b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatLine(tc.line); got != tc.want {
				t.Fatalf("FormatLine(%#v) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestSubAgentRepliesAreLabelled(t *testing.T) {
	var b Buffer
	var w strings.Builder
	for _, ev := range []sendprompt.Event{
		{Author: "plan_drafter", Partial: true, Text: "1. a"},
		{Author: "plan_drafter", Partial: true, Text: "nd b"},
		{Author: "plan_drafter", Text: "1. and b"},
		{Author: "security_reviewer", Text: "no issues"},
		{Author: "goost", Text: "done"},
	} {
		Write(&w, b.Apply(ev))
	}
	want := "plan_drafter  1. and b\nsecurity_reviewer  no issues\ngoost  done\n"
	if got := w.String(); got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}
	if b.Lines[0].Title != "plan_drafter" || b.Lines[1].Title != "security_reviewer" || b.Lines[2].Title != "" {
		t.Fatalf("titles = %+v", b.Lines)
	}
}

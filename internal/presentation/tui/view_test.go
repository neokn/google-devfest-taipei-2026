package tui

import (
	"strings"
	"testing"

	"github.com/neokn/goost/internal/presentation/transcript"
)

// renderLine takes its label text from transcript.Label. These expectations
// are the strings the TUI produced before that refactor, so the label words
// and the layout around them must not drift. Under go test lipgloss emits no
// colour, so styling is checked only through the shared style values.
func TestRenderLineKeepsLabelsAndLayout(t *testing.T) {
	m := New(Deps{Model: "gemini-4-neon"})
	const width = 80

	cases := []struct {
		name  string
		line  transcript.Line
		label string
		want  string
	}{
		{
			name:  "user",
			line:  transcript.Line{Kind: transcript.KindUser, Body: "hi there"},
			label: "you",
			want:  userStyle.Render("you") + "  " + wrap("hi there", width),
		},
		{
			name:  "assistant",
			line:  transcript.Line{Kind: transcript.KindAssistant, Body: "hello"},
			label: "goost",
			want:  titleStyle.Render("goost") + "  " + wrap("hello", width),
		},
		{
			name:  "tool call",
			line:  transcript.Line{Kind: transcript.KindToolCall, Title: "read_file", Body: "{\n  \"path\": \"a.txt\"\n}"},
			label: "→ read_file",
			want:  toolStyle.Render("→ read_file") + "\n" + dimStyle.Render(wrap("{\n  \"path\": \"a.txt\"\n}", width)),
		},
		{
			name:  "tool result",
			line:  transcript.Line{Kind: transcript.KindToolResult, Title: "read_file", Body: "{\n  \"ok\": true\n}"},
			label: "← read_file",
			want:  toolStyle.Render("← read_file") + "\n" + wrap("{\n  \"ok\": true\n}", width),
		},
		{
			name:  "error",
			line:  transcript.Line{Kind: transcript.KindError, Body: "boom"},
			label: "error",
			want:  errorStyle.Render("error  boom"),
		},
		{
			name:  "system has no label",
			line:  transcript.Line{Kind: transcript.KindSystem, Title: "ignored", Body: "note"},
			label: "",
			want:  dimStyle.Render(wrap("note", width)),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := m.renderLine(tc.line, width)
			if got != tc.want {
				t.Fatalf("renderLine = %q, want %q", got, tc.want)
			}
			if tc.label != "" && !strings.Contains(got, tc.label) {
				t.Fatalf("renderLine = %q, missing label %q", got, tc.label)
			}
			if tc.label != "" && transcript.Label(tc.line) != tc.label {
				t.Fatalf("transcript.Label = %q, want %q", transcript.Label(tc.line), tc.label)
			}
			if tc.label == "" && strings.Contains(got, tc.line.Title) {
				t.Fatalf("renderLine = %q, must not show title %q", got, tc.line.Title)
			}
		})
	}
}

// KindDiff used to fall into the default branch and render only a dimmed body.
// It now shows the shared "diff" label above the body.
func TestRenderLineDiffShowsLabel(t *testing.T) {
	m := New(Deps{Model: "gemini-4-neon"})
	got := m.renderLine(transcript.Line{Kind: transcript.KindDiff, Title: "f.go", Body: "-a\n+b"}, 80)
	if !strings.HasPrefix(got, dimStyle.Render("diff f.go")+"\n") || !strings.Contains(got, "+b") {
		t.Fatalf("renderLine = %q", got)
	}
}

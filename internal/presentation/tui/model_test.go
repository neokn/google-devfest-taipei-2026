package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestHelpStatusAndUnknownCommand(t *testing.T) {
	m := New(Deps{Model: "gemini-4-neon", AuthInfo: "API key · Gemini API"})

	m.input.SetValue("/help")
	if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
		t.Fatal("help should not start the agent")
	}
	if !strings.Contains(m.Plain(), "/status") {
		t.Fatalf("help missing commands from transcript:\n%s", m.Plain())
	}

	m.input.SetValue("/status")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.Plain(), "gemini-4-neon") {
		t.Fatalf("status missing model:\n%s", m.Plain())
	}

	m.input.SetValue("/nope")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(m.Plain(), "Unknown command") {
		t.Fatalf("transcript:\n%s", m.Plain())
	}
}

func TestNoticesShownOnceAtStartupAndAfterTurns(t *testing.T) {
	notices := []string{"mcp server \"broken\": exec failed"}
	m := New(Deps{Model: "m", Notices: func() []string { return notices }})
	if got := strings.Count(m.Plain(), `"broken"`); got != 1 {
		t.Fatalf("startup notice shown %d times:\n%s", got, m.Plain())
	}

	notices = append(notices, "mcp server \"beta\" skipped: closed")
	m.Update(doneMsg{})
	m.Update(doneMsg{})
	if strings.Count(m.Plain(), `"broken"`) != 1 || strings.Count(m.Plain(), `"beta"`) != 1 {
		t.Fatalf("each notice must appear exactly once:\n%s", m.Plain())
	}
}

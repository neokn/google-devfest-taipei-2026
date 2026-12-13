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

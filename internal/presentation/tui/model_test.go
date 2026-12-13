package tui

import (
	"context"
	"errors"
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
	if !strings.Contains(m.Plain(), "/status") || !strings.Contains(m.Plain(), "/skills") {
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

func TestSkillsCommandAndStatus(t *testing.T) {
	t.Run("lists configured skills and includes them in status", func(t *testing.T) {
		m := New(Deps{
			Model:    "gemini-4-neon",
			AuthInfo: "API key · Gemini API",
			ListSkills: func(context.Context) ([]SkillInfo, error) {
				return []SkillInfo{
					{Name: "go-code-review", Description: "Review Go code carefully."},
				}, nil
			},
		})

		m.input.SetValue("/skills")
		if _, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter}); cmd != nil {
			t.Fatal("/skills should not start async agent command")
		}
		if !strings.Contains(m.Plain(), "go-code-review") || !strings.Contains(m.Plain(), "Review Go code carefully.") {
			t.Fatalf("transcript missing skill info:\n%s", m.Plain())
		}

		m.input.SetValue("/status")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(m.Plain(), "skills (1) go-code-review") {
			t.Fatalf("status missing skills summary:\n%s", m.Plain())
		}
	})

	t.Run("handles empty skills and errors gracefully", func(t *testing.T) {
		m := New(Deps{Model: "gemini-4-neon"})
		m.input.SetValue("/skills")
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(m.Plain(), "No skills loaded.") {
			t.Fatalf("expected empty skills message:\n%s", m.Plain())
		}

		mErr := New(Deps{
			Model: "gemini-4-neon",
			ListSkills: func(context.Context) ([]SkillInfo, error) {
				return nil, errors.New("broken SKILL.md")
			},
		})
		mErr.input.SetValue("/skills")
		mErr.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(mErr.Plain(), "broken SKILL.md") {
			t.Fatalf("expected error in transcript:\n%s", mErr.Plain())
		}
	})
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

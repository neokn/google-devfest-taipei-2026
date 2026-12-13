// Package tui is the Bubble Tea presentation adapter: it renders the chat and drives the
// send-prompt use case from keyboard input.
package tui

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
)

// Run starts the alternate-screen Bubble Tea TUI.
func Run(m *Model) error {
	p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
	m.SetSender(func(msg tea.Msg) { p.Send(msg) })
	final, err := p.Run()
	if err != nil {
		return err
	}
	done, ok := final.(*Model)
	if !ok || done == nil {
		return fmt.Errorf("tui returned %T", final)
	}
	if done.cancel != nil {
		done.cancel()
	}
	return nil
}

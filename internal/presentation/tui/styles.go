package tui

import "github.com/charmbracelet/lipgloss"

var (
	accent = lipgloss.AdaptiveColor{Light: "#1D4ED8", Dark: "#93C5FD"}
	muted  = lipgloss.AdaptiveColor{Light: "#4B5563", Dark: "#9CA3AF"}
	userC  = lipgloss.AdaptiveColor{Light: "#92400E", Dark: "#FCD34D"}
	toolC  = lipgloss.AdaptiveColor{Light: "#5B21B6", Dark: "#C4B5FD"}
	okC    = lipgloss.AdaptiveColor{Light: "#047857", Dark: "#6EE7B7"}
	badC   = lipgloss.AdaptiveColor{Light: "#B91C1C", Dark: "#FCA5A5"}
	barBG  = lipgloss.AdaptiveColor{Light: "#E5E7EB", Dark: "#111827"}
	barFG  = lipgloss.AdaptiveColor{Light: "#111827", Dark: "#E5E7EB"}

	titleStyle  = lipgloss.NewStyle().Bold(true).Foreground(accent)
	dimStyle    = lipgloss.NewStyle().Foreground(muted)
	userStyle   = lipgloss.NewStyle().Foreground(userC)
	toolStyle   = lipgloss.NewStyle().Foreground(toolC)
	okStyle     = lipgloss.NewStyle().Foreground(okC)
	badStyle    = lipgloss.NewStyle().Foreground(badC)
	errorStyle  = lipgloss.NewStyle().Foreground(badC).Bold(true)
	statusStyle = lipgloss.NewStyle().Foreground(barFG).Background(barBG).Padding(0, 1)
	diffAdd     = lipgloss.NewStyle().Foreground(okC)
	diffDel     = lipgloss.NewStyle().Foreground(badC)
)

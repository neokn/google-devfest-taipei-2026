package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/neokn/goost/internal/presentation/transcript"
)

// View implements tea.Model.
func (m *Model) View() string {
	if m.width == 0 {
		return titleStyle.Render("goost") + "\n" + dimStyle.Render("starting…")
	}
	header := m.header()
	status := m.statusBar()
	footer := m.footer()
	used := lipgloss.Height(header) + lipgloss.Height(status) + lipgloss.Height(footer)
	height := m.height - used
	if height < 3 {
		height = 3
	}
	m.vp.Width = m.width
	m.vp.Height = height
	return lipgloss.JoinVertical(lipgloss.Left, header, m.vp.View(), footer, status)
}

func (m *Model) header() string {
	mark := titleStyle.Render("goost")
	hint := dimStyle.Render(" ADK terminal agent")
	if m.busy {
		label := m.busyLabel
		if label == "" {
			label = "thinking"
		}
		hint = " " + m.spin.View() + dimStyle.Render(" "+label)
	}
	return mark + hint
}

func (m *Model) footer() string {
	m.input.Width = max(10, m.width-4)
	return m.input.View()
}

func (m *Model) statusBar() string {
	left := dimStyle.Render(m.settings.Model) + "  " + dimStyle.Render("effort "+m.settings.Effort) + "  " + dimStyle.Render("chat")
	return statusStyle.Width(m.width).Render(left)
}

func (m *Model) layout() {
	if m.width < 20 {
		m.width = 20
	}
	if m.height < 8 {
		m.height = 8
	}
}

func (m *Model) refresh() {
	atBottom := m.vp.AtBottom() || len(m.buf.Lines) < 3
	m.vp.SetContent(m.renderTranscript())
	if atBottom {
		m.vp.GotoBottom()
	}
}

func (m *Model) renderTranscript() string {
	width := m.width
	if width <= 0 {
		width = 80
	}
	var blocks []string
	for _, line := range m.buf.Lines {
		blocks = append(blocks, m.renderLine(line, width))
	}
	return strings.Join(blocks, "\n\n")
}

// renderLine decides styling and wrapping only; the head text of each block
// comes from transcript.Label so the Kind-to-label mapping lives in one place.
func (m *Model) renderLine(line transcript.Line, width int) string {
	label := transcript.Label(line)
	switch line.Kind {
	case transcript.KindUser:
		return userStyle.Render(label) + "  " + wrap(line.Body, width)
	case transcript.KindAssistant:
		return titleStyle.Render(label) + "  " + wrap(line.Body, width)
	case transcript.KindToolCall:
		return toolStyle.Render(label) + "\n" + dimStyle.Render(wrap(line.Body, width))
	case transcript.KindToolResult:
		return toolStyle.Render(label) + "\n" + wrap(line.Body, width)
	case transcript.KindDiff:
		return dimStyle.Render(label) + "\n" + dimStyle.Render(wrap(line.Body, width))
	case transcript.KindError:
		return errorStyle.Render(label + "  " + line.Body)
	default:
		// System notes carry no label; their body is dimmed.
		return dimStyle.Render(wrap(line.Body, width))
	}
}

func wrap(s string, width int) string {
	if width <= 0 || s == "" {
		return s
	}
	return lipgloss.NewStyle().Width(width).Render(s)
}

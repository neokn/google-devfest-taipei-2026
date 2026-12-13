package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/neokn/goost/internal/core/component/conversation/application/usecase/sendprompt"
	"github.com/neokn/goost/internal/presentation/cli"
	"github.com/neokn/goost/internal/presentation/transcript"
)

// SkillInfo is the display metadata for one available skill.
type SkillInfo struct {
	Name        string
	Description string
}

// Settings are the model and thinking effort an assistant is built with.
// /model and /effort change them; the next message rebuilds the assistant.
type Settings struct {
	Model string
	// Effort is one of cli.Efforts.
	Effort string
}

// Deps is everything the TUI needs from main.
type Deps struct {
	// Model and Effort are the settings at startup.
	Model    string
	Effort   string
	AuthInfo string
	// NewSendPrompt builds the send-prompt use case with the current settings.
	// It is called on the first prompt, so the TUI can open before an API key
	// is present, and again on the first prompt after /model or /effort.
	NewSendPrompt func(ctx context.Context, s Settings) (*sendprompt.SendPrompt, error)
	// Reload builds and verifies a new binary, returning its path to re-exec.
	Reload func(ctx context.Context) (string, error)
	// ListSkills returns currently available skills for /skills and /status.
	ListSkills func(ctx context.Context) ([]SkillInfo, error)
	// Notices returns startup and runtime notices, such as MCP servers that
	// failed or were skipped. The list only grows; each entry is shown once,
	// at startup or after the turn that added it.
	Notices func() []string
}

// Model is the Bubble Tea model for the chat screen.
type Model struct {
	deps   Deps
	ctx    context.Context
	cancel context.CancelFunc

	input        textinput.Model
	vp           viewport.Model
	spin         spinner.Model
	buf          transcript.Buffer
	busy         bool
	busyLabel    string
	reloadBinary string
	noticesShown int
	width        int
	height       int
	send         func(tea.Msg)

	// settings are the current model and effort; only the UI goroutine
	// changes them.
	settings Settings

	// mu guards sendPrompt, which the chat goroutine builds and /model and
	// /effort drop.
	mu         sync.Mutex
	sendPrompt *sendprompt.SendPrompt
}

// ReloadBinary returns the path of the verified binary to re-exec after Quit, if any.
func (m *Model) ReloadBinary() string { return m.reloadBinary }

// New constructs the chat model. The program is attached later by Run.
func New(deps Deps) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	input := textinput.New()
	input.Placeholder = "Ask goost anything..."
	input.Prompt = "> "
	input.CharLimit = 8000
	input.PromptStyle = titleStyle

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = titleStyle

	m := &Model{
		deps:   deps,
		ctx:    ctx,
		cancel: cancel,
		input:  input,
		vp:     viewport.New(80, 20),
		spin:   sp,
		settings: Settings{
			Model:  deps.Model,
			Effort: cmp.Or(deps.Effort, cli.DefaultEffort),
		},
	}
	m.vp.MouseWheelEnabled = true
	m.welcome()
	m.showNotices()
	m.refresh()
	return m
}

// showNotices adds the notices that appeared since the last call.
func (m *Model) showNotices() {
	if m.deps.Notices == nil {
		return
	}
	all := m.deps.Notices()
	for _, n := range all[min(m.noticesShown, len(all)):] {
		m.buf.Add(transcript.KindSystem, "", n)
	}
	m.noticesShown = max(m.noticesShown, len(all))
}

func (m *Model) welcome() {
	status := "Model " + m.settings.Model + " · effort " + m.settings.Effort
	if m.deps.AuthInfo != "" {
		status += " · " + m.deps.AuthInfo
	}
	m.buf.Add(transcript.KindSystem, "", fmt.Sprintf(
		"goost — DevFest Taipei 2026 Agent Harness Workshop\n%s\nType a message to chat, or /help for commands.",
		status,
	))
}

// SetSender receives Bubble Tea messages from background work.
func (m *Model) SetSender(send func(tea.Msg)) { m.send = send }

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return m.input.Focus() }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.layout()
		m.refresh()
		return m, nil
	case tea.MouseMsg:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	case spinner.TickMsg:
		if !m.busy {
			return m, nil
		}
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		return m, cmd
	case eventMsg:
		m.buf.Apply(msg.ev)
		m.refresh()
		return m, nil
	case doneMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			m.buf.Add(transcript.KindError, "", msg.err.Error())
		}
		m.showNotices()
		m.refresh()
		return m, nil
	case reloadDoneMsg:
		m.busy = false
		m.busyLabel = ""
		if msg.err != nil {
			m.buf.Add(transcript.KindError, "", msg.err.Error())
			m.refresh()
			return m, nil
		}
		m.reloadBinary = msg.binary
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case tea.KeyMsg:
		return m.onKey(msg)
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
}

func (m *Model) onKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "pgup", "pgdown":
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(msg)
		return m, cmd
	case "enter":
		return m, m.submit()
	default:
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}
}

func (m *Model) submit() tea.Cmd {
	text := strings.TrimSpace(m.input.Value())
	m.input.SetValue("")
	if text == "" {
		return nil
	}
	if m.busy {
		m.buf.Add(transcript.KindSystem, "", "Wait for the current request to finish.")
		m.refresh()
		return nil
	}
	switch {
	case text == "/help":
		m.buf.Add(transcript.KindSystem, "", helpText)
	case text == "/quit" || text == "/exit":
		m.refresh()
		return tea.Quit
	case text == "/status":
		m.showStatus()
	case text == "/skills":
		m.showSkills()
	case isCommand(text, "/model"):
		m.setModel(commandArg(text, "/model"))
	case isCommand(text, "/effort"):
		m.setEffort(commandArg(text, "/effort"))
	case text == "/reload":
		if m.deps.Reload == nil {
			m.buf.Add(transcript.KindError, "", "Reload is not configured.")
			break
		}
		return m.startReload()
	case strings.HasPrefix(text, "/"):
		m.buf.Add(transcript.KindSystem, "", "Unknown command. Type /help.")
	default:
		m.refresh()
		return m.startChat(text)
	}
	m.refresh()
	return nil
}

func (m *Model) showStatus() {
	status := fmt.Sprintf("model %s\neffort %s\nauth %s", m.settings.Model, m.settings.Effort, m.deps.AuthInfo)
	if m.deps.ListSkills != nil {
		list, err := m.deps.ListSkills(m.ctx)
		if err != nil {
			status += fmt.Sprintf("\nskills error: %v", err)
		} else if len(list) == 0 {
			status += "\nskills none"
		} else {
			names := make([]string, len(list))
			for i, s := range list {
				names[i] = s.Name
			}
			status += fmt.Sprintf("\nskills (%d) %s", len(list), strings.Join(names, ", "))
		}
	}
	m.buf.Add(transcript.KindSystem, "", status)
}

// isCommand reports whether text is name alone or name followed by space and
// an argument, so /model does not also match /models.
func isCommand(text, name string) bool {
	return text == name || strings.HasPrefix(text, name+" ")
}

// commandArg returns what follows the command name, trimmed.
func commandArg(text, name string) string {
	return strings.TrimSpace(strings.TrimPrefix(text, name))
}

// newContextNote is added to every switch: the next message builds a new
// assistant, and with it a new session, so earlier turns are not carried over.
const newContextNote = "It applies from the next message, which starts a new conversation context."

func (m *Model) setModel(name string) {
	switch {
	case name == "":
		m.buf.Add(transcript.KindSystem, "", fmt.Sprintf("model %s\nUsage: /model <model-name>", m.settings.Model))
	case name == m.settings.Model:
		m.buf.Add(transcript.KindSystem, "", "Model is already "+name+"; nothing changed.")
	default:
		m.settings.Model = name
		m.dropSendPrompt()
		m.buf.Add(transcript.KindSystem, "", "Switched model to "+name+". "+newContextNote)
	}
}

func (m *Model) setEffort(raw string) {
	if raw == "" {
		m.buf.Add(transcript.KindSystem, "", fmt.Sprintf("effort %s\nUsage: /effort <%s>", m.settings.Effort, strings.Join(cli.Efforts, "|")))
		return
	}
	effort, err := cli.ParseEffort(raw)
	if err != nil {
		m.buf.Add(transcript.KindError, "", err.Error()+"; effort stays "+m.settings.Effort+".")
		return
	}
	if effort == m.settings.Effort {
		m.buf.Add(transcript.KindSystem, "", "Effort is already "+effort+"; nothing changed.")
		return
	}
	m.settings.Effort = effort
	m.dropSendPrompt()
	m.buf.Add(transcript.KindSystem, "", "Switched effort to "+effort+". "+newContextNote)
}

// dropSendPrompt discards the built assistant so the next message rebuilds it
// with the current settings.
func (m *Model) dropSendPrompt() {
	m.mu.Lock()
	m.sendPrompt = nil
	m.mu.Unlock()
}

func (m *Model) showSkills() {
	if m.deps.ListSkills == nil {
		m.buf.Add(transcript.KindSystem, "", "No skills loaded.")
		return
	}
	list, err := m.deps.ListSkills(m.ctx)
	if err != nil {
		m.buf.Add(transcript.KindError, "", err.Error())
		return
	}
	if len(list) == 0 {
		m.buf.Add(transcript.KindSystem, "", "No skills loaded.")
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Skills (%d)", len(list))
	for _, s := range list {
		fmt.Fprintf(&b, "\n  %-20s %s", s.Name, s.Description)
	}
	m.buf.Add(transcript.KindSystem, "", b.String())
}

func (m *Model) startReload() tea.Cmd {
	m.buf.Add(transcript.KindSystem, "", "Reloading: running go build, go vet, and go test...")
	m.busy = true
	m.busyLabel = "reloading"
	m.refresh()
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		bin, err := m.deps.Reload(m.ctx)
		return reloadDoneMsg{binary: bin, err: err}
	})
}

func (m *Model) startChat(text string) tea.Cmd {
	m.buf.Add(transcript.KindUser, "", text)
	m.busy = true
	m.busyLabel = "thinking"
	m.refresh()
	settings := m.settings
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		uc, err := m.ensure(settings)
		if err != nil {
			return doneMsg{err: err}
		}
		err = uc.Handle(m.ctx, sendprompt.Command{Prompt: text}, func(ev sendprompt.Event) error {
			if m.send != nil {
				m.send(eventMsg{ev: ev})
			}
			return nil
		})
		return doneMsg{err: err}
	})
}

func (m *Model) ensure(settings Settings) (*sendprompt.SendPrompt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sendPrompt != nil {
		return m.sendPrompt, nil
	}
	if m.deps.NewSendPrompt == nil {
		return nil, errors.New("no model is configured")
	}
	uc, err := m.deps.NewSendPrompt(m.ctx, settings)
	if err != nil {
		return nil, err
	}
	m.sendPrompt = uc
	return uc, nil
}

// Plain returns the transcript without styling, for tests.
func (m *Model) Plain() string {
	var b strings.Builder
	for _, line := range m.buf.Lines {
		fmt.Fprintln(&b, transcript.FormatLine(line))
	}
	return b.String()
}

type eventMsg struct{ ev sendprompt.Event }
type doneMsg struct{ err error }
type reloadDoneMsg struct {
	binary string
	err    error
}

const helpText = `Commands
  /model [name]    show or switch the model (starts a new conversation context)
  /effort [level]  show or switch thinking effort: minimal, low, medium, high
  /skills          list available skills
  /reload          run go build, go vet, go test, then restart in place
  /status          show the current model, effort, auth, and skills
  /help            show this help
  /quit            leave goost

Keys
  enter            send message
  pgup / pgdown    scroll transcript
  ctrl+c           quit

Non-interactive: goost -p "prompt"`

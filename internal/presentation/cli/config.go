// Package cli is goost's command-line presentation layer: it parses flags and
// environment variables into a Config and renders the help and authentication text.
package cli

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

// DefaultModel is the Gemini model used when none is configured.
// gemini-4-neon works on both Vertex AI (ADC) and the Gemini Developer API.
const DefaultModel = "gemini-4-neon"

// DefaultLocation is the Vertex AI location used when ADC is active and no location is set.
const DefaultLocation = "global"

// Config is the resolved runtime configuration.
type Config struct {
	Prompt string
	Model  string
	// Effort is the thinking effort, one of Efforts.
	Effort    string
	Project   string
	Location  string
	APIKey    string
	SkillsDir string
	// Web starts the ADK developer web UI on 127.0.0.1:Port instead of the TUI.
	Web  bool
	Port int
	Args []string
}

// DefaultWebPort is the port of the developer web UI when --port is not set.
const DefaultWebPort = 9090

// AuthSummary describes which authentication path will be used at runtime.
func (c Config) AuthSummary() string {
	if c.Project != "" {
		loc := c.Location
		if loc == "" {
			loc = DefaultLocation
		}
		return fmt.Sprintf("ADC · Vertex AI (%s / %s)", c.Project, loc)
	}
	if c.APIKey != "" {
		return "API key · Gemini API"
	}
	return "no credentials — set GOOGLE_CLOUD_PROJECT (with gcloud ADC) or GOOGLE_API_KEY / GEMINI_API_KEY"
}

// Parse reads flags from args (typically os.Args[1:]) and environment variables.
// A missing API key is not an error: the TUI can still launch and explain how
// to set one. Model calls fail later with a clear message.
func Parse(args []string) (Config, error) {
	fs := flag.NewFlagSet("goost", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	prompt := fs.String("p", "", "run one prompt non-interactively and exit")
	model := fs.String("model", "", "Gemini model name (env GOOST_MODEL or GEMINI_MODEL)")
	effort := fs.String("effort", "", "thinking effort: minimal, low, medium or high (env GOOST_EFFORT)")
	project := fs.String("project", "", "GCP project ID for Vertex AI ADC (env GOOGLE_CLOUD_PROJECT)")
	location := fs.String("location", "", "GCP location for Vertex AI ADC (env GOOGLE_CLOUD_LOCATION or GOOGLE_CLOUD_REGION, default global)")
	skillsDir := fs.String("skills", "", "skills directory or path-list of directories (env GOOST_SKILLS_DIR)")
	web := fs.Bool("web", false, "start the ADK developer web UI instead of the TUI")
	port := fs.Int("port", DefaultWebPort, "port of the developer web UI")

	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return Config{}, err
		}
		return Config{}, fmt.Errorf("%w\n%s", err, Usage())
	}
	if fs.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s\n%s", strings.Join(fs.Args(), " "), Usage())
	}

	if *web && *prompt != "" {
		return Config{}, fmt.Errorf("--web and -p cannot be used together\n%s", Usage())
	}
	if *port < 1 || *port > 65535 {
		return Config{}, fmt.Errorf("--port %d is not a valid port\n%s", *port, Usage())
	}

	eff, err := ParseEffort(firstNonEmpty(*effort, os.Getenv("GOOST_EFFORT"), DefaultEffort))
	if err != nil {
		return Config{}, fmt.Errorf("%w\n%s", err, Usage())
	}

	cfg := Config{
		Prompt:    *prompt,
		Model:     firstNonEmpty(*model, os.Getenv("GOOST_MODEL"), os.Getenv("GEMINI_MODEL"), DefaultModel),
		Effort:    eff,
		Project:   firstNonEmpty(*project, os.Getenv("GOOGLE_CLOUD_PROJECT")),
		Location:  firstNonEmpty(*location, os.Getenv("GOOGLE_CLOUD_LOCATION"), os.Getenv("GOOGLE_CLOUD_REGION"), DefaultLocation),
		APIKey:    firstNonEmpty(os.Getenv("GOOGLE_API_KEY"), os.Getenv("GEMINI_API_KEY")),
		SkillsDir: firstNonEmpty(*skillsDir, os.Getenv("GOOST_SKILLS_DIR")),
		Web:       *web,
		Port:      *port,
		Args:      append([]string(nil), args...),
	}
	return cfg, nil
}

// Usage is the help text printed for -h and unknown flags.
func Usage() string {
	return strings.TrimSpace(`
goost is a terminal coding assistant that works in the directory you start it from.

Usage:
  goost                              start the interactive TUI
  goost -p "prompt"                  run one prompt and exit
  goost --web [--port 9090]          start the ADK developer web UI

Flags:
  -p string          run one prompt non-interactively and exit
  --model string     Gemini model (default ` + DefaultModel + `)
  --effort string    thinking effort: minimal, low, medium, high (default ` + DefaultEffort + `)
  --project string   GCP project ID for Vertex AI with ADC (preferred when set)
  --location string  GCP location for Vertex AI (default ` + DefaultLocation + `)
  --skills string    skills directory or path-list (default: ./skills, ./.agents/skills, ./.goost/skills)
  --web              open the ADK developer web UI on http://localhost:PORT
                     instead of the TUI (listens on 127.0.0.1 only)
  --port int         port of the web UI (default 9090)
  -h                 show this help

Environment (ADC via Vertex AI takes precedence over API key):
  GOOGLE_CLOUD_PROJECT               GCP project ID for Vertex AI (uses gcloud ADC)
  GOOGLE_CLOUD_LOCATION              GCP location (default ` + DefaultLocation + `)
  GOOGLE_API_KEY or GEMINI_API_KEY   fallback API key for the Gemini Developer API
  GOOST_MODEL or GEMINI_MODEL        model name
  GOOST_EFFORT                       thinking effort
  GOOST_SKILLS_DIR                   skills directory or path-list

MCP servers are read once at startup from ./.mcp.json (Claude Code format:
"mcpServers" with stdio, http or sse entries). The agent can read it but not
change it. An http server without an Authorization header signs in with OAuth
in the browser at startup in the TUI and with --web (not with -p); tokens are
kept in the system keychain on macOS and Windows, and in memory elsewhere.

Inside the TUI: /model, /effort, /skills, /reload, /status, /help, /quit.
File tools stay inside the directory goost was started from.
`)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

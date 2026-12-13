// Package mcp is the outbound adapter that connects the MCP servers listed in a
// workspace's .mcp.json to the Google ADK agent through mcptoolset.
package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// ConfigFile is the project MCP configuration, read from the workspace root.
// It uses the same format as Claude Code's project-scoped .mcp.json.
const ConfigFile = ".mcp.json"

// Server transport types. "streamable-http" is accepted as an alias of http.
const (
	TypeStdio = "stdio"
	TypeHTTP  = "http"
	TypeSSE   = "sse"
)

// Server is one entry of mcpServers, after ${VAR} expansion.
type Server struct {
	Name    string
	Type    string
	Command string
	Args    []string
	Env     map[string]string
	URL     string
	Headers map[string]string
	// OAuth holds the optional "oauth" object. HTTP servers sign in with OAuth
	// even without it, unless Headers already carry Authorization.
	OAuth OAuthConfig
	// Unsupported, when set, explains why this server is skipped: a valid entry
	// that uses a feature goost does not implement.
	Unsupported string
}

// OAuthConfig is the "oauth" object of a server entry, as in Claude Code.
type OAuthConfig struct {
	// ClientID selects a pre-registered public client instead of dynamic
	// client registration. Client secrets are not supported.
	ClientID string
	// CallbackPort fixes the loopback redirect port; 0 picks a free one.
	CallbackPort int
	// Scopes, when set, replaces the scopes the server advertises.
	Scopes []string
}

// Config is the parsed .mcp.json. Servers are sorted by name.
type Config struct {
	Servers []Server
	// Warnings lists ${VAR} references that were unset and had no default;
	// they expand to an empty string, as in Claude Code.
	Warnings []string
}

type rawServer struct {
	Type    string                     `json:"type"`
	Command string                     `json:"command"`
	Args    []string                   `json:"args"`
	Env     map[string]string          `json:"env"`
	URL     string                     `json:"url"`
	Headers map[string]string          `json:"headers"`
	OAuth   map[string]json.RawMessage `json:"oauth"`
}

// LoadConfig reads path. A missing file is not an error: it returns an empty
// Config. Any other problem, including an unknown server type, is an error.
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	return ParseConfig(data, os.LookupEnv)
}

// ParseConfig parses .mcp.json content, expanding ${VAR} and ${VAR:-default}
// in command, args, env, url and headers with lookup.
func ParseConfig(data []byte, lookup func(string) (string, bool)) (Config, error) {
	var raw struct {
		MCPServers map[string]rawServer `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Config{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	var cfg Config
	ex := expander{lookup: lookup, warnings: &cfg.Warnings}
	names := make([]string, 0, len(raw.MCPServers))
	for name := range raw.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r := raw.MCPServers[name]
		ex.server = name
		s := Server{
			Name:    name,
			Type:    r.Type,
			Command: ex.expand(r.Command),
			Args:    ex.expandSlice(r.Args),
			Env:     ex.expandMap(r.Env),
			URL:     ex.expand(r.URL),
			Headers: ex.expandMap(r.Headers),
		}
		var err error
		s.OAuth, s.Unsupported, err = parseOAuth(r.OAuth)
		if err != nil {
			return Config{}, fmt.Errorf("%s: server %q: oauth: %w", ConfigFile, name, err)
		}
		switch s.Type {
		case "":
			// Without "type", "command" means stdio and "url" means http.
			// Both at once is ambiguous.
			switch {
			case s.Command != "" && s.URL != "":
				return Config{}, fmt.Errorf("%s: server %q: set \"type\" when both \"command\" and \"url\" are given", ConfigFile, name)
			case s.Command != "":
				s.Type = TypeStdio
			case s.URL != "":
				s.Type = TypeHTTP
			default:
				return Config{}, fmt.Errorf("%s: server %q: set \"command\" for stdio or \"url\" for http", ConfigFile, name)
			}
		case "streamable-http":
			s.Type = TypeHTTP
		case TypeStdio, TypeHTTP, TypeSSE:
		default:
			return Config{}, fmt.Errorf("%s: server %q: unsupported type %q (want stdio, http or sse)", ConfigFile, name, s.Type)
		}
		if s.Type == TypeStdio && s.Command == "" {
			return Config{}, fmt.Errorf("%s: server %q: stdio needs \"command\"", ConfigFile, name)
		}
		if s.Type != TypeStdio && s.URL == "" {
			return Config{}, fmt.Errorf("%s: server %q: %s needs \"url\"", ConfigFile, name, s.Type)
		}
		if r.OAuth != nil && s.Type != TypeHTTP && s.Unsupported == "" {
			s.Unsupported = "oauth is supported only for http servers"
		}
		cfg.Servers = append(cfg.Servers, s)
	}
	return cfg, nil
}

// parseOAuth reads the documented Claude Code keys. A documented key goost does
// not implement, or an unknown key, makes the server unsupported rather than
// silently ignored.
func parseOAuth(raw map[string]json.RawMessage) (OAuthConfig, string, error) {
	var o OAuthConfig
	for _, key := range slices.Sorted(maps.Keys(raw)) {
		val := raw[key]
		switch key {
		case "clientId":
			if err := json.Unmarshal(val, &o.ClientID); err != nil {
				return o, "", fmt.Errorf("clientId: %w", err)
			}
		case "callbackPort":
			if err := json.Unmarshal(val, &o.CallbackPort); err != nil {
				return o, "", fmt.Errorf("callbackPort: %w", err)
			}
			if o.CallbackPort < 1 || o.CallbackPort > 65535 {
				return o, "", fmt.Errorf("callbackPort %d is not a port", o.CallbackPort)
			}
		case "scopes":
			var s string
			if err := json.Unmarshal(val, &s); err != nil {
				return o, "", fmt.Errorf("scopes must be a space-separated string: %w", err)
			}
			o.Scopes = strings.Fields(s)
		case "authServerMetadataUrl":
			return o, "oauth.authServerMetadataUrl is not supported by goost", nil
		default:
			return o, fmt.Sprintf("unknown oauth key %q", key), nil
		}
	}
	return o, "", nil
}

var varRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(:-([^}]*))?\}`)

type expander struct {
	lookup   func(string) (string, bool)
	server   string
	warnings *[]string
}

func (e expander) expand(s string) string {
	return varRef.ReplaceAllStringFunc(s, func(m string) string {
		g := varRef.FindStringSubmatch(m)
		// An empty value counts as set, so the default applies only when unset.
		if v, ok := e.lookup(g[1]); ok {
			return v
		}
		if g[2] != "" {
			return g[3]
		}
		*e.warnings = append(*e.warnings, fmt.Sprintf("%s: server %q: ${%s} is not set", ConfigFile, e.server, g[1]))
		return ""
	})
}

func (e expander) expandSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = e.expand(s)
	}
	return out
}

func (e expander) expandMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = e.expand(v)
	}
	return out
}

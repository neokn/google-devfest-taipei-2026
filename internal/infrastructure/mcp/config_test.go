package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func TestParseConfigFormats(t *testing.T) {
	data := []byte(`{"mcpServers": {
		"b-http":  {"type": "http", "url": "${BASE:-https://example.test}/mcp", "headers": {"Authorization": "Bearer ${TOKEN}"}},
		"a-stdio": {"command": "${BIN}", "args": ["--dir", "${MISSING}"], "env": {"K": "${EMPTY:-fallback}"}},
		"c-alias": {"type": "streamable-http", "url": "https://x.test"},
		"d-sse":   {"type": "sse", "url": "https://y.test/sse"},
		"e-url":   {"url": "https://z.test/mcp/", "headers": {"Authorization": "Bearer ${TOKEN}"}}
	}}`)
	cfg, err := ParseConfig(data, lookupFrom(map[string]string{"BIN": "srv", "TOKEN": "t0k", "EMPTY": ""}))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range cfg.Servers {
		names = append(names, s.Name+"="+s.Type)
	}
	if got := strings.Join(names, ","); got != "a-stdio=stdio,b-http=http,c-alias=http,d-sse=sse,e-url=http" {
		t.Fatalf("servers = %s", got)
	}
	a, b := cfg.Servers[0], cfg.Servers[1]
	if a.Command != "srv" || a.Args[1] != "" || a.Env["K"] != "" {
		t.Errorf("stdio expansion = %+v (an empty value counts as set, so no default)", a)
	}
	if b.URL != "https://example.test/mcp" || b.Headers["Authorization"] != "Bearer t0k" {
		t.Errorf("http expansion = %+v", b)
	}
	if len(cfg.Warnings) != 1 || !strings.Contains(cfg.Warnings[0], "${MISSING}") {
		t.Errorf("warnings = %v, want one for MISSING", cfg.Warnings)
	}
}

func TestParseConfigErrors(t *testing.T) {
	for name, body := range map[string]string{
		"bad json":     `{`,
		"unknown type": `{"mcpServers": {"x": {"type": "websocket", "url": "ws://x"}}}`,
		"no command":   `{"mcpServers": {"x": {"type": "stdio"}}}`,
		"no url":       `{"mcpServers": {"x": {"type": "http"}}}`,
		"nothing":      `{"mcpServers": {"x": {}}}`,
		"command+url":  `{"mcpServers": {"x": {"command": "srv", "url": "https://x.test"}}}`,
	} {
		if _, err := ParseConfig([]byte(body), lookupFrom(nil)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join(t.TempDir(), ConfigFile))
	if err != nil || len(cfg.Servers) != 0 {
		t.Fatalf("missing file: cfg %+v err %v, want empty and nil", cfg, err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(`{"mcpServers":{"x":{"type":"bogus"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(filepath.Join(dir, ConfigFile)); err == nil {
		t.Fatal("expected an error for an invalid file")
	}
}

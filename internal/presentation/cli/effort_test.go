package cli

import (
	"strings"
	"testing"
)

func TestParseEffort(t *testing.T) {
	for _, raw := range []string{"minimal", "LOW", " Medium ", "high"} {
		got, err := ParseEffort(raw)
		if err != nil || got != strings.ToLower(strings.TrimSpace(raw)) {
			t.Errorf("ParseEffort(%q) = %q, %v", raw, got, err)
		}
	}
	_, err := ParseEffort("max")
	if err == nil || !strings.Contains(err.Error(), "minimal, low, medium, high") {
		t.Fatalf("ParseEffort(max) error = %v, want the choices listed", err)
	}
}

func TestParseEffortFlagEnvAndDefault(t *testing.T) {
	t.Setenv("GOOST_EFFORT", "")
	cfg, err := Parse(nil)
	if err != nil || cfg.Effort != DefaultEffort {
		t.Fatalf("default effort = %q, %v", cfg.Effort, err)
	}

	t.Setenv("GOOST_EFFORT", "Low")
	if cfg, err = Parse(nil); err != nil || cfg.Effort != "low" {
		t.Fatalf("env effort = %q, %v", cfg.Effort, err)
	}
	if cfg, err = Parse([]string{"--effort", "minimal"}); err != nil || cfg.Effort != "minimal" {
		t.Fatalf("flag should win over env: %q, %v", cfg.Effort, err)
	}

	t.Setenv("GOOST_EFFORT", "turbo")
	if _, err := Parse(nil); err == nil || !strings.Contains(err.Error(), "unknown effort") {
		t.Fatalf("invalid env effort error = %v", err)
	}
	t.Setenv("GOOST_EFFORT", "")
	if _, err := Parse([]string{"--effort", "turbo"}); err == nil {
		t.Fatal("invalid --effort accepted")
	}
}

package cli

import (
	"flag"
	"strings"
	"testing"
)

func TestDefaultModel(t *testing.T) {
	t.Setenv("GOOST_MODEL", "")
	t.Setenv("GEMINI_MODEL", "")

	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "gemini-4-neon" {
		t.Fatalf("default model = %q, want gemini-4-neon", cfg.Model)
	}
}

func TestParseDefaultsAndEnv(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "from-gemini")
	t.Setenv("GOOST_MODEL", "gemini-custom")
	t.Setenv("GEMINI_MODEL", "ignored-when-goost-set")
	t.Setenv("GOOST_SKILLS_DIR", "/tmp/skills")

	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "gemini-custom" {
		t.Fatalf("model = %q", cfg.Model)
	}
	if cfg.APIKey != "from-gemini" {
		t.Fatalf("api key = %q", cfg.APIKey)
	}
	if cfg.SkillsDir != "/tmp/skills" {
		t.Fatalf("skills dir = %q", cfg.SkillsDir)
	}
	if cfg.Prompt != "" || cfg.Web {
		t.Fatalf("unexpected interactive defaults: %+v", cfg)
	}
}

func TestParseFlagsOverrideEnv(t *testing.T) {
	t.Setenv("GOOST_MODEL", "from-env")
	t.Setenv("GOOST_SKILLS_DIR", "/env/skills")
	t.Setenv("GOOGLE_API_KEY", "google-key")
	t.Setenv("GEMINI_API_KEY", "gemini-key")

	cfg, err := Parse([]string{"-p", "tighten errors", "--model", "gemini-flash-latest", "--skills", "/flag/skills"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Prompt != "tighten errors" {
		t.Fatalf("prompt = %q", cfg.Prompt)
	}
	if cfg.Model != "gemini-flash-latest" {
		t.Fatalf("model = %q", cfg.Model)
	}
	if cfg.SkillsDir != "/flag/skills" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.APIKey != "google-key" {
		t.Fatalf("GOOGLE_API_KEY should win, got %q", cfg.APIKey)
	}
}

func TestParseHelp(t *testing.T) {
	_, err := Parse([]string{"-h"})
	if err != flag.ErrHelp {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRejectsPositionals(t *testing.T) {
	_, err := Parse([]string{"hello"})
	if err == nil {
		t.Fatal("expected an error")
	}
}

func TestAuthSummaryPrefersADC(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_PROJECT", "my-gcp-project")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "asia-east1")
	t.Setenv("GOOGLE_API_KEY", "also-set")

	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Project != "my-gcp-project" || cfg.Location != "asia-east1" {
		t.Fatalf("project=%q location=%q", cfg.Project, cfg.Location)
	}
	if got := cfg.AuthSummary(); got != "ADC · Vertex AI (my-gcp-project / asia-east1)" {
		t.Fatalf("AuthSummary = %q", got)
	}
}

func TestParseLocationEnvFallbacks(t *testing.T) {
	t.Setenv("GOOGLE_CLOUD_LOCATION", "")
	t.Setenv("GOOGLE_CLOUD_REGION", "asia-east1")

	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Location != "asia-east1" {
		t.Fatalf("location = %q, want asia-east1 from GOOGLE_CLOUD_REGION", cfg.Location)
	}

	t.Setenv("GOOGLE_CLOUD_REGION", "")

	cfg, err = Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Location != DefaultLocation {
		t.Fatalf("location = %q, want %q", cfg.Location, DefaultLocation)
	}
}

func TestParseWeb(t *testing.T) {
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Web || cfg.Port != DefaultWebPort {
		t.Fatalf("defaults: Web=%v Port=%d, want false and %d", cfg.Web, cfg.Port, DefaultWebPort)
	}
	cfg, err = Parse([]string{"--web", "--port", "9191"})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Web || cfg.Port != 9191 {
		t.Fatalf("Web=%v Port=%d, want true and 9191", cfg.Web, cfg.Port)
	}
	for _, args := range [][]string{
		{"--web", "-p", "hi"},
		{"--web", "--port", "0"},
		{"--web", "--port", "70000"},
	} {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%q) succeeded, want an error", args)
		}
	}
}

func TestParseRejectsRemovedFlags(t *testing.T) {
	for _, args := range [][]string{{"--repo", "/work"}, {"--auto-approve"}, {"-y"}} {
		if _, err := Parse(args); err == nil {
			t.Errorf("Parse(%q) succeeded, want an unknown-flag error", args)
		}
	}
}

func TestUsageListsOnlyRealTUICommands(t *testing.T) {
	u := Usage()
	for _, cmd := range []string{"/skills", "/status", "/help", "/quit"} {
		if !strings.Contains(u, cmd) {
			t.Errorf("Usage does not list %s", cmd)
		}
	}
	for _, gone := range []string{"/improve", "auto-approve", "GOOST_REPO", "--repo"} {
		if strings.Contains(u, gone) {
			t.Errorf("Usage still mentions %q", gone)
		}
	}
}

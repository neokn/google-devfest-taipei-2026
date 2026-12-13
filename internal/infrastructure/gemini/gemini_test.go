package gemini

import (
	"strings"
	"testing"

	"google.golang.org/genai"
)

func TestResolveGeminiConfigPrefersADC(t *testing.T) {
	// When both Project and APIKey are set, ADC (Vertex AI) must win.
	modelName, cfg, err := resolveGeminiConfig(Config{
		Model:    "gemini-4-neon",
		Project:  "demo-proj",
		Location: "global",
		APIKey:   "unused-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if modelName != "gemini-4-neon" {
		t.Fatalf("model = %q", modelName)
	}
	if cfg.Backend != genai.BackendVertexAI || cfg.Project != "demo-proj" || cfg.Location != "global" {
		t.Fatalf("cfg = %+v", cfg)
	}
	if cfg.APIKey != "" {
		t.Fatalf("expected empty APIKey for ADC, got %q", cfg.APIKey)
	}
}

func TestResolveGeminiConfigFallsBackToAPIKey(t *testing.T) {
	modelName, cfg, err := resolveGeminiConfig(Config{
		Model:  "gemini-4-neon",
		APIKey: "key-123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if modelName != "gemini-4-neon" {
		t.Fatalf("model = %q", modelName)
	}
	if cfg.Backend != genai.BackendGeminiAPI || cfg.APIKey != "key-123" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestResolveGeminiConfigRequiresCredentials(t *testing.T) {
	_, _, err := resolveGeminiConfig(Config{Model: "gemini-4-neon"})
	if err == nil {
		t.Fatal("expected error when neither project nor API key is set")
	}
	if !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveGeminiConfigRequiresModel(t *testing.T) {
	_, _, err := resolveGeminiConfig(Config{
		Model:    "  ",
		Project:  "demo-proj",
		Location: "global",
		APIKey:   "key-123",
	})
	if err == nil {
		t.Fatal("expected error when model is empty")
	}
	if !strings.Contains(err.Error(), "model is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveGeminiConfigRequiresLocationForVertexAI(t *testing.T) {
	_, _, err := resolveGeminiConfig(Config{
		Model:   "gemini-4-neon",
		Project: "demo-proj",
		APIKey:  "key-123",
	})
	if err == nil {
		t.Fatal("expected error when project is set but location is empty")
	}
	if !strings.Contains(err.Error(), "location is required") {
		t.Fatalf("err = %v", err)
	}
}

// Package gemini builds the ADK Gemini model for goost: it turns an already-resolved
// Config into a model.LLM backed by Vertex AI (ADC) or the Gemini Developer API.
package gemini

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
	adkgemini "google.golang.org/adk/v2/model/gemini"
)

// Config configures how ADK connects to Gemini.
//
// It carries already-resolved values: this package never reads environment
// variables or applies defaults. The caller (internal/presentation/cli) resolves flags,
// environment variables, and defaults before filling these fields.
//
// ADC (Vertex AI) takes precedence whenever Project is set, in which case
// Location is required. Otherwise APIKey selects the Gemini Developer API.
type Config struct {
	Model    string
	Project  string
	Location string
	APIKey   string
}

// New builds the ADK Gemini model from an already-resolved Config,
// preferring Vertex AI with ADC and falling back to a Gemini Developer API key.
// Environment variables and defaults are the caller's responsibility (see
// internal/presentation/cli).
func New(ctx context.Context, cfg Config) (model.LLM, error) {
	modelName, clientCfg, err := resolveGeminiConfig(cfg)
	if err != nil {
		return nil, err
	}
	return adkgemini.NewModel(ctx, modelName, clientCfg)
}

func resolveGeminiConfig(cfg Config) (string, *genai.ClientConfig, error) {
	modelName := strings.TrimSpace(cfg.Model)
	if modelName == "" {
		return "", nil, fmt.Errorf("model is required")
	}

	if project := strings.TrimSpace(cfg.Project); project != "" {
		location := strings.TrimSpace(cfg.Location)
		if location == "" {
			return "", nil, fmt.Errorf("location is required for Vertex AI")
		}
		return modelName, &genai.ClientConfig{
			Backend:  genai.BackendVertexAI,
			Project:  project,
			Location: location,
			// Credentials left nil so genai uses Application Default Credentials (ADC).
		}, nil
	}

	if apiKey := strings.TrimSpace(cfg.APIKey); apiKey != "" {
		return modelName, &genai.ClientConfig{
			Backend: genai.BackendGeminiAPI,
			APIKey:  apiKey,
		}, nil
	}

	return "", nil, fmt.Errorf("set GOOGLE_CLOUD_PROJECT (with gcloud ADC) or GOOGLE_API_KEY / GEMINI_API_KEY to call Gemini")
}

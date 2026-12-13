package dotenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDotEnvDoesNotOverrideExistingEnv(t *testing.T) {
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env")
	content := "# comment\nexport GOOGLE_CLOUD_PROJECT=\"from-dotenv\"\nGOOGLE_CLOUD_LOCATION='asia-east1'\nGOOST_MODEL=from-dotenv-model # trailing comment\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOOGLE_CLOUD_PROJECT", "")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "")
	t.Setenv("GOOST_MODEL", "from-shell")
	// Unset empty vars so godotenv treats them as unset.
	_ = os.Unsetenv("GOOGLE_CLOUD_PROJECT")
	_ = os.Unsetenv("GOOGLE_CLOUD_LOCATION")

	if err := Load(dir, filepath.Join(dir, "missing")); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("GOOGLE_CLOUD_PROJECT"); got != "from-dotenv" {
		t.Fatalf("GOOGLE_CLOUD_PROJECT = %q, want from-dotenv", got)
	}
	if got := os.Getenv("GOOGLE_CLOUD_LOCATION"); got != "asia-east1" {
		t.Fatalf("GOOGLE_CLOUD_LOCATION = %q, want asia-east1", got)
	}
	if got := os.Getenv("GOOST_MODEL"); got != "from-shell" {
		t.Fatalf("GOOST_MODEL = %q, shell env should win", got)
	}
}

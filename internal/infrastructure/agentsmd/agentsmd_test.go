package agentsmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func openRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func writeAgentsMD(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadReturnsTrimmedContent(t *testing.T) {
	dir := t.TempDir()
	writeAgentsMD(t, dir, "\n# Project Rules\n\n- 一律使用台灣繁體中文回覆。\n\n")

	got, err := Load(openRoot(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Project Rules\n\n- 一律使用台灣繁體中文回覆。"; got != want {
		t.Fatalf("Load = %q, want %q", got, want)
	}
}

func TestLoadMissingFileIsNotAnError(t *testing.T) {
	got, err := Load(openRoot(t, t.TempDir()))
	if err != nil || got != "" {
		t.Fatalf("Load = %q, %v; want empty, nil", got, err)
	}
}

func TestLoadBlankFileIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	writeAgentsMD(t, dir, " \n\t\n ")

	got, err := Load(openRoot(t, dir))
	if err != nil || got != "" {
		t.Fatalf("Load = %q, %v; want empty, nil", got, err)
	}
}

// A file over the cap is cut to MaxBytes, never through a multi-byte
// character, and says it was cut.
func TestLoadTruncatesAtUTF8Boundary(t *testing.T) {
	dir := t.TempDir()
	// "中" is 3 bytes, and MaxBytes is not a multiple of 3, so a plain byte cut
	// would split a character.
	writeAgentsMD(t, dir, strings.Repeat("中", MaxBytes/3+100))

	got, err := Load(openRoot(t, dir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(got, TruncatedMarker) {
		t.Fatalf("truncated content does not end with the marker: %q", got[max(0, len(got)-80):])
	}
	body := strings.TrimSuffix(got, TruncatedMarker)
	if !utf8.ValidString(body) {
		t.Fatal("truncated content is not valid UTF-8")
	}
	if len(body) > MaxBytes || len(body) < MaxBytes-utf8.UTFMax {
		t.Fatalf("truncated body is %d bytes, want just under %d", len(body), MaxBytes)
	}
}

func TestLoadAtExactlyMaxBytesIsNotTruncated(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("a", MaxBytes)
	writeAgentsMD(t, dir, content)

	got, err := Load(openRoot(t, dir))
	if err != nil || got != content {
		t.Fatalf("Load = %d bytes, %v; want the whole %d-byte file", len(got), err, MaxBytes)
	}
}

// AGENTS.md is a symlink to a file outside the workspace: os.Root refuses it,
// so the secret never reaches the system instruction.
func TestLoadRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	secret := filepath.Join(base, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "workspace")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(ws, FileName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	got, err := Load(openRoot(t, ws))
	if err == nil {
		t.Fatalf("Load followed a symlink out of the workspace: %q", got)
	}
	if strings.Contains(got, "TOP-SECRET") {
		t.Fatal("secret leaked into the loaded content")
	}
}

// A symlink that stays inside the workspace is refused too: it could point
// AGENTS.md at a git-ignored .env.
func TestLoadRejectsSymlinkInsideWorkspace(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".env"), []byte("API_KEY=TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".env", filepath.Join(ws, FileName)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	got, err := Load(openRoot(t, ws))
	if err == nil || strings.Contains(got, "TOP-SECRET") {
		t.Fatalf("Load followed an in-workspace symlink: %q, %v", got, err)
	}
}

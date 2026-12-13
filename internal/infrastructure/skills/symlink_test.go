package skills

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Skill files are read outside the sandbox, so a symlink planted in a skill
// must not reach files outside the skills directory.
func TestSkillResourcesCannotFollowSymlinksOut(t *testing.T) {
	root := t.TempDir()
	secret := filepath.Join(root, "outside-secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "skills", "leaky")
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: leaky\ndescription: test\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "references", "ok.txt"), []byte("FINE"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "references", "leak.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	cat, err := Load(context.Background(), Config{WorkDir: root})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cat.Close() })
	read := func(p string) (string, error) {
		rc, err := cat.source.LoadResource(context.Background(), "leaky", p)
		if err != nil {
			return "", err
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return string(b), err
	}
	if got, err := read("references/ok.txt"); err != nil || got != "FINE" {
		t.Fatalf("regular resource: %q %v", got, err)
	}
	if got, err := read("references/leak.txt"); err == nil || strings.Contains(got, "TOP-SECRET") {
		t.Fatalf("symlinked resource escaped the skills dir: %q %v", got, err)
	}
}

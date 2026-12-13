package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestListFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := openSandbox(t, dir)

	res, err := ws.ListFiles(ListFilesArgs{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0] != "hello.txt" {
		t.Fatalf("unexpected files: %v", res.Files)
	}
	if _, err := ws.ListFiles(ListFilesArgs{Dir: "../outside"}); err == nil {
		t.Fatal("expected error for dir escaping workspace")
	}
}

func TestEditFile(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "app.go")
	if err := os.WriteFile(target, []byte("line1\nfoo\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := openSandbox(t, dir)

	if _, err := ws.EditFile(EditFileArgs{Path: "app.go", OldText: "foo", NewText: "bar"}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "line1\nbar\nline3\n" {
		t.Fatalf("unexpected edited content: %q", string(got))
	}

	if _, err := ws.EditFile(EditFileArgs{Path: "app.go", OldText: "missing", NewText: "x"}); err == nil {
		t.Fatal("expected error when old_text is not found")
	}
	if _, err := ws.EditFile(EditFileArgs{Path: "app.go", OldText: "line", NewText: "L"}); err == nil {
		t.Fatal("expected error when old_text matches multiple times")
	}
	if _, err := ws.EditFile(EditFileArgs{Path: "app.go", OldText: "", NewText: "x"}); err == nil {
		t.Fatal("expected error for empty old_text")
	}
	if _, err := ws.EditFile(EditFileArgs{Path: "../escape.txt", OldText: "a", NewText: "b"}); err == nil {
		t.Fatal("expected error for path escaping workspace")
	}
}

func TestEditFileRejectsGitPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, ".git", "config")
	if err := os.WriteFile(target, []byte("foo"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := openSandbox(t, dir)

	if _, err := ws.EditFile(EditFileArgs{Path: ".git/config", OldText: "foo", NewText: "bar"}); err == nil {
		t.Fatal("expected error for modifying .git path")
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "foo" {
		t.Fatalf(".git/config was modified: %q", string(got))
	}
}

func TestSymlinkEscapeBlockedByOSRoot(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := os.Symlink(secret, filepath.Join(dir, "leak.txt")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "out_dir")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable on Windows: %v", err)
		}
		t.Fatal(err)
	}

	ws := openSandbox(t, dir)

	if _, err := ws.EditFile(EditFileArgs{Path: "leak.txt", OldText: "original", NewText: "pwned"}); err == nil {
		t.Fatal("expected os.Root to block editing symlink escaping root")
	}

	got, err := os.ReadFile(secret)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "original" {
		t.Fatalf("outside file was modified: %q", string(got))
	}
}

func TestWorkspaceTools(t *testing.T) {
	ws := openSandbox(t, t.TempDir())

	registered, err := ws.WorkspaceTools()
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if len(registered) != 2 {
		t.Fatalf("expected 2 tools, got %d", len(registered))
	}
	for i, want := range []string{"list_files", "edit_file"} {
		if got := registered[i].Name(); got != want {
			t.Fatalf("registered[%d] = %q, want %q", i, got, want)
		}
	}
}

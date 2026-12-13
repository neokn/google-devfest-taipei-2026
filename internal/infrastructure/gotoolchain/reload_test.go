package gotoolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestBuildAndSwapSuccess(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "bin", "goost")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var calls [][]string
	b := Builder{
		RepoDir: dir,
		Target:  target,
		Run: func(_ context.Context, runDir, name string, args ...string) ([]byte, error) {
			if runDir != dir {
				t.Fatalf("runDir = %q, want %q", runDir, dir)
			}
			calls = append(calls, append([]string{name}, args...))
			if len(args) >= 3 && args[0] == "build" && args[1] == "-o" {
				if err := os.WriteFile(args[2], []byte("new-binary"), 0o755); err != nil {
					return nil, err
				}
			}
			return []byte("ok"), nil
		},
	}

	got, err := b.BuildAndSwap(context.Background())
	if err != nil {
		t.Fatalf("BuildAndSwap failed: %v", err)
	}
	if got != target {
		t.Fatalf("target = %q, want %q", got, target)
	}
	if len(calls) != 3 {
		t.Fatalf("expected 3 commands, got %v", calls)
	}
	if calls[0][0] != "go" || calls[0][1] != "build" {
		t.Fatalf("first command = %v", calls[0])
	}
	if !reflect.DeepEqual(calls[1], []string{"go", "vet", "./..."}) {
		t.Fatalf("second command = %v", calls[1])
	}
	if !reflect.DeepEqual(calls[2], []string{"go", "test", "./..."}) {
		t.Fatalf("third command = %v", calls[2])
	}

	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new-binary" {
		t.Fatalf("binary content = %q, want new-binary", string(data))
	}

	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected no leftover temp files, got %d entries", len(entries))
	}
}

func TestBuildAndSwapKeepsOldBinaryOnVetFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "bin", "goost")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	var steps []string
	b := Builder{
		RepoDir: dir,
		Target:  target,
		Run: func(_ context.Context, _ string, _ string, args ...string) ([]byte, error) {
			steps = append(steps, args[0])
			if args[0] == "build" {
				_ = os.WriteFile(args[2], []byte("broken-binary"), 0o755)
				return nil, nil
			}
			if args[0] == "vet" {
				return []byte("vet error detail"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}

	_, err := b.BuildAndSwap(context.Background())
	if err == nil || !strings.Contains(err.Error(), "vet error detail") {
		t.Fatalf("expected vet error detail, got %v", err)
	}
	if !reflect.DeepEqual(steps, []string{"build", "vet"}) {
		t.Fatalf("steps = %v, should stop after vet", steps)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old-binary" {
		t.Fatalf("old binary was overwritten: %q", string(data))
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temp binary was not cleaned up: %d entries", len(entries))
	}
}

func TestBuildAndSwapKeepsOldBinaryOnTestFailure(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "bin", "goost")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	b := Builder{
		RepoDir: dir,
		Target:  target,
		Run: func(_ context.Context, _ string, _ string, args ...string) ([]byte, error) {
			if args[0] == "build" {
				_ = os.WriteFile(args[2], []byte("failing-test-binary"), 0o755)
			}
			if args[0] == "test" {
				return []byte("FAIL internal/infrastructure/sandbox"), errors.New("exit status 1")
			}
			return nil, nil
		},
	}

	_, err := b.BuildAndSwap(context.Background())
	if err == nil || !strings.Contains(err.Error(), "FAIL internal/infrastructure/sandbox") {
		t.Fatalf("expected test failure output, got %v", err)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "old-binary" {
		t.Fatalf("old binary was overwritten: %q", string(data))
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("temp binary was not cleaned up: %d entries", len(entries))
	}
}

func TestDefaultTargetAddsExeOnWindows(t *testing.T) {
	got := DefaultTarget(t.TempDir())
	wantSuffix := filepath.Join("bin", "goost")
	if runtime.GOOS == "windows" {
		wantSuffix = filepath.Join("bin", "goost.exe")
	}
	if !strings.HasSuffix(got, wantSuffix) {
		t.Fatalf("DefaultTarget() = %q, want suffix %q", got, wantSuffix)
	}
}

func TestCleanupOldBinaries(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "goost.exe")
	old1 := target + ".old"
	old2 := target + ".old.12345"
	for _, p := range []string{target, old1, old2} {
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	CleanupOldBinaries(target)

	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target should remain intact: %v", err)
	}
	for _, p := range []string{old1, old2} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("backup %q was not removed (err=%v)", p, err)
		}
	}
}

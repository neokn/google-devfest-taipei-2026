// Package gotoolchain drives the Go toolchain and the OS to verify, build, swap, and
// re-exec the goost binary in place.
package gotoolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Runner executes a command in dir and returns combined stdout/stderr output.
type Runner func(ctx context.Context, dir, name string, args ...string) ([]byte, error)

// Builder builds and verifies a new goost binary before atomically replacing Target.
type Builder struct {
	RepoDir string
	Target  string
	Run     Runner
}

// DefaultTarget returns the binary path to update and re-exec.
// When the current executable already lives inside repoDir, it is reused;
// otherwise <repoDir>/bin/goost is used (for example when started via `go run`).
func DefaultTarget(repoDir string) string {
	binaryName := "goost"
	if runtime.GOOS == "windows" {
		binaryName = "goost.exe"
	}
	fallback := filepath.Join(repoDir, "bin", binaryName)
	exe, err := os.Executable()
	if err != nil {
		return fallback
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	rel, err := filepath.Rel(repoDir, exe)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fallback
	}
	return exe
}

// BuildAndSwap runs go build (to a temp path), go vet, and go test.
// Only if all three pass does it atomically rename the new binary onto Target.
func (b Builder) BuildAndSwap(ctx context.Context) (string, error) {
	repoDir := b.RepoDir
	if repoDir == "" {
		repoDir = "."
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return "", fmt.Errorf("resolve repo dir: %w", err)
	}
	target := b.Target
	if target == "" {
		target = DefaultTarget(absRepo)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("prepare binary dir: %w", err)
	}

	run := b.Run
	if run == nil {
		run = defaultRunner
	}

	tmp := fmt.Sprintf("%s.reload.%d", target, os.Getpid())
	swapped := false
	defer func() {
		if !swapped {
			_ = os.Remove(tmp)
		}
	}()

	steps := []struct {
		label string
		name  string
		args  []string
	}{
		{label: "go build", name: "go", args: []string{"build", "-o", tmp, "./cmd/goost"}},
		{label: "go vet", name: "go", args: []string{"vet", "./..."}},
		{label: "go test", name: "go", args: []string{"test", "./..."}},
	}

	for _, step := range steps {
		out, err := run(ctx, absRepo, step.name, step.args...)
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return "", fmt.Errorf("%s failed: %w\n%s", step.label, err, msg)
			}
			return "", fmt.Errorf("%s failed: %w", step.label, err)
		}
	}

	CleanupOldBinaries(target)

	if err := swapBinary(tmp, target); err != nil {
		return "", fmt.Errorf("swap binary: %w", err)
	}
	swapped = true
	return target, nil
}

// CleanupOldBinaries removes leftover .old backup binaries from previous Windows
// reloads on a best-effort basis; files still locked by an active parent process
// are left for a later run.
func CleanupOldBinaries(target string) {
	if target == "" {
		return
	}
	for _, pattern := range []string{target + ".old", target + ".old.*"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
}

func defaultRunner(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

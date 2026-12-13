//go:build windows

package gotoolchain

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReloadHelperProcess(t *testing.T) {
	switch os.Getenv("GOOST_RELOAD_TEST_HELPER") {
	case "sleep":
		_, _ = os.Stdout.WriteString("ready\n")
		time.Sleep(30 * time.Second)
	case "echo":
		outPath := os.Getenv("GOOST_RELOAD_TEST_OUT")
		val := os.Getenv("GOOST_RELOAD_TEST_VAL")
		content := val + "\n" + strings.Join(os.Args[1:], " ")
		if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
			os.Exit(3)
		}
	}
}

func TestSwapBinaryReplacesRunningExecutableOnWindows(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	target := filepath.Join(dir, "goost.exe")
	if err := os.WriteFile(target, data, 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(target, "-test.run=^TestReloadHelperProcess$")
	cmd.Env = append(os.Environ(), "GOOST_RELOAD_TEST_HELPER=sleep")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	scanner := bufio.NewScanner(stdout)
	if !scanner.Scan() || strings.TrimSpace(scanner.Text()) != "ready" {
		t.Fatalf("helper did not become ready (err=%v)", scanner.Err())
	}

	tmp := target + ".reload.test"
	if err := os.WriteFile(tmp, []byte("new-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := swapBinary(tmp, target); err != nil {
		t.Fatalf("swapBinary while target running failed: %v", err)
	}

	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new-binary" {
		t.Fatalf("target content = %q, want new-binary", string(got))
	}
	if _, err := os.Stat(target + ".old"); err != nil {
		t.Fatalf("expected .old backup while running exe is locked: %v", err)
	}

	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	waited = true

	CleanupOldBinaries(target)
	if _, err := os.Stat(target + ".old"); !os.IsNotExist(err) {
		t.Fatalf("expected .old backup to be cleaned up, err=%v", err)
	}
}

func TestExecRunsChildWithArgsAndEnvOnWindows(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(t.TempDir(), "out.txt")
	env := append(os.Environ(),
		"GOOST_RELOAD_TEST_HELPER=echo",
		"GOOST_RELOAD_TEST_VAL=ok",
		"GOOST_RELOAD_TEST_OUT="+outPath,
	)
	args := []string{self, "-test.run=^TestReloadHelperProcess$", "--", "arg1"}
	if err := Exec(self, args, env); err != nil {
		t.Fatalf("Exec failed: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "ok") || !strings.Contains(string(got), "arg1") {
		t.Fatalf("child output = %q, want ok and arg1", string(got))
	}
}

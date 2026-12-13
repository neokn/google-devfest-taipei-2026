//go:build windows

package gotoolchain

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
)

func swapBinary(tmp, target string) error {
	if err := os.Rename(tmp, target); err == nil {
		return nil
	}
	// Windows locks a running .exe against overwrite, but allows renaming it out
	// of the way so the new binary can take its path.
	old := target + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(old); err == nil {
		old = fmt.Sprintf("%s.old.%d", target, os.Getpid())
	}
	if err := os.Rename(target, old); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Rename(old, target)
		return err
	}
	return nil
}

// Exec runs binary as a foreground child process on Windows (which lacks
// syscall.Exec), preserving flags, standard streams, and environment.
func Exec(binary string, args, env []string) error {
	var cmdArgs []string
	if len(args) > 1 {
		cmdArgs = args[1:]
	}
	cmd := exec.Command(binary, cmdArgs...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = env

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.ExitCode())
		}
		return err
	}
	return nil
}

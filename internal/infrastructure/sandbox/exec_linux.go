//go:build linux

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"

	"mvdan.cc/sh/v3/interp"
)

func execSandboxedBinary(
	ctx context.Context,
	policy Policy,
	workDir string,
	envList []string,
	cmdArgs []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
) error {
	if len(cmdArgs) == 0 {
		return fmt.Errorf("empty command")
	}

	binPath, err := exec.LookPath(cmdArgs[0])
	if err != nil {
		return fmt.Errorf("lookup binary %q: %w", cmdArgs[0], err)
	}
	realBin, err := filepath.EvalSymlinks(binPath)
	if err != nil {
		realBin = binPath
	}

	// The host is mounted read-only at /, so realBin is visible unless it lives
	// under a hidden home dot directory that is not allowlisted.
	bwrapArgs, err := bwrapMountArgs(policy)
	if err != nil {
		return err
	}

	bwrapArgs = append(bwrapArgs,
		"--chdir", workDir,
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--new-session",
		"--die-with-parent",
		"--",
		realBin,
	)
	bwrapArgs = append(bwrapArgs, cmdArgs[1:]...)

	cmd := exec.CommandContext(ctx, "bwrap", bwrapArgs...)
	cmd.Env = envList
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return interp.ExitStatus(exitErr.ExitCode())
		}
		return err
	}
	return nil
}

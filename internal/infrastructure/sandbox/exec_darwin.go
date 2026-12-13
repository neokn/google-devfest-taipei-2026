//go:build darwin

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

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

	secrets, err := policy.blockedSecrets()
	if err != nil {
		return err
	}
	profile, err := seatbeltProfile(policy, secrets)
	if err != nil {
		return err
	}

	args := make([]string, 0, 3+len(cmdArgs)-1)
	args = append(args, "-p", profile, binPath)
	args = append(args, cmdArgs[1:]...)

	cmd := exec.CommandContext(ctx, "sandbox-exec", args...)
	cmd.Dir = workDir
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

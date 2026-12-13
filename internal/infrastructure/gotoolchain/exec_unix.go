//go:build !windows

package gotoolchain

import (
	"os"
	"syscall"
)

func swapBinary(tmp, target string) error {
	return os.Rename(tmp, target)
}

// Exec replaces the current process with binary, preserving flags and environment.
func Exec(binary string, args, env []string) error {
	argv := []string{binary}
	if len(args) > 1 {
		argv = append(argv, args[1:]...)
	}
	return syscall.Exec(binary, argv, env)
}

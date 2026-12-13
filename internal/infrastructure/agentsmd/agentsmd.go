// Package agentsmd reads the workspace's AGENTS.md, the project rules goost
// appends to its agents' system instructions at startup.
package agentsmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

// FileName is the file read from the workspace root.
const FileName = "AGENTS.md"

// MaxBytes caps how much of AGENTS.md is read: it rides along in every model
// turn, so a large file would eat the context window.
const MaxBytes = 32 * 1024

// TruncatedMarker ends the content when the file is longer than MaxBytes.
const TruncatedMarker = "\n\n[AGENTS.md truncated at 32 KB]"

// Load reads AGENTS.md through root and refuses anything but a regular file,
// so a symlink, inside or outside the workspace, is never followed. A missing
// or blank file is not an error and returns "". Content past MaxBytes is cut at a UTF-8 boundary and
// ends with TruncatedMarker.
func Load(root *os.Root) (string, error) {
	// os.Root still follows a symlink that stays inside the workspace, so a
	// cloned repo could ship AGENTS.md -> .env and put the user's secrets in
	// every model turn. Only a regular file is read.
	info, err := root.Lstat(FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read %s: %w", FileName, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("read %s: not a regular file (%s)", FileName, info.Mode().Type())
	}
	f, err := root.Open(FileName)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", FileName, err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", FileName, err)
	}
	truncated := len(data) > MaxBytes
	if truncated {
		data = data[:MaxBytes]
		data = dropPartialRune(data)
	}
	content := strings.TrimSpace(string(data))
	if content == "" {
		return "", nil
	}
	if truncated {
		content += TruncatedMarker
	}
	return content, nil
}

// dropPartialRune removes a multi-byte character that the byte cap split, so
// the cut never leaves invalid UTF-8 at the end.
func dropPartialRune(b []byte) []byte {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return b[:i]
			}
			return b
		}
	}
	return b
}

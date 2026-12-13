// Package archtest enforces the layer boundaries of the module with the
// compiler's own view of the import graph. It has no production code: the
// tests run `go list` and fail when a package imports across a forbidden line.
//
// Only direct, non-test imports of the host GOOS/GOARCH build are checked.
package archtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const modulePath = "github.com/neokn/goost"

// pkg is the part of `go list -json` this test reads.
type pkg struct {
	ImportPath string
	Imports    []string // production imports only; TestImports is not read
}

// rule says what packages under layer may import. check returns why an import
// is not allowed, or "" when it is.
type rule struct {
	name  string
	layer string // import path prefix; matches the path itself and everything below it
	check func(imp string) string
}

// coreForbiddenStdlib are stdlib packages the core must not reach for, matched
// exactly: they are how code touches the machine instead of the domain.
var coreForbiddenStdlib = []string{"os", "os/exec", "net", "net/http", "syscall"}

var rules = []rule{
	{
		name:  "core imports only stdlib and core",
		layer: modulePath + "/internal/core",
		check: func(imp string) string {
			if contains(coreForbiddenStdlib, imp) {
				return "core must not import " + imp
			}
			if isStdlib(imp) || under(imp, modulePath+"/internal/core") {
				return ""
			}
			return "core may import only stdlib and " + modulePath + "/internal/core/**"
		},
	},
	{
		name:  "presentation stays off infrastructure, ports and vendor SDKs",
		layer: modulePath + "/internal/presentation",
		check: func(imp string) string {
			for _, banned := range []string{
				modulePath + "/internal/infrastructure",
				modulePath + "/internal/core/port",
				"google.golang.org",
				"mvdan.cc",
			} {
				if under(imp, banned) {
					return "presentation must not import " + banned + "/**"
				}
			}
			return ""
		},
	},
	{
		name:  "infrastructure stays off presentation",
		layer: modulePath + "/internal/infrastructure",
		check: func(imp string) string {
			if banned := modulePath + "/internal/presentation"; under(imp, banned) {
				return "infrastructure must not import " + banned + "/**"
			}
			return ""
		},
	},
}

func TestLayerBoundaries(t *testing.T) {
	pkgs := listPackages(t)

	for _, r := range rules {
		t.Run(r.name, func(t *testing.T) {
			var violations []string
			scanned := 0
			for _, p := range pkgs {
				if !under(p.ImportPath, r.layer) {
					continue
				}
				scanned++
				for _, imp := range p.Imports {
					if why := r.check(imp); why != "" {
						violations = append(violations, p.ImportPath+" -> "+imp+"  ("+why+")")
					}
				}
			}
			if scanned == 0 {
				t.Fatalf("no package matches %s/**; the rule would pass on an empty set", r.layer)
			}
			sort.Strings(violations)
			if len(violations) > 0 {
				t.Errorf("%d forbidden import(s) under %s/**:\n  %s",
					len(violations), r.layer, strings.Join(violations, "\n  "))
			}
		})
	}
}

// TestRuleChecks pins what each rule accepts and rejects, so a loosened rule
// fails here even while the real tree still happens to comply.
func TestRuleChecks(t *testing.T) {
	byLayer := map[string]rule{}
	for _, r := range rules {
		byLayer[strings.TrimPrefix(r.layer, modulePath+"/internal/")] = r
	}
	cases := []struct {
		layer, imp string
		ok         bool
	}{
		{"core", "context", true},
		{"core", "net/url", true},
		{"core", "os/signal", true},
		{"core", modulePath + "/internal/core/port/assistant", true},
		{"core", "os", false},
		{"core", "os/exec", false},
		{"core", "net", false},
		{"core", "net/http", false},
		{"core", "syscall", false},
		{"core", "google.golang.org/genai", false},
		{"core", modulePath + "/internal/infrastructure/adk", false},
		{"core", modulePath + "/internal/coreextra", false},
		{"presentation", "os", true},
		{"presentation", "github.com/charmbracelet/lipgloss", true},
		{"presentation", modulePath + "/internal/presentation/transcript", true},
		{"presentation", modulePath + "/internal/core/component/conversation/application/usecase/sendprompt", true},
		{"presentation", modulePath + "/internal/infrastructure/adk", false},
		{"presentation", modulePath + "/internal/core/port/assistant", false},
		{"presentation", "google.golang.org/genai", false},
		{"presentation", "google.golang.org/adk/v2/tool", false},
		{"presentation", "mvdan.cc/sh/v3/syntax", false},
		{"infrastructure", "os", true},
		{"infrastructure", "google.golang.org/genai", true},
		{"infrastructure", modulePath + "/internal/core/port/assistant", true},
		{"infrastructure", modulePath + "/internal/presentation/tui", false},
	}
	for _, tc := range cases {
		r, found := byLayer[tc.layer]
		if !found {
			t.Fatalf("no rule for layer %q", tc.layer)
		}
		if got := r.check(tc.imp) == ""; got != tc.ok {
			t.Errorf("%s rule on %q: allowed = %v, want %v", tc.layer, tc.imp, got, tc.ok)
		}
	}
}

// under reports whether path is prefix or lives below it (prefix/**).
func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// isStdlib applies the go command's own test: stdlib paths have no dot in the
// first element.
func isStdlib(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// listPackages runs `go list -json ./...` from the module root.
func listPackages(t *testing.T) []pkg {
	t.Helper()
	root := moduleRoot(t)

	cmd := exec.Command("go", "list", "-json", "./...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			stderr = exitErr.Stderr
		}
		t.Fatalf("go list -json ./... in %s: %v\n%s", root, err, stderr)
	}

	// The output is a stream of JSON objects, not an array.
	var pkgs []pkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	touchSources(t, root)
	return pkgs
}

// touchSources walks every directory and .go file of the module from this test
// process. `go list` reads them in a child process, which the test cache cannot
// see; opening them here makes the cache key depend on them, so a plain
// `go test ./...` (as /reload runs it) re-runs this test after any source
// change, including a new package directory.
func touchSources(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "bin", "testdata":
				return fs.SkipDir
			}
			_, err := os.ReadDir(path)
			return err
		}
		if strings.HasSuffix(path, ".go") {
			_, err := os.ReadFile(path)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module sources: %v", err)
	}
}

// moduleRoot is the directory holding go.mod, as the go command resolves it.
func moduleRoot(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		t.Fatalf("go env GOMOD: %v", err)
	}
	gomod := strings.TrimSpace(string(out))
	if gomod == "" || gomod == os.DevNull {
		t.Fatalf("not inside a Go module (GOMOD = %q)", gomod)
	}
	return filepath.Dir(gomod)
}

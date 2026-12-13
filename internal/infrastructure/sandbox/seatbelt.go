package sandbox

import (
	"fmt"
	"path"
	"strings"
	"unicode"
)

// seatbeltProfile renders p as a macOS sandbox-exec (SBPL) profile. SBPL applies
// the last matching rule, so the order below is the policy:
//
//  1. allow everything, then deny every write;
//  2. re-allow writes to the workspace, temp dirs and the /dev nodes tools use;
//  3. deny the keychain (securityd and ~/Library/Keychains), then reading the
//     content of first-level dot entries of Home (stat stays
//     allowed so tools can still walk past them);
//  4. re-allow the HomeDotAllow paths for reading;
//  5. re-allow the workspace for reading and writing;
//  6. deny writing Policy.ProtectedFiles;
//  7. deny the blocked workspace secret files (Policy.blockedSecrets) last.
func seatbeltProfile(p Policy, secrets []string) (string, error) {
	for _, dir := range append([]string{p.Home, p.Workspace}, p.TempDirs...) {
		if !path.IsAbs(dir) || strings.ContainsAny(dir, "\"\n") {
			return "", fmt.Errorf("sandbox policy path %q is not usable in a seatbelt profile", dir)
		}
	}
	var b strings.Builder
	b.WriteString("(version 1)\n(allow default)\n(deny file-write*)\n")

	b.WriteString("(allow file-write*")
	for _, t := range p.TempDirs {
		fmt.Fprintf(&b, " (subpath %q)", t)
	}
	b.WriteString(` (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty") (literal "/dev/dtracehelper") (regex #"^/dev/fd/"))` + "\n")

	// No keychain access: goost keeps MCP OAuth tokens there, and the security
	// tool (which created the items, so the keychain trusts it) would hand them
	// to any sandboxed command. Blocking the daemon and the keychain files keeps
	// TLS, git and go working; only Keychain-backed credential helpers fail.
	b.WriteString(`(deny mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.securityd.xpc"))` + "\n")
	fmt.Fprintf(&b, "(deny file-read* file-write* (subpath %q))\n", path.Join(p.Home, "Library", "Keychains"))

	homeDot := fmt.Sprintf(`(regex #"^%s/\.[^/]+(/|$)")`, sbplRegexQuote(p.Home))
	fmt.Fprintf(&b, "(deny file-read* %s)\n(allow file-read-metadata %s)\n", homeDot, homeDot)

	if len(p.HomeDotAllow) > 0 {
		b.WriteString("(allow file-read*")
		for _, a := range p.HomeDotAllow {
			fmt.Fprintf(&b, " (subpath %q)", path.Join(p.Home, a))
		}
		b.WriteString(")\n")
	}

	fmt.Fprintf(&b, "(allow file-read* file-write* (subpath %q))\n", p.Workspace)
	for _, f := range p.ProtectedFiles {
		// A regex, not a literal, so the rule also covers a file that does not
		// exist yet, in any letter case (APFS is case-insensitive).
		fmt.Fprintf(&b, "(deny file-write* (regex #\"^%s/%s$\"))\n", sbplRegexQuote(p.Workspace), caseInsensitiveRegex(f))
	}
	if len(secrets) > 0 {
		b.WriteString("(deny file-read* file-write*")
		for _, s := range secrets {
			if strings.ContainsAny(s, "\"\n") {
				return "", fmt.Errorf("secret path %q is not usable in a seatbelt profile", s)
			}
			fmt.Fprintf(&b, " (literal %q)", s)
		}
		b.WriteString(")\n")
	}
	return b.String(), nil
}

// sbplRegexQuote escapes the regex metacharacters of a literal path for use
// inside an SBPL #"..." regex.
func sbplRegexQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.^$|()[]{}*+?`, r) {
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// caseInsensitiveRegex quotes name and turns each letter into a [xX] class.
func caseInsensitiveRegex(name string) string {
	var b strings.Builder
	for _, r := range sbplRegexQuote(name) {
		if lo, up := unicode.ToLower(r), unicode.ToUpper(r); lo != up {
			fmt.Fprintf(&b, "[%c%c]", lo, up)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

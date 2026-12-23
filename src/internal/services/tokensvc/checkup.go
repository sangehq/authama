package tokensvc

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/sangehq/authama/src/internal/core/tokens"
	"github.com/sangehq/authama/src/internal/platform"
	"github.com/sangehq/authama/src/internal/util/perms"
)

// Finding is one line of the token audit.
type Finding struct {
	Level  string // ok | absent | warn | note
	Target string
	Text   string
	// Path, Mode and Missing let a page lay the finding out rather than print
	// Text: the file looked at, its permission bits ("0600", or "ACL" on
	// Windows), and for a .gitignore the secret file names it does not cover.
	Path    string
	Mode    string
	Missing []string
}

// Checkup reports, for each target (the set's, or every one), whether its
// file exists and is owner-only, that a present auth.json overrides
// $COMPOSER_AUTH, and, for a project, whether its .gitignore covers the files
// that hold secrets.
// failed is set when anything needs fixing.
func (e Env) Checkup(set *tokens.Set, project string) (out []Finding, failed bool) {
	targets := set.Targets()
	if len(targets) == 0 {
		targets = tokens.Targets()
	}
	for _, t := range targets {
		path := e.TargetPath(t, project)
		if !exists(path) {
			out = append(out, Finding{Level: "absent", Target: t, Text: fmt.Sprintf("%s: %s  (absent)", t, path), Path: path})
			continue
		}
		if harmlessDocker(t, path) {
			out = append(out, Finding{Level: "note", Target: t, Text: dockerNote(t, path), Path: path, Mode: modeString(path)})
			continue
		}
		ok := ownerOnly(path)
		lvl := "ok"
		if !ok {
			lvl = "warn"
		}
		out = append(out, Finding{Level: lvl, Target: t, Text: fmt.Sprintf("%s: %s  perms=%s", t, path, permString(path)), Path: path, Mode: modeString(path)})
		if !ok {
			out = append(out, Finding{Level: "warn", Target: t, Text: "world/group-readable — `doctor --fix` (or chmod 600) makes it owner-only.", Path: path, Mode: modeString(path)})
			failed = true
		}
		if t == tokens.Composer {
			out = append(out, Finding{Level: "note", Target: t, Text: "a present auth.json OVERRIDES $COMPOSER_AUTH.", Path: path})
		}
	}
	// The .gitignore is a project's, so it is judged only for --project. Without
	// one the audit is about the user's own files, and the directory it happens
	// to run from is not one of them: reading its .gitignore failed the audit in
	// any repository that keeps no credentials (audit B-04).
	if project == "" {
		return out, failed
	}
	gi := filepath.Join(e.abs(project), ".gitignore")
	if b, err := os.ReadFile(gi); err == nil {
		rules := gitignoreRules(string(b))
		var missing []string
		for _, s := range []string{"auth.json", ".npmrc", ".git-credentials", ".netrc"} {
			if !gitignored(rules, s) {
				missing = append(missing, s)
			}
		}
		if len(missing) > 0 {
			out = append(out, Finding{Level: "warn", Text: fmt.Sprintf("%s is missing: %s", gi, strings.Join(missing, ", ")), Path: gi, Missing: missing})
			failed = true
		}
	}
	return out, failed
}

// gitignoreRules is a .gitignore's rules in order, blank lines and comments
// dropped.
func gitignoreRules(text string) []string {
	var rules []string
	for _, ln := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" && !strings.HasPrefix(ln, "#") {
			rules = append(rules, ln)
		}
	}
	return rules
}

// gitignored reports whether rules ignore the file name sitting next to the
// .gitignore, by git's rules for that case: the last matching rule decides,
// "!" un-ignores, a trailing "/" matches only directories, and a pattern with
// a slash elsewhere is a path from the .gitignore's directory, so only an
// anchored "/name" or a "**/" prefix reaches a file at the top. A rule that
// merely contains the name ("!.npmrc", ".npmrc.example") no longer counts
// (audit B-02).
func gitignored(rules []string, name string) bool {
	ignored := false
	for _, r := range rules {
		negate := strings.HasPrefix(r, "!")
		if negate {
			r = r[1:]
		} else if strings.HasPrefix(r, `\!`) || strings.HasPrefix(r, `\#`) {
			r = r[1:]
		}
		if gitignoreMatches(r, name) {
			ignored = !negate
		}
	}
	return ignored
}

// gitignoreMatches reports whether one pattern, its "!" removed, matches a
// file at the .gitignore's own level.
func gitignoreMatches(pattern, name string) bool {
	if pattern == "" || strings.HasSuffix(pattern, "/") {
		return false
	}
	for strings.HasPrefix(pattern, "**/") {
		pattern = pattern[len("**/"):]
	}
	pattern = strings.TrimPrefix(pattern, "/")
	if pattern == "**" {
		return true
	}
	if strings.Contains(pattern, "/") {
		return false
	}
	ok, err := path.Match(pattern, name)
	return err == nil && ok
}

// ownerOnly is "no group or other access" on POSIX; on Windows the ACL
// check stands in.
func ownerOnly(path string) bool { return ownerOnlyOn(platform.IsWindows(), path) }

// ownerOnlyOn is ownerOnly with the platform passed in, so the Windows branch
// is tested on every host (as test_windows.py did by toggling IS_WINDOWS).
func ownerOnlyOn(windows bool, path string) bool {
	if windows {
		return perms.WindowsPermsOK(path)
	}
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().Perm()&0o077 == 0
}

func permString(path string) string { return permStringOn(platform.IsWindows(), path) }

// modeString is a file's permission bits as people write them, "0600", or
// "ACL" on Windows, for a page to show.
func modeString(path string) string {
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return ""
	case platform.IsWindows():
		return "ACL"
	}
	return fmt.Sprintf("%04o", fi.Mode().Perm())
}

func permStringOn(windows bool, path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return "absent"
	}
	if windows {
		return "ACL"
	}
	return fmt.Sprintf("0o%o", fi.Mode().Perm())
}

// harmlessDocker reports a docker config others can read that holds no
// credential. Docker's own tools write it 0644 each time they save it, so
// warning about it would come back however often it is fixed.
func harmlessDocker(target, path string) bool {
	if target != tokens.Docker || ownerOnly(path) {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && !tokens.DockerHoldsSecret(string(b))
}

func dockerNote(target, path string) string {
	return fmt.Sprintf("%s: %s  perms=%s — others can read it, but it holds no credential (doctor --fix still tightens it)",
		target, path, permString(path))
}

// LooseHomeFiles are the per-user token files others can read, which doctor
// --fix makes owner-only: the docker config included, whatever it holds.
func LooseHomeFiles(e Env) []string {
	var out []string
	for _, t := range tokens.Targets() {
		if path := e.TargetPath(t, ""); exists(path) && !ownerOnly(path) && e.Guard(path) == nil {
			out = append(out, path)
		}
	}
	return out
}

// HomeFiles is the doctor's view of the token files: each per-user target
// file that exists, and whether it is owner-only. With fix, a file that is
// not is chmod'ed to SecretMode first (inside the sandbox in dev mode), and
// fixed names it. The project-scoped .gitignore check stays in Checkup: the
// doctor runs from any directory and has no project to judge.
func (e Env) HomeFiles(fix bool) (out []Finding, failed bool, fixed []string) {
	if fix {
		for _, path := range LooseHomeFiles(e) {
			if perms.SetPerms(path, SecretMode) == nil {
				fixed = append(fixed, path)
			}
		}
	}
	for _, t := range tokens.Targets() {
		path := e.TargetPath(t, "")
		if !exists(path) {
			continue
		}
		if harmlessDocker(t, path) {
			out = append(out, Finding{Level: "note", Target: t, Text: dockerNote(t, path), Path: path, Mode: modeString(path)})
			continue
		}
		if ownerOnly(path) {
			out = append(out, Finding{Level: "ok", Target: t, Text: fmt.Sprintf("%s: %s  perms=%s", t, path, permString(path)), Path: path, Mode: modeString(path)})
			continue
		}
		out = append(out, Finding{Level: "warn", Target: t, Text: fmt.Sprintf("%s: %s  perms=%s — group/world-readable (doctor --fix, or chmod 600)",
			t, path, permString(path)), Path: path, Mode: modeString(path)})
		failed = true
	}
	return out, failed, fixed
}

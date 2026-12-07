package cli

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/brand"
)

// docsRoot is the repository root, relative to this package.
const docsRoot = "../../.."

// docCommandLine matches a line in a fenced code block that runs the tool:
// "authama …" or "sshmgr …", optionally after a "$ " prompt.
var docCommandLine = regexp.MustCompile(`^\s*(?:\$\s+)?(authama|sshmgr)\s+(.*)$`)

// docExampleFiles lists every Markdown file whose code blocks are checked.
// The CHANGELOG is left out: its pre-0.1.0 history quotes commands as they
// were then.
func docExampleFiles(t *testing.T) []string {
	t.Helper()
	files := []string{"README.md", "CONTRIBUTING.md", "SECURITY.md"}
	err := filepath.WalkDir(filepath.Join(docsRoot, "docs"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			rel, _ := filepath.Rel(docsRoot, p)
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// Every command line in the docs' code blocks is one this binary accepts:
// the command exists, every flag is one it takes, and the positional
// arguments satisfy its Args rule. Nothing runs. This is the docs-side twin
// of TestEveryCommandHasExamplesThatParse; docs/reference/cli.md is skipped
// because it is generated from those examples.
func TestDocExamplesParse(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var c docCounts
	for _, rel := range docExampleFiles(t) {
		if rel == filepath.Join("docs", "reference", "cli.md") {
			continue
		}
		c.files++
		f, err := os.Open(filepath.Join(docsRoot, rel))
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		inFence, lang, n := false, "", 0
		var pending string
		for sc.Scan() {
			n++
			line := sc.Text()
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				lang = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "```"))
				continue
			}
			// Only shell blocks: text blocks show output, which may quote commands.
			if inFence && (lang != "" && lang != "sh" && lang != "bash" && lang != "shell" && lang != "console" && lang != "powershell") {
				continue
			}
			if !inFence {
				for _, span := range inlineCode.FindAllStringSubmatch(line, -1) {
					checkDocCommand(t, &c, rel, n, span[1], true)
				}
				continue
			}
			if pending != "" {
				line = pending + " " + strings.TrimSpace(line)
				pending = ""
			}
			if strings.HasSuffix(line, "\\") {
				pending = strings.TrimSuffix(line, "\\")
				continue
			}
			checkDocCommand(t, &c, rel, n, line, false)
		}
		_ = f.Close()
	}
	// A sweep that stops matching reports a clean tree, so it must also say
	// how much it read. Floors measured 2026-12-07 (81 files, 718 lines, 165 patterns): see docMin.
	if c.files < docMin.files || c.literals < docMin.literals || c.patterns < docMin.patterns {
		t.Errorf("checked %d files, %d command lines and %d usage patterns; expected at least %+v", c.files, c.literals, c.patterns, docMin)
	}
	// A line with a shell expansion is skipped unchecked, so their number
	// has a ceiling: a doc that turns its examples into $VARS cannot hide
	// them from this test.
	if c.skipped > docMaxSkipped {
		t.Errorf("skipped %d lines with a shell expansion; at most %d (measured 2026-12-07: 4)", c.skipped, docMaxSkipped)
	}
	t.Logf("checked %d files: %d command lines, %d usage patterns, %d shell expansions skipped", c.files, c.literals, c.patterns, c.skipped)
}

// docCounts is what TestDocExamplesParse inspected.
type docCounts struct{ files, literals, patterns, skipped int }

// docMin holds the floors, about 90% of what the docs held when measured.
var docMin = docCounts{files: 73, literals: 646, patterns: 148}

// docMaxSkipped is the most command lines left unchecked for a shell
// expansion; raise it only with a reason in the commit.
const docMaxSkipped = 6

// docFlag matches a flag name in a usage pattern: "-y", "--out", "[--force]",
// "--to=<dir>", or one side of "[--a|--b]".
var docFlag = regexp.MustCompile(`(?:^|[\s\[|(/])(--?[A-Za-z][\w-]*)`)

// checkDocUsage checks a usage pattern ("ssh service remove <name> [-y]"):
// the words before the first placeholder must name a command, and every flag
// the pattern shows must be one that command takes. Its placeholders are not
// checked, so this is weaker than a literal line, not skipped.
func checkDocUsage(t *testing.T, rel string, n int, line, rest string) {
	t.Helper()
	if rel == filepath.Join("docs", "migration.md") {
		return // it quotes the old verbs on purpose
	}
	where := rel + ":" + strconv.Itoa(n)
	if i := strings.Index(rest, " #"); i >= 0 {
		rest = rest[:i] // a trailing comment
	}
	rest = docQuoted.ReplaceAllString(rest, "''") // a quoted value is not a flag
	// The command words, up to the first placeholder or flag; "add|edit"
	// stands for both commands, and each must take every flag shown.
	paths := [][]string{nil}
	for _, w := range strings.Fields(rest) {
		if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "<>[]{}…=") || strings.Contains(w, "...") {
			break
		}
		var next [][]string
		for _, alt := range strings.Split(w, "|") {
			for _, p := range paths {
				next = append(next, append(append([]string(nil), p...), alt))
			}
		}
		paths = next
	}
	flags := docFlag.FindAllStringSubmatch(rest, -1)
	for _, path := range paths {
		root := newRootCmd()
		root.InitDefaultCompletionCmd()
		root.InitDefaultHelpCmd()
		cmd, extra, err := root.Find(path)
		if err != nil || (cmd == root && len(path) > 0) {
			t.Errorf("%s: %q: no such command %q", where, strings.TrimSpace(line), strings.Join(path, " "))
			continue
		}
		// cobra reports an unknown word only at the root; below it, a word
		// left over in a group is a misspelled subcommand unless the group
		// runs and its Args rule takes the word (export takes a list name).
		if len(extra) > 0 && len(cmd.Commands()) > 0 &&
			(!cmd.Runnable() || (cmd.Args != nil && cmd.Args(cmd, extra) != nil)) {
			t.Errorf("%s: %q: %s has no subcommand %q", where, strings.TrimSpace(line), cmd.CommandPath(), extra[0])
			continue
		}
		for _, m := range flags {
			name := m[1]
			var ok bool
			if long, isLong := strings.CutPrefix(name, "--"); isLong {
				ok = cmd.Flags().Lookup(long) != nil || cmd.InheritedFlags().Lookup(long) != nil
			} else {
				short := strings.TrimPrefix(name, "-")
				ok = len(short) == 1 && (cmd.Flags().ShorthandLookup(short) != nil || cmd.InheritedFlags().ShorthandLookup(short) != nil)
			}
			if !ok && name != "-h" && name != "--help" {
				t.Errorf("%s: %q: %s takes no flag %s", where, strings.TrimSpace(line), cmd.CommandPath(), name)
			}
		}
	}
}

// docQuoted matches a quoted value in a usage pattern.
var docQuoted = regexp.MustCompile(`'[^']*'|"[^"]*"`)

// inlineCode matches an inline code span that runs the tool.
var inlineCode = regexp.MustCompile("`((?:authama|sshmgr) [^`]+)`")

// An inline span often names a command in prose ("the web UI's equivalent of
// `authama ssh profile add`") rather than giving a complete command line, so
// for one of those only the command and its flag names are checked.
func checkDocCommand(t *testing.T, c *docCounts, rel string, n int, line string, inline bool) {
	t.Helper()
	m := docCommandLine.FindStringSubmatch(line)
	if m == nil {
		return
	}
	// Cut at shell plumbing: what follows is another command.
	rest := m[2]
	for _, sep := range []string{" | ", " && ", " || ", " ; ", " > ", " 2>", " >>", " < "} {
		if i := strings.Index(rest, sep); i >= 0 {
			rest = rest[:i]
		}
	}
	if strings.ContainsAny(rest, "$`") {
		c.skipped++
		return // a shell expansion: what runs depends on the shell
	}
	if strings.ContainsAny(rest, "<>[]{}|…") || strings.Contains(rest, "...") {
		c.patterns++
		checkDocUsage(t, rel, n, line, rest)
		return
	}
	c.literals++
	args := splitExample(brand.Command + " " + rest)
	root := newRootCmd()
	// cobra adds `completion` only when the root executes; add it here so the
	// docs can show it.
	root.InitDefaultCompletionCmd()
	cmd, extra, err := root.Find(args)
	where := rel + ":" + strconv.Itoa(n)
	if err != nil {
		t.Errorf("%s: %q: %v", where, strings.TrimSpace(line), err)
		return
	}
	if cmd == root && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		t.Errorf("%s: %q: no such command", where, strings.TrimSpace(line))
		return
	}
	// The docs teach the grouped form (authama ssh keygen); the bare
	// legacy verbs (sshmgr keygen) are still accepted, and only the
	// migration guide shows them.
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") && !isTopLevel(args[0]) && rel != filepath.Join("docs", "migration.md") {
		t.Errorf("%s: %q: use the grouped form, %s", where, strings.TrimSpace(line), brand.Line(strings.Join(args, " ")))
	}
	if err := cmd.ParseFlags(extra); err != nil {
		if inline && strings.Contains(err.Error(), "needs an argument") {
			return
		}
		t.Errorf("%s: %q: %v", where, strings.TrimSpace(line), err)
		return
	}
	// A group that runs on its own (export: a list's name, or a subcommand)
	// takes positional arguments; its Args rule below checks them.
	if pos := cmd.Flags().Args(); len(cmd.Commands()) > 0 && !cmd.Runnable() && len(pos) > 0 {
		t.Errorf("%s: %q: %s has no subcommand %q", where, strings.TrimSpace(line), cmd.CommandPath(), pos[0])
		return
	}
	if cmd.Args != nil && !inline {
		if err := cmd.Args(cmd, cmd.Flags().Args()); err != nil {
			t.Errorf("%s: %q: %v", where, strings.TrimSpace(line), err)
		}
	}
}

func isTopLevel(word string) bool {
	return word == "help" || word == "completion" || brand.IsTopLevel(word)
}

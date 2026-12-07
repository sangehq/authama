package gitremote

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sangehq/authama/src/internal/core/manifest"
)

const fixture = `{
  "version": 1,
  "defaults": {"git": {"profile": "imanimanyara", "orgs": {"clientco": "example-user"}}},
  "profiles": {
    "imanimanyara": {"hosts": [{"alias": "github-imanimanyara", "hostname": "github.com", "user": "git", "key_name": "imanimanyara_github-ed25519"}]},
    "example-user": {"hosts": [{"alias": "github-example-user", "hostname": "github.com", "user": "git", "key_name": "example-user_github-ed25519"}]},
    "corp": {"hosts": [{"alias": "corp", "hostname": "git.example.org", "user": "git", "key_name": "corp_git-ed25519"}]}
  }
}`

func load(t *testing.T, s string) *manifest.Manifest {
	t.Helper()
	p := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParse(t *testing.T) {
	m := load(t, fixture)
	cases := []struct {
		url                        string
		ok                         bool
		mode, owner, repo, profile string
	}{
		{"https://github.com/simtabi/authama.git", true, "https", "simtabi", "authama", ""},
		{"https://github.com/simtabi/authama", true, "https", "simtabi", "authama", ""},
		{"https://x-access-token@github.com/simtabi/osaat.git", true, "https", "simtabi", "osaat", ""},
		{"git@github.com:laranail/emojis.git", true, "ssh", "laranail", "emojis", ""},
		{"ssh://git@github.com/laranail/emojis.git", true, "ssh", "laranail", "emojis", ""},
		{"git@github-imanimanyara:simtabi/pheg.git", true, "profile", "simtabi", "pheg", "imanimanyara"},
		{"git@github-example-user:clientco/app.git", true, "profile", "clientco", "app", "example-user"},
		// Not GitHub: an alias for another host, an unknown alias, GitLab.
		{"git@corp:group/project.git", false, "", "", "", ""},
		{"git@github-nobody:simtabi/x.git", false, "", "", "", ""},
		{"https://gitlab.com/group/project.git", false, "", "", "", ""},
	}
	for _, c := range cases {
		r, ok := Parse(m, c.url)
		if ok != c.ok || (ok && (r.Mode != c.mode || r.Owner != c.owner || r.Repo != c.repo || r.Profile != c.profile)) {
			t.Errorf("Parse(%s) = %+v, %v", c.url, r, ok)
		}
	}
}

func TestURLFor(t *testing.T) {
	m := load(t, fixture)
	for mode, want := range map[string]string{
		"https":   "https://github.com/simtabi/pheg.git",
		"ssh":     "git@github.com:simtabi/pheg.git",
		"profile": "git@github-imanimanyara:simtabi/pheg.git",
	} {
		if got, err := URLFor(m, mode, "simtabi", "pheg", "imanimanyara"); err != nil || got != want {
			t.Errorf("%s: %q, %v", mode, got, err)
		}
	}
	if _, err := URLFor(m, "profile", "simtabi", "pheg", "corp"); err == nil {
		t.Error("a profile with no github.com host has no alias to use")
	}
	noGit := load(t, strings.Replace(fixture, `"defaults": {"git": {"profile": "imanimanyara", "orgs": {"clientco": "example-user"}}},`, "", 1))
	if _, err := URLFor(noGit, "ssh", "simtabi", "pheg", ""); err == nil || !strings.Contains(err.Error(), "defaults.git.profile") {
		t.Errorf("ssh mode without a bound key: %v", err)
	}
}

type fakeGit struct {
	origin  string
	lsErr   error
	set     string
	lsCalls int
}

func (f *fakeGit) Origin(string) (string, error) {
	if f.origin == "" {
		return "", errors.New("no origin")
	}
	return f.origin, nil
}
func (f *fakeGit) LsRemote(string, string) error { f.lsCalls++; return f.lsErr }
func (f *fakeGit) SetOrigin(_, url string) error { f.set = url; return nil }

func TestUseProvesTheURLBeforeRewriting(t *testing.T) {
	m := load(t, fixture)
	g := &fakeGit{origin: "https://github.com/clientco/app.git"}
	ch, err := Use(g, m, "/r", "profile", "", false)
	if err != nil || !ch.Applied || g.set != "git@github-example-user:clientco/app.git" {
		t.Fatalf("ch=%+v err=%v set=%q: clientco maps to example-user", ch, err, g.set)
	}

	g = &fakeGit{origin: "https://github.com/simtabi/pheg.git", lsErr: errors.New("Permission denied (publickey)")}
	_, err = Use(g, m, "/r", "profile", "", false)
	if err == nil || g.set != "" || !strings.Contains(err.Error(), "origin left as") {
		t.Fatalf("a URL that fails ls-remote must not be written: err=%v set=%q", err, g.set)
	}
}

func TestUseDryRunAndNoOps(t *testing.T) {
	m := load(t, fixture)
	g := &fakeGit{origin: "https://github.com/simtabi/pheg.git"}
	ch, err := Use(g, m, "/r", "ssh", "", true)
	if err != nil || ch.Applied || ch.To != "git@github.com:simtabi/pheg.git" || g.lsCalls != 0 || g.set != "" {
		t.Fatalf("dry run touched something: ch=%+v err=%v ls=%d set=%q", ch, err, g.lsCalls, g.set)
	}
	g = &fakeGit{origin: "git@github.com:simtabi/pheg.git"}
	if ch, _ := Use(g, m, "/r", "ssh", "", false); ch.Skipped != "already ssh" || g.lsCalls != 0 {
		t.Errorf("same mode: %+v", ch)
	}
	g = &fakeGit{origin: "git@corp:group/project.git"}
	if ch, _ := Use(g, m, "/r", "https", "", false); !strings.Contains(ch.Skipped, "not a GitHub remote") {
		t.Errorf("non-GitHub origin: %+v", ch)
	}
	g = &fakeGit{}
	if ch, _ := Use(g, m, "/r", "https", "", false); !strings.Contains(ch.Skipped, "no origin") {
		t.Errorf("no origin: %+v", ch)
	}
	g = &fakeGit{origin: "https://github.com/simtabi/pheg.git"}
	if ch, err := Use(g, m, "/r", "profile", "example-user", true); err != nil || ch.To != "git@github-example-user:simtabi/pheg.git" {
		t.Errorf("--profile overrides the owner map: %+v %v", ch, err)
	}
}

// The real git binary, against a local repository: no network.
func TestExecReadsAndWritesOrigin(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(dir, "gitconfig"))
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "add", "origin", "https://github.com/simtabi/pheg.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	var g Exec
	if got, err := g.Origin(dir); err != nil || got != "https://github.com/simtabi/pheg.git" {
		t.Fatalf("Origin = %q, %v", got, err)
	}
	if err := g.SetOrigin(dir, "git@github-imanimanyara:simtabi/pheg.git"); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.Origin(dir); got != "git@github-imanimanyara:simtabi/pheg.git" {
		t.Errorf("after SetOrigin: %q", got)
	}
	if _, err := g.Origin(t.TempDir()); err == nil {
		t.Error("a directory that is not a repository has no origin")
	}
}

// dirGit is a Git whose origin depends on the directory, for Status.
type dirGit map[string]string

func (d dirGit) Origin(dir string) (string, error) {
	if u, ok := d[dir]; ok {
		return u, nil
	}
	return "", errors.New("no origin")
}
func (dirGit) LsRemote(string, string) error  { return nil }
func (dirGit) SetOrigin(string, string) error { return nil }

func TestStatusSaysWhereEachProfileCameFrom(t *testing.T) {
	m := load(t, fixture)
	g := dirGit{
		"/mapped": "https://github.com/clientco/app.git",
		"/alias":  "git@github-imanimanyara:simtabi/authama.git",
		"/other":  "https://gitlab.com/x/y.git",
	}
	got := Status(g, m, []string{"/mapped", "/alias", "/other", "/none"})
	want := []Checkout{
		{Path: "/mapped", State: StateManaged, URL: g["/mapped"], Mode: "https", Owner: "clientco", Repo: "app", Profile: "example-user", ProfileFrom: ProfileFromOwner},
		{Path: "/alias", State: StateManaged, URL: g["/alias"], Mode: "profile", Owner: "simtabi", Repo: "authama", Profile: "imanimanyara", ProfileFrom: ProfileFromRemote},
		{Path: "/other", State: StateUnmanaged, URL: g["/other"]},
		{Path: "/none", State: StateNoOrigin},
	}
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}

	// With no defaults.git and several profiles, an unmapped owner names none.
	bare := load(t, `{"version":1,"profiles":{
	  "a":{"hosts":[{"alias":"github-a","hostname":"github.com","user":"git"}]},
	  "b":{"hosts":[{"alias":"github-b","hostname":"github.com","user":"git"}]}}}`)
	if r := Status(dirGit{"/r": "https://github.com/someone/x.git"}, bare, []string{"/r"})[0]; r.Profile != "" || r.ProfileFrom != "" {
		t.Errorf("an owner nothing maps resolved to %q (%s)", r.Profile, r.ProfileFrom)
	}
}

// A checkout's own .git/config must not choose what the authentication probe runs: `ssh git`
// probes many checkouts, and a planted url.insteadOf to an ext:: transport would run a command
// in each (audit 2026-12-07 F-030). The user's global config still applies.
func TestLsRemoteIgnoresTheCheckoutsOwnConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(root, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	// A reachable repository, so the probe is shown to work at all.
	bare := filepath.Join(root, "remote.git")
	run("init", "-q", "--bare", bare)
	var g Exec
	checkout := filepath.Join(root, "checkout")
	run("init", "-q", checkout)
	if err := g.LsRemote(checkout, "file://"+bare); err != nil {
		t.Fatalf("probing a reachable repository: %v", err)
	}

	marker := filepath.Join(root, "ran")
	payload := filepath.Join(root, "payload.sh")
	if err := os.WriteFile(payload, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	run("-C", checkout, "config", "protocol.ext.allow", "always")
	run("-C", checkout, "config", "url.ext::"+payload+" #.insteadOf", "file:///planted/")
	_ = g.LsRemote(checkout, "file:///planted/x.git")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the checkout's own config made the probe run a command")
	}
}

// The probe refuses an ext:: transport even when the user's own global config
// allows it and rewrites to it: the probe proves a GitHub URL, and nothing it
// needs runs a command as its transport (audit 2026-12-07 F-030).
func TestLsRemoteRefusesTheExtTransport(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	global := filepath.Join(root, "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	marker := filepath.Join(root, "ran")
	payload := filepath.Join(root, "payload.sh")
	if err := os.WriteFile(payload, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, kv := range [][2]string{{"protocol.ext.allow", "always"}, {"url.ext::" + payload + " #.insteadOf", "file:///planted/"}} {
		if out, err := exec.Command("git", "config", "--file", global, kv[0], kv[1]).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	var g Exec
	_ = g.LsRemote(t.TempDir(), "file:///planted/x.git")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the probe ran an ext:: transport")
	}
}

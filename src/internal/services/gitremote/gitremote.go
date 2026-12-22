// Package gitremote reads and switches a checkout's GitHub origin between the three transport
// modes: profile (git@github-<profile>:owner/repo.git), ssh (git@github.com:owner/repo.git) and
// https (https://github.com/owner/repo.git).
package gitremote

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/core/manifest"
)

// Git is the slice of git this package needs, so tests can stand in for the network.
type Git interface {
	Origin(dir string) (string, error)
	LsRemote(dir, url string) error
	SetOrigin(dir, url string) error
}

// Remote is a parsed GitHub origin.
type Remote struct {
	URL     string
	Mode    string // profile, ssh or https
	Owner   string
	Repo    string
	Profile string // profile mode: the profile whose alias it uses
}

var (
	httpsRe  = regexp.MustCompile(`^https?://(?:[^@/]+@)?github\.com/([^/]+)/([^/]+?)(?:\.git)?/?$`)
	sshURLRe = regexp.MustCompile(`^ssh://git@([^/:]+)(?::\d+)?/([^/]+)/([^/]+?)(?:\.git)?/?$`)
	scpRe    = regexp.MustCompile(`^git@([^:]+):([^/]+)/([^/]+?)(?:\.git)?/?$`)
)

// Parse recognises a GitHub origin. ok is false for anything else, which callers leave alone.
func Parse(m *manifest.Manifest, url string) (Remote, bool) {
	if g := httpsRe.FindStringSubmatch(url); g != nil {
		return Remote{URL: url, Mode: manifest.GitModeHTTPS, Owner: g[1], Repo: g[2]}, true
	}
	host, owner, repo := "", "", ""
	if g := sshURLRe.FindStringSubmatch(url); g != nil {
		host, owner, repo = g[1], g[2], g[3]
	} else if g := scpRe.FindStringSubmatch(url); g != nil {
		host, owner, repo = g[1], g[2], g[3]
	} else {
		return Remote{}, false
	}
	if strings.EqualFold(host, "github.com") {
		return Remote{URL: url, Mode: manifest.GitModeSSH, Owner: owner, Repo: repo}, true
	}
	for _, name := range m.ProfileNames() {
		for _, h := range m.Profiles[name].Hosts {
			if h.Alias == host && strings.EqualFold(h.Hostname, "github.com") {
				return Remote{URL: url, Mode: manifest.GitModeProfile, Owner: owner, Repo: repo, Profile: name}, true
			}
		}
	}
	return Remote{}, false
}

// URLFor builds the origin URL for owner/repo in mode. Profile mode needs a profile with a
// github.com host; ssh mode needs defaults.git.profile, whose key `Host github.com` uses.
func URLFor(m *manifest.Manifest, mode, owner, repo, profile string) (string, error) {
	switch mode {
	case manifest.GitModeHTTPS:
		return fmt.Sprintf("https://github.com/%s/%s.git", owner, repo), nil
	case manifest.GitModeSSH:
		if m.Defaults.Git == nil || m.Defaults.Git.Profile == "" {
			return "", fmt.Errorf("ssh mode needs defaults.git.profile: its key is what Host github.com uses")
		}
		return fmt.Sprintf("git@github.com:%s/%s.git", owner, repo), nil
	case manifest.GitModeProfile:
		h, ok := manifest.GitHubHostOf(m, profile)
		if !ok {
			return "", fmt.Errorf("profile %q has no github.com host to use as an alias", profile)
		}
		return fmt.Sprintf("git@%s:%s/%s.git", h.Alias, owner, repo), nil
	}
	return "", fmt.Errorf("unknown mode %q (want one of %s)", mode, strings.Join(manifest.GitModes, ", "))
}

// Change is what `use` did, or would do, to one checkout.
type Change struct {
	Dir, From, To string
	Applied       bool
	Skipped       string // why nothing changed; empty when it changed or would
	// Owner and Repo are the origin's; Profile is the one the new URL is built
	// for, and ProfileFrom says what chose it. All four are empty when the
	// checkout was skipped before its origin was parsed.
	Owner, Repo, Profile, ProfileFrom string
}

// Use points dir's origin at mode. The new URL is proven with ls-remote before origin is
// rewritten, so a checkout never ends up with a remote it cannot authenticate to.
func Use(g Git, m *manifest.Manifest, dir, mode, profile string, dryRun bool) (Change, error) {
	ch := Change{Dir: dir}
	url, err := g.Origin(dir)
	if err != nil {
		ch.Skipped = "no origin (not a git checkout, or no remote named origin)"
		return ch, nil
	}
	ch.From = url
	r, ok := Parse(m, url)
	if !ok {
		ch.Skipped = "origin is not a GitHub remote authama manages"
		return ch, nil
	}
	ch.Owner, ch.Repo = r.Owner, r.Repo
	if profile != "" {
		ch.Profile, ch.ProfileFrom = profile, ProfileFromFlag
	} else {
		if profile, err = manifest.ProfileForOwner(m, r.Owner); err != nil && mode == manifest.GitModeProfile {
			return ch, err
		}
		if profile != "" {
			ch.Profile, ch.ProfileFrom = profile, ProfileFromOwner
		}
	}
	to, err := URLFor(m, mode, r.Owner, r.Repo, profile)
	if err != nil {
		return ch, err
	}
	ch.To = to
	if to == url {
		ch.Skipped = "already " + mode
		return ch, nil
	}
	if dryRun {
		return ch, nil
	}
	if err := g.LsRemote(dir, to); err != nil {
		return ch, fmt.Errorf("%s: %s does not authenticate, origin left as %s: %v", dir, to, url, err)
	}
	if err := g.SetOrigin(dir, to); err != nil {
		return ch, err
	}
	ch.Applied = true
	return ch, nil
}

// Exec is Git through the git binary.
type Exec struct{}

func (e Exec) run(dir string, timeout time.Duration, args ...string) (string, error) {
	return e.runEnv(dir, timeout, nil, args...)
}

func (Exec) runEnv(dir string, timeout time.Duration, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// The checkout is where git runs, never an argument it could read as an
	// option.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Never stop to ask: a prompt in a batch over many checkouts would hang it. A user's own
	// GIT_SSH_COMMAND is respected.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	cmd.Env = append(cmd.Env, env...)
	// The timeout kills only git itself; a child of it can hold the output open,
	// and Wait would stay on the pipe for as long as that child lives.
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	// ErrWaitDelay: git exited 0 and only such a child was left.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("%v: %s", err, lastLine(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (e Exec) Origin(dir string) (string, error) {
	return e.run(dir, 10*time.Second, "remote", "get-url", "origin")
}

// LsRemote proves url answers. It runs outside the checkout, in an empty directory that git
// cannot climb out of, so a checkout's own config never applies: a checkout's own
// .git/config (a url.insteadOf to an ext:: transport, a credential.helper) would otherwise choose
// what runs for every checkout `ssh git` probes (audit 2026-12-07 F-030). dir names the checkout
// in errors only.
func (e Exec) LsRemote(dir, url string) error {
	empty, err := os.MkdirTemp("", "authama-ls-remote-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(empty) }()
	_, err = e.runEnv(empty, 45*time.Second, []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(empty)},
		"-c", "protocol.ext.allow=never", "ls-remote", "--heads", "--", url)
	return err
}

func (e Exec) SetOrigin(dir, url string) error {
	_, err := e.run(dir, 10*time.Second, "remote", "set-url", "origin", url)
	return err
}

// Checkout states, as `ssh git status` reports them.
const (
	StateManaged   = "managed"   // a GitHub origin authama can switch
	StateNoOrigin  = "no-origin" // not a repository, or one with no origin
	StateUnmanaged = "unmanaged" // an origin that is not a GitHub remote
)

// Profile sources: where a managed checkout's profile came from.
const (
	ProfileFromRemote = "remote" // the origin names it (profile mode)
	ProfileFromOwner  = "owner"  // defaults.git.orgs, then defaults.git.profile
	ProfileFromFlag   = "flag"   // --profile on `ssh git use`
)

// Checkout is one checkout's origin, as `ssh git status` reports it. Its JSON
// is the shape `ssh git status --json` prints, which other tools read: add
// fields, never rename or remove one, and say so in the CHANGELOG.
type Checkout struct {
	Path  string `json:"path"`
	State string `json:"state"`
	URL   string `json:"url,omitempty"`
	Mode  string `json:"mode,omitempty"`
	Owner string `json:"owner,omitempty"`
	Repo  string `json:"repo,omitempty"`
	// Profile is empty when neither the origin nor the manifest names one.
	Profile     string `json:"profile,omitempty"`
	ProfileFrom string `json:"profile_from,omitempty"`
}

// Status reads each directory's origin and says how it reaches GitHub.
func Status(g Git, m *manifest.Manifest, dirs []string) []Checkout {
	out := make([]Checkout, 0, len(dirs))
	for _, dir := range dirs {
		url, err := g.Origin(dir)
		if err != nil {
			out = append(out, Checkout{Path: dir, State: StateNoOrigin})
			continue
		}
		r, ok := Parse(m, url)
		if !ok {
			out = append(out, Checkout{Path: dir, State: StateUnmanaged, URL: url})
			continue
		}
		c := Checkout{Path: dir, State: StateManaged, URL: url, Mode: r.Mode, Owner: r.Owner, Repo: r.Repo}
		if r.Profile != "" {
			c.Profile, c.ProfileFrom = r.Profile, ProfileFromRemote
		} else if p, err := manifest.ProfileForOwner(m, r.Owner); err == nil {
			c.Profile, c.ProfileFrom = p, ProfileFromOwner
		}
		out = append(out, c)
	}
	return out
}

// Resolution is how one GitHub repository would be reached: the profile that
// owns it, the mode, the remote URL, and the SSH alias and key that URL
// authenticates with. HostAlias and Key are empty in https mode, which uses the
// git credential helper rather than a key.
type Resolution struct {
	Profile, Mode, URL, HostAlias string
	Key                           *manifest.KeyRef
}

// Resolve works out how owner/repo would be reached, touching nothing. The
// profile is the one given, else the owner's (manifest.ProfileForOwner), which
// may be empty outside profile mode when no profile is mapped. In
// profile mode the alias and key are the profile's github.com host; in ssh mode
// they are Host github.com and defaults.git.profile's key, which that host uses.
func Resolve(m *manifest.Manifest, owner, repo, mode, profile string) (Resolution, error) {
	if owner == "" || repo == "" {
		return Resolution{}, fmt.Errorf("want owner/repo")
	}
	if profile == "" {
		// As Use: only profile mode needs the owner's profile to build its URL.
		p, err := manifest.ProfileForOwner(m, owner)
		if err != nil && mode == manifest.GitModeProfile {
			return Resolution{}, err
		}
		profile = p
	} else if _, ok := m.Profiles[profile]; !ok {
		return Resolution{}, fmt.Errorf("no such profile: %q", profile)
	}
	url, err := URLFor(m, mode, owner, repo, profile)
	if err != nil {
		return Resolution{}, err
	}
	r := Resolution{Profile: profile, Mode: mode, URL: url}
	keyProfile := profile
	switch mode {
	case manifest.GitModeHTTPS:
		return r, nil
	case manifest.GitModeSSH:
		keyProfile = m.Defaults.Git.Profile
	}
	h, ok := manifest.GitHubHostOf(m, keyProfile)
	if !ok {
		return r, nil
	}
	r.HostAlias = h.Alias
	if mode == manifest.GitModeSSH {
		r.HostAlias = "github.com"
	}
	name, err := m.ResolvedKeyName(keyProfile, h)
	if err != nil {
		return Resolution{}, err
	}
	r.Key = &manifest.KeyRef{Profile: keyProfile, KeyName: name}
	return r, nil
}

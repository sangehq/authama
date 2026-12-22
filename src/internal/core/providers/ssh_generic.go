package providers

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/core/authkeys"
	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/timedcmd"
)

// removeScript is the remote read-modify-write of authorized_keys, run as one ssh
// command under flock. Exit codes: 0 removed; 2 key not present; 3 lockout guard;
// 4 lock/setup failure. {body} is a single-quote-escaped base64 body. Verbatim
// from ssh_generic._REMOVE_SCRIPT.
const removeScript = `set -eu
AK="$HOME/.ssh/authorized_keys"
mkdir -p "$HOME/.ssh"; chmod 700 "$HOME/.ssh"
[ -f "$AK" ] || : > "$AK"
exec 9>"$HOME/.ssh/.authama.lock" || exit 4
if command -v flock >/dev/null 2>&1; then flock 9 || exit 4; fi
BODY='{body}'
grep -qF -- "$BODY" "$AK" || exit 2
TMP="$(mktemp "$AK.authama.XXXXXX")" || exit 4
grep -vF -- "$BODY" "$AK" > "$TMP" || true
if ! grep -Eq '^[[:space:]]*[^[:space:]#]' "$TMP"; then rm -f "$TMP"; exit 3; fi
cp -p "$AK" "$AK.authama.bak.$(date +%Y%m%d-%H%M%S)" 2>/dev/null || true
chmod 600 "$TMP"
mv "$TMP" "$AK"
`

// GenericSSH is the universal fallback: ssh-copy-id / authorized_keys on any
// reachable server. Ports providers.ssh_generic.GenericSSH.
type GenericSSH struct{ spec Spec }

func (g GenericSSH) Name() string {
	if g.spec.Name != "" {
		return g.spec.Name
	}
	return "generic-ssh"
}

func (g GenericSSH) Category() string {
	if g.spec.Category != "" {
		return g.spec.Category
	}
	return "server"
}

func (g GenericSSH) ManageURL(Target) string  { return g.spec.ResolvedKeysURL() }
func (GenericSSH) Rename(Target, string) bool { return false }

func (g GenericSSH) knownHostsOpts(t Target) []string {
	if t.KnownHosts != "" {
		return []string{"-o", "UserKnownHostsFile=" + t.KnownHosts}
	}
	return nil
}

// hostKeyOpts is what authama says about an unknown host key: trust on first
// use while auto-pin is on (the default), and nothing when AUTHAMA_AUTO_PIN
// (ssh.auto_pin) is off. A -o given here wins over ~/.ssh/config, so passing
// accept-new regardless overrode a user's own `StrictHostKeyChecking yes` and
// wrote whatever key the network offered into the real known_hosts (audit
// S-03; R-SEC-16 is the same rule for the reachability probe). With nothing
// passed, ssh's own default ("ask") applies, which BatchMode turns into a
// refusal; pin the host first with `authama ssh knownhosts`.
func hostKeyOpts() []string {
	if autoPinOff() {
		return nil
	}
	return []string{"-o", "StrictHostKeyChecking=accept-new"}
}

// autoPinOff is true when AUTHAMA_AUTO_PIN is a falsy string, the same test
// knownhosts.autoPinDisabled makes. The ssh.auto_pin setting reaches here
// through the same variable, which the settings file exports at start.
func autoPinOff() bool {
	switch strings.ToLower(strings.TrimSpace(envnames.Get(os.Getenv, envnames.AutoPin))) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

func (g GenericSSH) sshBase(t Target) []string {
	base := append([]string{"ssh"}, t.routeOpts()...)
	base = append(base, hostKeyOpts()...)
	base = append(base, "-o", "ConnectTimeout=10")
	base = append(base, g.knownHostsOpts(t)...)
	return append(base, t.portOpts()...)
}

func (g GenericSSH) Deploy(t Target) DeployOutcome {
	// A routed target goes through plain ssh -F: ssh-copy-id before OpenSSH
	// 9.x has no -F, and the ssh path does what it does.
	if _, err := exec.LookPath("ssh-copy-id"); err != nil || t.routed() {
		return g.deployOverSSH(t)
	}
	args := append([]string{"-o", "ConnectTimeout=10"}, g.knownHostsOpts(t)...)
	if t.Unattended != nil {
		args = append(args, "-o", "BatchMode=yes")
	}
	args = append(args, "-i", t.PubkeyPath)
	args = append(args, t.portOpts()...)
	dest, err := destArgs(t.SSHDest())
	if err != nil {
		return DeployOutcome{Method: "ssh-copy-id", Detail: err.Error(), Error: true}
	}
	args = append(args, dest...)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := timedcmd.Command(ctx, "ssh-copy-id", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if t.Unattended != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, t.Unattended, t.Unattended
	}
	if err := cmd.Run(); err != nil {
		return DeployOutcome{Method: "ssh-copy-id", Detail: "ssh-copy-id failed: " + err.Error() + unattendedHint(t), Error: true}
	}
	return DeployOutcome{Method: "ssh-copy-id", Verified: true, Detail: "authorized_keys updated"}
}

// appendKeyScript is what ssh-copy-id does, as one POSIX sh command: create
// ~/.ssh restrictively, append the key unless it is already there, and leave
// authorized_keys owner-only. The key arrives on stdin rather than in the
// command line, so it stays out of the remote process list.
const appendKeyScript = `umask 077; mkdir -p ~/.ssh || exit 1; ` +
	`touch ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys || exit 1; ` +
	`k=$(cat); [ -n "$k" ] || exit 1; ` +
	`grep -qxF "$k" ~/.ssh/authorized_keys || printf '%s\n' "$k" >> ~/.ssh/authorized_keys`

// deployOverSSH installs the key with plain ssh, for hosts where ssh-copy-id is
// not available.
//
// Microsoft's OpenSSH port does not ship ssh-copy-id, so on Windows this is the
// normal path rather than a fallback - and refusing to deploy there was the
// reason ssh-copy-id had to be a hard dependency in the first place. ssh-copy-id
// is a shell script around exactly this command, so nothing is given up: same
// modes, same dedupe, same result.
func (g GenericSSH) deployOverSSH(t Target) DeployOutcome {
	if t.PubkeyText == "" {
		return DeployOutcome{Method: "ssh", Detail: "no public key text to install", Error: true}
	}
	args := g.sshBase(t)
	if t.Unattended != nil {
		args = append(args, "-o", "BatchMode=yes")
	}
	dest, err := destArgs(t.dest())
	if err != nil {
		return DeployOutcome{Method: "ssh", Detail: err.Error(), Error: true}
	}
	args = append(append(args, dest...), appendKeyScript)
	prog, err := program(args[0])
	if err != nil {
		return DeployOutcome{Method: "ssh", Detail: err.Error(), Error: true}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := timedcmd.Command(ctx, prog, args[1:]...)
	cmd.Stdin = strings.NewReader(strings.TrimSpace(t.PubkeyText) + "\n")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if t.Unattended != nil {
		cmd.Stdout, cmd.Stderr = t.Unattended, t.Unattended
	}
	if err := cmd.Run(); err != nil {
		return DeployOutcome{Method: "ssh", Error: true,
			Detail: "ssh-copy-id is not installed and the ssh fallback failed: " + err.Error() + unattendedHint(t)}
	}
	return DeployOutcome{Method: "ssh", Verified: true, Detail: "authorized_keys updated (via ssh)"}
}

// unattendedHint is what an unattended deploy adds to its failure: the likely
// reason, and where it can be done instead.
func unattendedHint(t Target) string {
	if t.Unattended == nil {
		return ""
	}
	return " (nothing can answer a password prompt here; if " + t.Alias +
		" needs a password, run `authama ssh deploy` in a terminal)"
}

func (g GenericSSH) Verify(t Target) bool {
	if t.IdentityPath == "" {
		return false
	}
	args := append([]string{"ssh"}, t.routeOpts()...)
	args = append(args, t.identityOpts()...)
	args = append(args, "-o", "BatchMode=yes")
	args = append(args, hostKeyOpts()...)
	args = append(args, g.knownHostsOpts(t)...)
	args = append(args, t.portOpts()...)
	dest, err := destArgs(t.dest())
	if err != nil {
		return false
	}
	args = append(append(args, dest...), "true")
	return runOK(20*time.Second, args...)
}

func (g GenericSSH) ListDeployed(t Target) []string {
	out := g.readAuthorizedKeys(t)
	return authkeys.KeyLines(out)
}

func (g GenericSSH) Remove(t Target) bool {
	body := authkeys.KeyBody(t.PubkeyText)
	if body == "" {
		return false
	}
	script := strings.ReplaceAll(removeScript, "{body}", strings.ReplaceAll(body, "'", "'\\''"))
	dest, err := destArgs(t.dest())
	if err != nil {
		return false
	}
	args := append(append(g.sshBase(t), dest...), script)
	return runOK(30*time.Second, args...)
}

func (g GenericSSH) readAuthorizedKeys(t Target) string {
	dest, err := destArgs(t.dest())
	if err != nil {
		return ""
	}
	args := append(append(g.sshBase(t), dest...), "cat ~/.ssh/authorized_keys 2>/dev/null || true")
	out, err := runOutput(20*time.Second, args...)
	if err != nil {
		return ""
	}
	return out
}

func runOK(timeout time.Duration, argv ...string) bool {
	prog, err := program(argv[0])
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return timedcmd.Command(ctx, prog, argv[1:]...).Run() == nil
}

func runOutput(timeout time.Duration, argv ...string) (string, error) {
	prog, err := program(argv[0])
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := timedcmd.Command(ctx, prog, argv[1:]...).Output()
	return string(out), err
}

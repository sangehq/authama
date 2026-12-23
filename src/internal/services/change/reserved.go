package change

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/editor"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/keyaudit"
	"github.com/sangehq/authama/src/internal/util/paths"
)

// ReserveTarget is the key `key reserve` was asked to keep: a loose file
// directly in ~/.ssh, or (Managed) a key a profile declares.
type ReserveTarget struct {
	Name        string // the file's name, or "profile/key"
	Fingerprint string // of a loose key's .pub; the inventory has a managed key's
	Managed     bool
	ref         manifest.KeyRef
}

// String names the key as Reserved.Place does.
func (t ReserveTarget) String() string {
	return keyaudit.Reserved{Name: t.Name, Managed: t.Managed}.Place()
}

// ResolveReserveTarget works out which key arg names and checks it can be
// reserved. "<profile>/<key>" is a key of that profile, when the manifest has
// the profile; anything else is ResolveReserve's.
func ResolveReserveTarget(p paths.Paths, m *manifest.Manifest, arg string) (ReserveTarget, error) {
	arg = strings.TrimSpace(arg)
	profile, _, slash := strings.Cut(arg, "/")
	if _, known := m.Profiles[profile]; !slash || !known {
		name, fp, err := ResolveReserve(p, arg)
		return ReserveTarget{Name: name, Fingerprint: fp}, err
	}
	ref, err := m.ResolveKeySelector(arg)
	if err != nil {
		return ReserveTarget{}, err
	}
	hosts, err := m.HostsForKey(ref)
	if err != nil {
		return ReserveTarget{}, err
	}
	if len(hosts) > 0 {
		return ReserveTarget{}, fmt.Errorf("host %s uses %s; only a key no host uses can be reserved", hosts[0].Alias, ref)
	}
	if spec, _ := m.KeySpecFor(ref); spec.EffectiveRole() == manifest.RoleTool {
		return ReserveTarget{}, fmt.Errorf("%s is a tool key, which needs no host; there is nothing to reserve", ref)
	}
	return ReserveTarget{Name: ref.String(), Managed: true, ref: ref}, nil
}

// Reserve records the reservation of t in the manifest. The key's files are
// never touched.
func Reserve(p paths.Paths, t ReserveTarget, forWhat, note string, now time.Time) error {
	r := ReservationFor(forWhat, note, t.Fingerprint, now)
	if t.Managed {
		return editor.New(p).ReserveManagedKey(t.ref, manifest.KeyReservation{For: r.For, Note: r.Note, Since: r.Since})
	}
	return editor.New(p).ReserveKey(t.Name, r)
}

// ResolveReserve turns `key reserve`'s argument - a bare name, ~/.ssh/<name>,
// an absolute path, or any of them with .pub - into the file name directly in
// ~/.ssh, and checks it is a loose keypair authama does not manage. It reads
// only the public half (for the fingerprint).
func ResolveReserve(p paths.Paths, arg string) (name, fingerprint string, err error) {
	arg = strings.TrimSpace(arg)
	// ~/.ssh/ is the ssh directory this run uses, which --dev-root moves;
	// any other ~/ path is the real home's.
	if rest, ok := strings.CutPrefix(arg, "~/.ssh/"); ok {
		arg = filepath.Join(p.SSHDir, rest)
	} else if home, herr := os.UserHomeDir(); herr == nil && strings.HasPrefix(arg, "~/") {
		arg = filepath.Join(home, arg[2:])
	}
	arg = strings.TrimSuffix(arg, ".pub")
	name = arg
	if strings.ContainsAny(arg, `/\`) {
		dir, derr := filepath.Abs(filepath.Dir(arg))
		if derr != nil || !sameDir(dir, p.SSHDir) {
			return "", "", fmt.Errorf("%q is not directly in %s: only a key file there can be reserved", arg, p.SSHDir)
		}
		name = filepath.Base(arg)
	}
	if err := manifest.ValidReservedKeyName(name); err != nil {
		return "", "", err
	}
	priv := filepath.Join(p.SSHDir, name)
	if fi, serr := os.Lstat(priv); errors.Is(serr, fs.ErrNotExist) {
		return "", "", fmt.Errorf("no key file ~/.ssh/%s to reserve (name a key authama manages as <profile>/<key>)", name)
	} else if serr != nil {
		return "", "", fmt.Errorf("~/.ssh/%s: %w", name, serr)
	} else if !fi.Mode().IsRegular() {
		return "", "", fmt.Errorf("~/.ssh/%s is not a regular file", name)
	}
	fingerprint, ferr := keyaudit.PublicFingerprint(p.SSHDir, name)
	if ferr != nil {
		return "", "", fmt.Errorf("~/.ssh/%s.pub is missing or not a public key; recreate it with: ssh-keygen -y -f ~/.ssh/%s > ~/.ssh/%s.pub", name, name, name)
	}
	for _, k := range keyaudit.LooseKeysIn(p.SSHDir, manifest.KeyRootAt(p.Manifest())) {
		if k.Name == name && k.CopyOf != "" {
			return "", "", fmt.Errorf("~/.ssh/%s is a copy of ~/.ssh/%s, which authama already manages; nothing to reserve", name, k.CopyOf)
		}
	}
	return name, fingerprint, nil
}

func sameDir(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

// ReservationFor builds the reservation `key reserve` records.
func ReservationFor(forWhat, note, fingerprint string, now time.Time) manifest.ReservedKey {
	return manifest.ReservedKey{For: strings.TrimSpace(forWhat), Note: strings.TrimSpace(note),
		Fingerprint: fingerprint, Since: now.Format("2006-01-02")}
}

// reservedSubjects splits a managed key's "profile/key" as the CLI's history does.
func reservedSubjects(name string) []history.Subject {
	if profile, key, ok := strings.Cut(name, "/"); ok {
		return []history.Subject{{Kind: history.KindProfile, Name: profile}, {Kind: history.KindKey, Name: key}}
	}
	return []history.Subject{{Kind: history.KindKey, Name: name}}
}

// KeyReserve is `authama ssh key reserve <name> [--for X] [--note Y] --yes`:
// keep a loose ~/.ssh key, or a managed key no host uses (<profile>/<key>), on
// purpose. Only the manifest changes.
func KeyReserve(name, forWhat, note string) Change {
	args := []string{name}
	if forWhat != "" {
		args = append(args, "--for="+forWhat)
	}
	if note != "" {
		args = append(args, "--note="+note)
	}
	return Change{
		Command: "key reserve", Args: append(args, "--yes"),
		Subjects: reservedSubjects(name),
		Effects: func(p paths.Paths) ([]string, error) {
			m, err := manifest.Load(p.Manifest())
			if err != nil {
				return nil, err
			}
			t, err := ResolveReserveTarget(p, m, name)
			if err != nil {
				return nil, err
			}
			return []string{"records " + t.String() + " as reserved in manifest.json; the key file is not touched"}, nil
		},
		Run: func(p paths.Paths, out io.Writer) error {
			m, err := manifest.Load(p.Manifest())
			if err != nil {
				return err
			}
			t, err := ResolveReserveTarget(p, m, name)
			if err != nil {
				return err
			}
			if err := Reserve(p, t, forWhat, note, time.Now()); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "reserved %s; doctor reports it as kept on purpose\n", t)
			return nil
		},
	}
}

// KeyUnreserve is `authama ssh key unreserve <name> --yes`: doctor lists the
// key again, as loose or unwired; the file is not touched.
func KeyUnreserve(name string) Change {
	return Change{
		Command: "key unreserve", Args: []string{name, "--yes"},
		Subjects: reservedSubjects(name),
		Run: func(p paths.Paths, out io.Writer) error {
			if _, err := editor.New(p).UnreserveKey(name, false); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "unreserved %s; the key file is untouched\n", name)
			return nil
		},
	}
}

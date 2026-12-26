// Package keyaudit is the one definition of what "dangling" means for a key.
//
// A key can go wrong in eight ways, and each one used to be either undetected or
// detected differently by whoever happened to look. doctor called a tree clean
// while listing orphans; a key file with no .pub - the most dangling artifact
// possible - was skipped by the orphan check precisely because it had no .pub;
// nothing at all noticed a key the manifest declared but no host used, or an
// inventory record pointing at a profile that had been deleted. So doctor, `key
// list`, `show`, `clean` and the notifier all read their answer from here.
//
// Everything is decided from the manifest, the inventory and os.Lstat. Private
// key material is never read - only public halves, and only to confirm they are
// public keys.
package keyaudit

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/sangehq/authama/src/internal/core/authkeys"
	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/importer"
	"github.com/sangehq/authama/src/internal/services/keysvc"
)

// The eight states a key can dangle in.
const (
	// Untracked: a key file under profiles/ that no manifest profile owns. The
	// tool made it and then lost track of it, or someone put it there.
	Untracked = "untracked"
	// Unwired: owned by a profile, referenced by no host, so it is never
	// rendered as an IdentityFile and never actually used by ssh.
	Unwired = "unwired"
	// Unreadable: the manifest references it and the filesystem would not say
	// whether it is there (no permission, a sandbox). It is never called
	// missing, because the fix for a missing key mints a replacement.
	Unreadable = "unreadable"
	// Missing: the manifest references it, the filesystem does not have it.
	Missing = "missing"
	// HalfPair: a private key with no .pub, or a .pub with no private key.
	HalfPair = "half-pair"
	// Unrecorded: file and manifest agree, but no inventory record covers it, so
	// expiry and rotation are blind to it.
	Unrecorded = "unrecorded"
	// StaleInventory: a record whose path no manifest key owns any more - it
	// tracks the expiry of something that is gone.
	StaleInventory = "stale-inventory"
	// Loose: a key-shaped file directly under ~/.ssh that no Host block uses.
	// Reported and offered to `import`, never touched: the tool did not create
	// it, which is exactly why it is worth mentioning.
	Loose = "loose"
)

// NoteReserved marks a key no host uses that is kept on purpose. Notes returns
// it where Unwired would be; it is information, never a finding.
const NoteReserved = "reserved"

// states in report order: the ones that break something first.
var order = []string{Unreadable, Untracked, Unwired, HalfPair, Missing, Unrecorded, StaleInventory, Loose}

// blocking states make a tree not-OK rather than merely worth mentioning.
//
// Missing is deliberately not one of them: it is the normal state of a key
// between `host add` and the reconcile that mints it, so failing on it would
// make doctor red during ordinary work. Three that do block are states
// where a key exists but nothing will ever use it, or exists only halfway; the
// fourth, Unreadable, is a check that could not be made. None of them resolves by
// carrying on.
var blocking = map[string]bool{Unreadable: true, Untracked: true, Unwired: true, HalfPair: true}

// Blocking reports whether a state makes the audit fail rather than warn.
func Blocking(state string) bool { return blocking[state] }

// Finding is one dangling artifact.
type Finding struct {
	State   string
	Subject string // "profile/key", a path relative to ~/.ssh, or a fingerprint
	Detail  string // what is actually wrong, in one clause
	Fix     string // the command that resolves it, if there is one
}

// Report is everything the audit found.
type Report struct {
	Findings []Finding
	// Reserved are the keys kept on purpose (0.1.4). They are information, not
	// findings: none of them makes the report fail, even under Strict.
	Reserved []Reserved
	// Strict escalates every state to blocking, for CI - where a warning nobody
	// reads is the same as no check at all.
	Strict bool
}

// OK is the verdict: no blocking findings, or under Strict, no findings at all.
func (r Report) OK() bool {
	for _, f := range r.Findings {
		if r.Strict || Blocking(f.State) {
			return false
		}
	}
	return true
}

// Counts is findings per state, for a one-line summary.
func (r Report) Counts() map[string]int {
	out := map[string]int{}
	for _, f := range r.Findings {
		out[f.State]++
	}
	return out
}

// ByState returns the findings in one state.
func (r Report) ByState(state string) []Finding {
	var out []Finding
	for _, f := range r.Findings {
		if f.State == state {
			out = append(out, f)
		}
	}
	return out
}

// Summary is the counts as one line, worst state first ("" when nothing dangles).
func (r Report) Summary() string {
	counts := r.Counts()
	var parts []string
	for _, state := range order {
		if n := counts[state]; n > 0 {
			parts = append(parts, state+"="+strconv.Itoa(n))
		}
	}
	return strings.Join(parts, " ")
}

// Lines renders the report as a grouped block, each finding carrying its fix.
func (r Report) Lines() []string {
	if len(r.Findings) == 0 {
		return nil
	}
	lines := []string{"dangling keys:"}
	for _, state := range order {
		found := r.ByState(state)
		if len(found) == 0 {
			continue
		}
		marker := ""
		if r.Strict || Blocking(state) {
			marker = "  (fails doctor)"
		}
		lines = append(lines, "  "+state+marker+":")
		for _, f := range found {
			line := "    " + f.Subject
			if f.Detail != "" {
				line += " - " + f.Detail
			}
			lines = append(lines, line)
			if f.Fix != "" {
				lines = append(lines, "      -> "+f.Fix)
			}
		}
	}
	return lines
}

// Notes lists the states one manifest key is in, worst first. This is the
// per-key view `key list` and `show` mark each row with; the states are the same
// ones the audit reports, so a key never reads as fine in one command and
// dangling in another.
func Notes(row keysvc.Row) []string {
	var out []string
	switch {
	case row.Unreadable != "":
		out = append(out, Unreadable)
	case row.InOnePassword():
		// Only the public half lives on disk; the private one is in 1Password,
		// so its absence is the expected state, not half a pair.
		if !row.PublicOnDisk {
			out = append(out, Missing)
		}
	case !row.PrivateOnDisk && !row.PublicOnDisk:
		out = append(out, Missing)
	case !row.PrivateOnDisk || !row.PublicOnDisk:
		out = append(out, HalfPair)
	}
	if row.Unreadable == "" && (row.PrivateOnDisk || (row.InOnePassword() && row.PublicOnDisk)) && !row.Recorded {
		out = append(out, Unrecorded)
	}
	// A tool key (git signing, a docker tunnel) is read by its tool, never
	// named by a host's IdentityFile, so no host is not a fault.
	if !row.Wired() && row.Tool == "" {
		if row.Reserved != nil {
			out = append(out, NoteReserved)
		} else {
			out = append(out, Unwired)
		}
	}
	return out
}

// Service audits one ~/.ssh tree against its manifest and inventory.
type Service struct {
	m      *manifest.Manifest
	inv    *inventory.Inventory
	sshDir string
	keys   *keysvc.Service
	// planned are reservations from authama.json devboxes with no VM yet.
	planned map[string]manifest.ReservedKey
}

// New builds an audit service.
func New(m *manifest.Manifest, inv *inventory.Inventory, sshDir string) *Service {
	return &Service{m: m, inv: inv, sshDir: sshDir, keys: keysvc.New(m, inv, sshDir)}
}

// Audit walks the manifest, the inventory and the tree, and returns every
// dangling artifact found. Findings are grouped by state in severity order and
// sorted within a state, so two runs over the same tree report identically.
func (s *Service) Audit(strict bool) (Report, error) {
	rep := Report{Strict: strict}
	rows, err := s.keys.Rows("")
	if err != nil {
		return rep, err
	}
	owned := map[manifest.KeyRef]bool{}
	for _, row := range rows {
		owned[row.Ref] = true
	}
	stray, misplaced := s.untracked(owned)
	for _, row := range rows {
		for _, state := range Notes(row) {
			if state == NoteReserved {
				continue // listed under rep.Reserved
			}
			f := s.manifestKeyFinding(row, state)
			// A key that is only in the wrong directory is not missing, and the
			// usual fix would mint a replacement for a key that still works.
			if at, ok := misplaced[row.Ref]; ok && state == Missing {
				f.Detail = "not where the manifest puts it - it is at " + at
				f.Fix = "do not reconcile (it would mint a replacement): move the key back, " +
					"or set profile " + row.Ref.Profile + "'s category"
			}
			rep.Findings = append(rep.Findings, f)
		}
	}
	rep.Findings = append(rep.Findings, stray...)
	rep.Findings = append(rep.Findings, s.staleInventory()...)
	rep.Findings = append(rep.Findings, s.loose()...)
	rep.Reserved = s.reserved(rows)

	rank := map[string]int{}
	for i, state := range order {
		rank[state] = i
	}
	sort.SliceStable(rep.Findings, func(i, j int) bool {
		a, b := rep.Findings[i], rep.Findings[j]
		if rank[a.State] != rank[b.State] {
			return rank[a.State] < rank[b.State]
		}
		return a.Subject < b.Subject
	})
	return rep, nil
}

func (s *Service) manifestKeyFinding(row keysvc.Row, state string) Finding {
	f := Finding{State: state, Subject: row.Ref.String()}
	switch state {
	case Unreadable:
		f.Detail = "cannot tell whether it is on disk: " + row.Unreadable
		f.Fix = "let authama read ~/.ssh (check its owner and mode, or run it outside the sandbox), then run doctor again"
	case Missing:
		f.Detail = "the manifest references it; neither half is on disk"
		if row.InOnePassword() {
			f.Detail = "the manifest references it; its public key is not on disk " +
				"(the private key lives in 1Password vault " + row.Vault + ")"
		}
		f.Fix = "authama ssh reconcile"
	case HalfPair:
		half := "the private key is missing"
		if row.PrivateOnDisk {
			half = "the .pub is missing"
		}
		f.Detail = half
		f.Fix = "authama ssh validate " + row.Ref.String() + "   (then reconcile, or key delete --purge)"
	case Unrecorded:
		f.Detail = "on disk but in no inventory record, so expiry and rotation ignore it"
		f.Fix = "authama ssh reconcile"
	case Unwired:
		f.Detail = "no host uses it, so it is never an IdentityFile"
		f.Fix = "authama ssh host edit <profile> <alias> --key-name " + row.Ref.KeyName +
			"   (or keep it for later: authama ssh key reserve " + row.Ref.String() + " --for <what>" +
			"; or: authama ssh key delete " + row.Ref.String() + " --purge)"
	}
	return f
}

// untracked finds key files under profiles/ that no manifest key owns. Unlike
// the orphan check it replaces, it does not require a .pub sibling: a private
// key with no public half is the most dangling thing in the tree, and requiring
// the .pub made exactly that case invisible.
//
// It also returns the declared keys it found in another directory than the
// manifest resolves, keyed by ref, with the path they were found at.
func (s *Service) untracked(owned map[manifest.KeyRef]bool) ([]Finding, map[manifest.KeyRef]string) {
	// Both layouts: <root>/<profile>/* and <root>/<category>/<profile>/*.
	entries := manifest.GlobKeyTree(s.sshDir, manifest.KeyRoot(s.m), "*")
	seen := map[string]bool{}
	misplacedAt := map[manifest.KeyRef]string{}
	var out []Finding
	for _, path := range entries {
		base := filepath.Base(path)
		fi, err := os.Lstat(path)
		// Directories are old/, .staging and .mint-* - archives and residue, both
		// somebody else's business - or, in a category, the profiles themselves.
		if err != nil || fi.IsDir() || skipName(base) {
			continue
		}
		// The owner is the profile that declares the key where it sits (a tool
		// key in the shared tools/<tool>/ folder included); a file no profile
		// declares is guessed to belong to the folder it is in.
		ref := manifest.KeyRef{
			Profile: filepath.Base(filepath.Dir(path)),
			KeyName: strings.TrimSuffix(base, ".pub"),
		}
		if loc, ok := manifest.LocateKeyPath(s.m, s.sshDir, filepath.Join(filepath.Dir(path), ref.KeyName)); ok {
			ref.Profile = loc.Profile
		}
		// Ownership is by location, not by name alone: a declared key sitting in
		// another directory than the manifest resolves is one authama cannot find,
		// which is what happens when profiles are moved into a category by hand.
		expected := s.m.KeyPath(s.sshDir, ref)
		misplaced := filepath.Dir(path) != filepath.Dir(expected)
		if owned[ref] && !misplaced {
			continue
		}
		rel, _ := filepath.Rel(s.sshDir, filepath.Join(filepath.Dir(path), ref.KeyName))
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if owned[ref] {
			misplacedAt[ref] = rel
			want, _ := filepath.Rel(s.sshDir, expected)
			out = append(out, Finding{
				State: Untracked, Subject: rel,
				Detail: "the manifest places this key at " + filepath.ToSlash(want),
				Fix: "move it there, or set profile " + ref.Profile +
					"'s category to match where it is",
			})
			continue
		}
		detail := "no profile declares it"
		if _, ok := s.m.Profiles[ref.Profile]; !ok {
			detail = "profile " + ref.Profile + " is not in the manifest"
		}
		out = append(out, Finding{
			State: Untracked, Subject: rel, Detail: detail,
			Fix: "authama ssh key add " + ref.Profile + " " + ref.KeyName + "   (adopt it), or delete the files",
		})
	}
	return out, misplacedAt
}

// staleInventory finds records for paths no manifest key owns. A record for a
// key the manifest owns but disk does not is Missing, not this - reporting it
// under both would double-count the same key.
func (s *Service) staleInventory() []Finding {
	live := map[string]bool{}
	if refs, err := s.m.KeyRefs(); err == nil {
		for _, ref := range refs {
			live[s.m.IdentityFile(ref.Profile, ref.KeyName)] = true
		}
	}
	var out []Finding
	for fp, rec := range s.inv.Keys {
		// Rotation predecessors are archived on purpose, not stale.
		if live[rec.Path] || inventory.IsArchivedPathIn(rec.Path, manifest.KeyRoot(s.m)) {
			continue
		}
		out = append(out, Finding{
			State: StaleInventory, Subject: fp,
			Detail: "tracks " + rec.Path + ", which no manifest key owns",
			Fix:    "authama ssh clean   (removes the record; no key material is touched)",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Subject < out[j].Subject })
	return out
}

// managedInSSHDir are the files that belong directly in ~/.ssh and are not keys.
var managedInSSHDir = map[string]bool{
	"config": true, "known_hosts": true, "known_hosts.old": true,
	"authorized_keys": true, "environment": true, "rc": true, manifest.DefaultKeyRoot: true,
}

// loose reports the key-shaped files sitting directly in ~/.ssh (LooseKeys),
// with the fix that suits each: a leftover copy of a key authama manages, a
// key that looks like a devbox's, or any other.
func (s *Service) loose() []Finding {
	keys := LooseKeysIn(s.sshDir, manifest.KeyRoot(s.m))
	res, _ := Reservations(s.m, s.planned)
	adopted := map[string]bool{}
	if s.m != nil {
		for _, pname := range s.m.ProfileNames() {
			for _, k := range s.m.Profiles[pname].Keys {
				if k.Path != "" {
					adopted[k.Path] = true
				}
			}
		}
	}
	// Keys a hand-written block in ~/.ssh/config (or a file it Includes)
	// offers as an IdentityFile are in use, by the user's own config.
	foreign := map[string]bool{}
	for _, id := range importer.IdentityFiles(filepath.Join(s.sshDir, "config")) {
		if dir := filepath.Dir(id); dir == filepath.Clean(s.sshDir) || filepath.Base(dir) == ".ssh" {
			foreign[filepath.Base(id)] = true
		}
	}
	out := make([]Finding, 0, len(keys))
	for _, k := range keys {
		if _, kept := res[k.Name]; kept {
			continue // reported as a reservation instead
		}
		if adopted[k.Name] {
			continue // a declared key adopted where it is: tracked, not loose
		}
		if foreign[k.Name] {
			continue // the user's own Host block uses it
		}
		f := Finding{State: Loose, Subject: k.Name,
			Detail: "a key in ~/.ssh that no Host block uses",
			Fix:    "authama ssh import   (bring it under management), or leave it alone",
		}
		switch {
		case k.CopyOf != "":
			f.Detail = "a leftover copy of ~/.ssh/" + k.CopyOf + ", which authama manages (adopted)"
			f.Fix = "once ssh through the managed copy works, remove ~/.ssh/" + k.Name + " and " + k.Name +
				".pub yourself (authama never deletes a key it did not make)"
		case k.Devbox:
			f.Detail = "a key in ~/.ssh that no Host block uses; its " + k.Hint + " suggests a devbox VM"
			f.Fix = "adopt it onto its VM: authama ssh vm adopt-key " + k.Name +
				" <profile> <alias> --hypervisor <hypervisor> --vm <vm name> --user <guest user>   " +
				"(pick the VM from `authama ssh vm list`; or declare it under devboxes in authama.json and run `authama ssh vm sync`; " +
				"or keep it for later: authama ssh key reserve " + k.Name + " --for devbox)"
		}
		out = append(out, f)
	}
	return out
}

// LooseKey is a key-shaped file directly in ~/.ssh.
type LooseKey struct {
	Name    string `json:"name"`
	Comment string `json:"comment,omitempty"`
	Type    string `json:"type,omitempty"`
	// Devbox is set when the name or comment suggests a VM's key (devbox,
	// docker, tunnel, vm, or a hypervisor's name); Hint says which.
	Devbox bool   `json:"devbox,omitempty"`
	Hint   string `json:"hint,omitempty"`
	// CopyOf is the managed key (relative to ~/.ssh) whose public key this
	// one's is - the original left behind by `vm adopt-key` without --move.
	CopyOf string `json:"copy_of,omitempty"`
	// Reserved is set (by MarkReserved) when the key is kept on purpose.
	Reserved     bool   `json:"reserved,omitempty"`
	ReservedFor  string `json:"reserved_for,omitempty"`
	ReservedNote string `json:"reserved_note,omitempty"`
}

var devboxWords = []string{"devbox", "docker", "tunnel", "vm", "lima", "orb", "parallels", "vmpal", "utm",
	"podman", "multipass", "vagrant", "colima", "wsl"}

// LooksLikeDevbox reports which word in a key's name or comment suggests a VM
// ("" when none does). Words are matched whole, on '-', '_', '.', '@' and
// space boundaries, so "vm" matches "docker-vm" but not "vmail".
func LooksLikeDevbox(name, comment string) string {
	check := func(label, s string) string {
		for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return r == '-' || r == '_' || r == '.' || r == '@' || r == ' ' || r == '/'
		}) {
			for _, d := range devboxWords {
				if w == d {
					return label + " (\"" + d + "\")"
				}
			}
		}
		return ""
	}
	if h := check("name", name); h != "" {
		return h
	}
	return check("comment", comment)
}

// LooseKeysIn finds key-shaped files sitting directly in ~/.ssh: the
// pre-authama keys a user already had. Detection is by pairing (a file with a
// .pub sibling) or by a .pub that parses as a public key - never by reading
// private key material. root is the key root, whose keys mark a loose file as
// a leftover copy of one authama manages.
func LooseKeysIn(sshDir, root string) []LooseKey {
	entries, err := os.ReadDir(sshDir)
	if err != nil {
		return nil
	}
	stems := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || managedInSSHDir[name] || skipName(name) {
			continue
		}
		switch {
		case strings.HasSuffix(name, ".pub"):
			body, err := os.ReadFile(filepath.Join(sshDir, name))
			if err != nil || !authkeys.IsValidPublicKey(strings.TrimSpace(string(body))) {
				continue
			}
			stems[strings.TrimSuffix(name, ".pub")] = true
		default:
			if _, err := os.Lstat(filepath.Join(sshDir, name+".pub")); err == nil {
				stems[name] = true
			}
		}
	}
	managed := managedBlobs(sshDir, root)
	out := make([]LooseKey, 0, len(stems))
	for stem := range stems {
		k := LooseKey{Name: stem}
		if b, err := os.ReadFile(filepath.Join(sshDir, stem+".pub")); err == nil {
			f := strings.Fields(strings.TrimSpace(string(b)))
			if len(f) >= 2 {
				k.Type = f[0]
				k.CopyOf = managed[f[1]]
			}
			if len(f) >= 3 {
				k.Comment = strings.Join(f[2:], " ")
			}
		}
		if k.Hint = LooksLikeDevbox(stem, k.Comment); k.Hint != "" {
			k.Devbox = true
		}
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// managedBlobs maps each public key blob under ~/.ssh/<keyRoot> to its path
// relative to ~/.ssh.
func managedBlobs(sshDir, keyRoot string) map[string]string {
	out := map[string]string{}
	root := filepath.Join(sshDir, keyRoot)
	_ = filepath.WalkDir(root, func(path string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() || !strings.HasSuffix(path, ".pub") {
			return nil
		}
		if strings.Contains(filepath.ToSlash(path), "/old/") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		if f := strings.Fields(string(b)); len(f) >= 2 {
			if rel, err := filepath.Rel(sshDir, strings.TrimSuffix(path, ".pub")); err == nil {
				out[f[1]] = filepath.ToSlash(rel)
			}
		}
		return nil
	})
	return out
}

// skipName filters dotfiles and the legacy per-profile files the layout refactor
// removed, neither of which is a key.
func skipName(base string) bool {
	return strings.HasPrefix(base, ".") || base == "config" || base == "known_hosts"
}

package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sangehq/authama/src/internal/platform"
	"github.com/sangehq/authama/src/internal/services/bundlesig"
	"github.com/sangehq/authama/src/internal/services/reconciler"

	"github.com/sangehq/authama/src/internal/brand"
	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/services/bundler"
	"github.com/sangehq/authama/src/internal/services/deployer"
	"github.com/sangehq/authama/src/internal/services/editor"
	"github.com/sangehq/authama/src/internal/services/history"
	"github.com/sangehq/authama/src/internal/services/jobs"
	"github.com/sangehq/authama/src/internal/services/keystore"
	"github.com/sangehq/authama/src/internal/services/keysvc"
	"github.com/sangehq/authama/src/internal/services/mutation"
	"github.com/sangehq/authama/src/internal/services/rotator"
	"github.com/sangehq/authama/src/internal/util/envnames"
	"github.com/sangehq/authama/src/internal/util/paths"
)

// A job is a change that reaches other machines - deploy, rotate, rollback -
// so no copy can preview it. POST /jobs/review says what it will do and what
// it is the same as; POST /jobs starts it, and its page streams the output
// from GET /jobs/{id}/events. One job runs at a time, under the lock for as
// long as it runs. A job can ask a question (rotate's "pasted the key?"),
// answered at POST /jobs/{id}/answer, and be cancelled between its steps at
// POST /jobs/{id}/cancel - both only by the session that started it, and
// with the PIN step-up every write needs (review R-GAP-06). Any other
// session watches it read-only. Nothing a job runs can prompt: ssh and ssh-copy-id
// run with stdin closed and BatchMode=yes (W12), and passphrases are never
// taken.

// jobFields are the form fields each job reads.
var jobFields = map[string][]string{
	"deploy":   {"key", "target", "direct"},
	"rotate":   {"key", "allow_unverified", "no_backup", "check", "force", "evict_old", "direct"},
	"rollback": {"key", "direct"},
	// revoke removes a key from every target and records it as revoked.
	"revoke": {"key", "reason"},
	// rotate-keys rotates the chosen keys (sel: keys, profiles, categories),
	// a profile's keys, or every key, one after another.
	"rotate-keys": {"sel", "profile", "all", "failed", "allow_unverified", "no_backup", "check", "force", "evict_old", "direct"},
	// revoke-keys revokes each chosen key, as `authama ssh key revoke` does.
	"revoke-keys": {"sel", "all", "reason"},
	// delete-keys deletes each chosen key, as `authama ssh key delete` does.
	"delete-keys": {"sel", "all", "revoke", "purge"},
	// bundle-restore lays a bundle from the state home's dist/ back.
	"bundle-restore": {"bundle", "require_signature"},
	// knownhosts-init scans a profile's hosts, or every host, and pins what
	// answers (trust on first use), as `ssh knownhosts init` does.
	"knownhosts-init": {"profile", "all", "force"},
	// knownhosts-pin scans one manifest host and pins its keys once the
	// person has seen their fingerprints, as `ssh knownhosts pin` does.
	"knownhosts-pin": {"host"},
	// delete-host and delete-profile are `ssh host delete` and `ssh profile
	// delete` with --revoke or --purge; the plain delete is a change.
	"delete-host":    {"profile", "alias", "revoke", "purge"},
	"delete-profile": {"name", "revoke", "purge"},
}

// readsOnlyHostKeys is the jobs that only ask a host for its public keys and
// write the local known_hosts. Nothing on a server changes, so a dev sandbox
// runs them, as the CLI does.
var readsOnlyHostKeys = map[string]bool{"knownhosts-init": true, "knownhosts-pin": true}

// bundleRe is what a bundle the web restores is named: authama-<stamp>.age as
// bundler writes it, or ssh-manager-<stamp>.age from a release before 0.1.1
// (bundler.LegacyBundlePrefix), which is still restorable.
var bundleRe = regexp.MustCompile(`^(authama|ssh-manager)-[0-9]{8}-[0-9]{6}(-[0-9]+)?\.age$`)

// jobSpec is a job ready to start: what it is, what it will do, and the steps.
type jobSpec struct {
	scope mutation.Scope
	what  []string
	run   func(j *jobs.Job) error
	// title names the job for people, "Rotate 10 keys"; items are what it
	// works through, one at a time, listed on the review; backup says it
	// writes an encrypted backup first, so it needs an age recipient; and
	// destroy says it cannot be undone from authama.
	title   string
	items   []string
	backup  bool
	destroy bool
	check   bool // a dry run: it changes nothing
}

// keyRef reads a "profile/key" field.
func keyRef(f url.Values) (manifest.KeyRef, error) {
	profile, key, ok := strings.Cut(strings.TrimSpace(f.Get("key")), "/")
	if !ok || !nameRe.MatchString(profile) || !nameRe.MatchString(key) {
		return manifest.KeyRef{}, badForm("key must be profile/key, each a name authama accepts")
	}
	return manifest.KeyRef{Profile: profile, KeyName: key}, nil
}

// buildJob turns a form into the job it asks for.
func buildJob(f url.Values, h home) (jobSpec, error) {
	action := f.Get("action")
	if _, ok := jobFields[action]; !ok {
		return jobSpec{}, badForm("unknown job %q", action)
	}
	// Everything but a bundle restore reaches real servers, which a sandbox
	// cannot contain: refused here, as the CLI refuses it.
	// Deleting keys without revoking them reaches no server.
	localOnly := (action == "delete-keys" || action == "delete-host" || action == "delete-profile") && !checked(f, "revoke")
	if action != "bundle-restore" && !readsOnlyHostKeys[action] && !localOnly {
		verb := action
		switch verb {
		case "rotate-keys":
			verb = "rotate"
		case "revoke-keys":
			verb = "revoke"
		case "delete-keys", "delete-host", "delete-profile":
			verb = "delete"
		}
		if err := h.p.RefuseOutsideSandbox(verb); err != nil {
			return jobSpec{}, badForm("%s", err.Error())
		}
	}
	retain := h.retain
	if retain < 1 {
		retain = 10
	}
	switch action {
	case "rotate-keys":
		return rotateKeysSpec(f, h, retain)
	case "revoke-keys":
		return revokeKeysSpec(f, h)
	case "delete-keys":
		return deleteKeysSpec(f, h)
	case "bundle-restore":
		return bundleRestoreSpec(f, h, retain)
	case "knownhosts-init":
		return knownhostsInitSpec(f, h, retain)
	case "knownhosts-pin":
		return knownhostsPinSpec(f, h, retain)
	case "delete-host", "delete-profile":
		return deleteWithOptionsSpec(f, h)
	}
	ref, err := keyRef(f)
	if err != nil {
		return jobSpec{}, err
	}
	key := ref.String()
	subjects := []history.Subject{{Kind: history.KindProfile, Name: ref.Profile}, {Kind: history.KindKey, Name: ref.KeyName}}
	switch action {
	case "deploy":
		target, err := optionalName(f, "target")
		if err != nil {
			return jobSpec{}, err
		}
		args := []string{key}
		where := "every host that uses it"
		if target != "" {
			args, where = append(args, target), target
		}
		direct := checked(f, "direct")
		if direct {
			args = append(args, "--direct")
		}
		return jobSpec{
			scope: mutation.Scope{Command: "deploy", Args: append(args, "--yes"), Source: history.SourceWeb, Subjects: subjects},
			what: []string{
				"installs the public half of " + key + " on " + where + ", and records where it went",
				"snapshots ~/.ssh first",
				"cannot answer a password prompt: a target that needs a password fails, and is deployed from a terminal",
			},
			run: func(j *jobs.Job) error { return deployJob(j, h.p, retain, key, target, direct) },
		}, nil
	case "rotate":
		o := rotateOptsOf(f)
		if checked(f, "check") {
			return rotateCheckSpec([]string{key}, rotateFlags([]string{key, "--check"}, o), subjects, h, o), nil
		}
		args := rotateFlags([]string{key, "--yes"}, o)
		return jobSpec{
			scope: mutation.Scope{Command: "rotate", Args: args, Source: history.SourceWeb, Subjects: subjects},
			what: append([]string{backupStep(o.skip)},
				"mints a new "+key+", deploys it to every host that uses the key, and proves each login",
				"moves the current key to old/, replacing any earlier predecessor, once every target is done",
				"asks you to paste the new public key where a target takes it by hand, and waits",
				forceStep(o.force), evictStep(o.evict)),
			run:   func(j *jobs.Job) error { return rotateJob(j, h.p, retain, key, o) },
			items: []string{key},
		}, nil
	case "revoke":
		reason, err := plain(f, "reason")
		if err != nil {
			return jobSpec{}, err
		}
		args := []string{key, "--yes"}
		if reason != "" {
			args = append(args, "--reason", reason)
		}
		return jobSpec{
			scope: mutation.Scope{Command: "key revoke", Args: args, Source: history.SourceWeb, Subjects: subjects},
			what: []string{
				"asks every target " + key + " is deployed to, through its host's provider, to remove it",
				"names each target it could not be removed from, for you to remove it there by hand",
				"records the key as revoked, so deploy and rollback refuse it from then on",
				"keeps the key's declaration, hosts and files: mint its successor next, with Rotate or keygen --force",
			},
			run: func(j *jobs.Job) error { return revokeJob(j, h.p, ref, reason) },
		}, nil
	default: // rollback
		direct := checked(f, "direct")
		rbArgs := []string{key, "--yes"}
		if direct {
			rbArgs = append(rbArgs, "--direct")
		}
		return jobSpec{
			scope: mutation.Scope{Command: "rollback", Args: rbArgs, Source: history.SourceWeb, Subjects: subjects},
			what: []string{
				"puts " + key + "'s old/ predecessor back, and keeps the rotated-in key in old/ so this can be undone",
				"checks every target is reachable first, and changes nothing if one is not",
				"deploys the restored key to each target, and snapshots ~/.ssh first",
			},
			run: func(j *jobs.Job) error { return rollbackJob(j, h.p, retain, key, direct) },
		}, nil
	}
}

func loadState(p paths.Paths) (*manifest.Manifest, *inventory.Inventory, error) {
	m, err := manifest.Load(p.Manifest())
	if err != nil {
		return nil, nil, err
	}
	inv, err := inventory.Load(p.Inventory())
	if err != nil {
		return nil, nil, err
	}
	return m, inv, nil
}

// deployJob is `authama ssh deploy` after its confirmation.
func deployJob(j *jobs.Job, p paths.Paths, retain int, key, target string, direct bool) error {
	m, inv, err := loadState(p)
	if err != nil {
		return err
	}
	mutation.SnapshotBeforeMutation(p, retain)
	if err := j.Step(); err != nil {
		return err
	}
	profile, keyName := splitKey(m, key)
	sum := newSummaryOf(j, "deploy", "authama ssh deploy "+profile+"/"+keyName,
		"Hosts marked not deployed do not have the key: it cannot log in there yet.")
	sum.pending(profile+"/"+keyName, "deploying")
	report, err := deployer.New(p, m, inv).Direct(direct).Unattended(j).Deploy(key, target)
	if err != nil {
		sum.show([]rotator.SummaryKey{{Ref: profile + "/" + keyName, Result: "not deployed", Severity: 2,
			Kind: rotator.Classify(err.Error()), Note: err.Error()}})
		return err
	}
	if err := inv.Save(p.Inventory()); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(j, report.Format())
	sum.show(deployRows(profile, keyName, report))
	if report.AnyError() {
		return errors.New("not every target took the key; see above")
	}
	return nil
}

// rotateJob is rotate's single-key path after its confirmation. A target that
// takes the key by hand pauses the job with the new public key to paste.
func rotateJob(j *jobs.Job, p paths.Paths, retain int, key string, o rotateOpts) error {
	allowUnverified, force := o.allow, o.force
	if err := p.RefuseOutsideSandbox("rotate"); err != nil {
		return err
	}
	if err := bundler.BackupBeforeDestroying(p, j, o.skip); err != nil {
		return err
	}
	m, inv, err := loadState(p)
	if err != nil {
		return err
	}
	mutation.SnapshotBeforeMutation(p, retain)
	if err := j.Step(); err != nil {
		return err
	}
	r := rotator.New(p, m, inv).Unattended(j)
	r.Direct = o.direct
	r.EvictOld = o.evict
	if !force {
		r = r.WithManualStep(manualPaste(j))
	}
	began, line := time.Now(), jobLine(j)
	res := rotator.RunResult{Ref: key, Via: r.Via(key)}
	// The summary of one key: under way, then how it went.
	show := func(replaced []string) {
		sum := rotator.SummarizeRun([]rotator.RunResult{res}, replaced, time.Since(began))
		if res.Report == nil && res.Err == nil {
			sum = rotator.Summary{Keys: rotator.Pending([]string{key}, "rotating")}
		}
		sum.Command = line
		j.SetSummary(sum)
	}
	show(nil)
	report, err := r.Rotate(key, allowUnverified, "")
	if err != nil {
		res.Err = err
		// Forced, a key that cannot rotate at all (no host uses it) is
		// replaced on this computer, as any other that cannot rotate in place.
		if force {
			_, _ = fmt.Fprintf(j, "not rotated: %v\n", err)
			if still := replaceFailed(j, p, []string{key}, o); len(still) == 0 {
				show([]string{key})
				return nil
			}
		}
		show(nil)
		return err
	}
	res.Report = &report
	if report.Committed {
		if err := inv.Save(p.Inventory()); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintln(j, report.Format())
	if !report.Committed {
		if still := replaceFailed(j, p, []string{key}, o); len(still) == 0 {
			show([]string{key})
			return nil
		}
		show(nil)
		return errors.New("the rotation did not complete; see above")
	}
	show(nil)
	return nil
}

// rollbackJob is `authama ssh rollback` after its confirmation.
func rollbackJob(j *jobs.Job, p paths.Paths, retain int, key string, direct bool) error {
	m, inv, err := loadState(p)
	if err != nil {
		return err
	}
	mutation.SnapshotBeforeMutation(p, retain)
	if err := j.Step(); err != nil {
		return err
	}
	profile, keyName := splitKey(m, key)
	sum := newSummaryOf(j, "rollback", "authama ssh rollback "+profile+"/"+keyName,
		"Hosts marked not rolled back still trust the newer key.")
	sum.pending(profile+"/"+keyName, "rolling back")
	rb := rotator.New(p, m, inv).Unattended(j)
	rb.Direct = direct
	report, err := rb.Rollback(key)
	if err != nil {
		sum.show([]rotator.SummaryKey{{Ref: profile + "/" + keyName, Result: "not rolled back", Severity: 2,
			Kind: rotator.Classify(err.Error()), Note: err.Error()}})
		return err
	}
	if err := inv.Save(p.Inventory()); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(j, report.Format())
	sum.show(rollbackRows(profile, keyName, report))
	if !report.Committed {
		return errors.New("the rollback did not complete; see above")
	}
	return nil
}

// rotateKeysSpec is `authama ssh rotate <profile> --yes` or `authama ssh rotate --all
// --yes`: every key the selection holds that a host uses, one after another.
func rotateKeysSpec(f url.Values, h home, retain int) (jobSpec, error) {
	sel, args, subjects, err := keySelection(f, h.p)
	if err != nil {
		return jobSpec{}, err
	}
	o := rotateOptsOf(f)
	names, err := selected(h.p, sel, o.force)
	if err != nil {
		return jobSpec{}, err
	}
	if len(names) == 0 {
		return jobSpec{}, badForm("no key there is used by a host, so there is nothing to rotate")
	}
	if checked(f, "check") {
		return rotateCheckSpec(names, rotateFlags(append(args, "--check"), o), subjects, h, o), nil
	}
	args = rotateFlags(args, o)
	return jobSpec{
		scope: mutation.Scope{Command: "rotate", Args: append(args, "--yes"), Source: history.SourceWeb, Subjects: subjects},
		what: []string{
			backupStep(o.skip),
			fmt.Sprintf("rotates %d key(s), one at a time, in the order listed: each is minted, deployed and logged in with before the next", len(names)),
			"a key that fails is left as it was, and the rest go on",
			"asks you to paste a new public key wherever a target takes it by hand, and waits",
			forceStep(o.force),
			evictStep(o.evict),
		},
		run:   func(j *jobs.Job) error { return rotateKeysJob(j, h.p, retain, sel, o) },
		items: names,
	}, nil
}

// rotateOpts are a rotation's options as the review chose them: go on
// unverified, skip the backup, force, and the previous-key policy (evict the
// key in old/, or keep it).
type rotateOpts struct{ allow, skip, force, evict, direct bool }

// rotateOptsOf reads a rotation's options from its form.
func rotateOptsOf(f url.Values) rotateOpts {
	return rotateOpts{allow: checked(f, "allow_unverified"), skip: checked(f, "no_backup"),
		force: checked(f, "force"), evict: evictOld(f), direct: checked(f, "direct")}
}

// evictOld is the previous-key policy a form chose: evict_old=1 evicts,
// evict_old=0 keeps, and with neither (or "auto", the switch left at its
// default) a forced rotation - a factory reset - evicts and any other keeps,
// as `authama ssh rotate` decides it. The review's switch sends 1 when ticked
// (auto under Force, until changed), and under Force a 0 after it, so
// unticking it sticks: the first value wins.
func evictOld(f url.Values) bool {
	switch f.Get("evict_old") {
	case "1":
		return true
	case "0":
		return false
	}
	return checked(f, "force")
}

// rotateFlags is args with the rotation's options as the CLI spells them, so
// a job's command line - a dry run's too - names every option chosen,
// including the previous-key policy: --evict-old when it is evicted, and
// --keep-old when a forced run keeps it.
func rotateFlags(args []string, o rotateOpts) []string {
	out := slices.Clone(args)
	if o.allow {
		out = append(out, "--allow-unverified")
	}
	if o.skip {
		out = append(out, "--no-key-backup")
	}
	if o.force {
		out = append(out, "--force")
	}
	switch {
	case o.evict:
		out = append(out, "--evict-old")
	case o.force:
		out = append(out, "--keep-old")
	}
	if o.direct {
		out = append(out, "--direct")
	}
	return out
}

// selected is the keys a selection rotates: those a host uses, and, forced
// (a factory reset), those no host uses too, which are replaced on this
// computer.
func selected(p paths.Paths, sel keysvc.Selection, force bool) ([]string, error) {
	m, inv, err := loadState(p)
	if err != nil {
		return nil, err
	}
	rows, err := keysvc.New(m, inv, p.SSHDir).Select(sel)
	if err != nil {
		return nil, badForm("%s", err.Error())
	}
	var names []string
	for _, r := range rows {
		if r.Wired() || force {
			names = append(names, r.Ref.String())
		}
	}
	return names, nil
}

func rotateKeysJob(j *jobs.Job, p paths.Paths, retain int, sel keysvc.Selection, o rotateOpts) error {
	allowUnverified, force := o.allow, o.force
	if err := p.RefuseOutsideSandbox("rotate"); err != nil {
		return err
	}
	if err := bundler.BackupBeforeDestroying(p, j, o.skip); err != nil {
		return err
	}
	m, inv, err := loadState(p)
	if err != nil {
		return err
	}
	// Worked out again under the lock: the review was a moment ago.
	names, err := selected(p, sel, force)
	if err != nil {
		return err
	}
	mutation.SnapshotBeforeMutation(p, retain)
	j.Plan(names)
	r := rotator.New(p, m, inv).Unattended(j)
	r.Direct = o.direct
	r.EvictOld = o.evict
	if !force {
		// Forced, nothing stops to ask for a paste: a target that takes the
		// key by hand cannot verify, so the key is replaced on this computer
		// and listed as needing its paste.
		r = r.WithManualStep(manualPaste(j))
	}
	// RotateEach calls next once before each key, so the count it keeps is
	// the number of keys already finished.
	at := 0
	began := time.Now()
	line := jobLine(j)
	show := func(rest []string, now string, replaced []string) rotator.Summary {
		sum := rotator.SummarizeRun(r.Results(), replaced, time.Since(began))
		sum.Command = line
		sum.Keys = append(sum.Keys, rotator.Pending(rest, now)...)
		j.SetSummary(sum)
		return sum
	}
	next := func() error {
		if err := j.Step(); err != nil {
			return err
		}
		j.Progress(at, len(names), "rotating "+names[at])
		show(names[at:], "rotating", nil)
		at++
		return nil
	}
	failed, err := r.RotateEach(names, allowUnverified, "", j, func() error { return inv.Save(p.Inventory()) }, next)
	if err != nil {
		return err
	}
	before := failed
	failed = replaceFailed(j, p, failed, o)
	saveErr := rotator.SaveFailed(p, show(nil, "", without(before, failed)).Failed())
	for _, n := range failed {
		j.Failed(n)
	}
	j.Progress(len(names), len(names), "")
	// The CLI fails on this write too: dropping the error left "retry the
	// failed ones" reading a stale list after a run that looked finished
	// (audit B-06).
	var errs []error
	if len(failed) > 0 {
		errs = append(errs, fmt.Errorf("%d of %d key(s) were not rotated, and are as they were: %s",
			len(failed), len(names), strings.Join(failed, ", ")))
	}
	if saveErr != nil {
		errs = append(errs, retryListErr(saveErr))
	}
	return errors.Join(errs...)
}

// retryListErr says that the list of keys to retry, rotate --failed's input,
// was not written, which leaves "retry the failed ones" reading an old one.
func retryListErr(err error) error {
	return fmt.Errorf("the list of keys to retry was not saved, so retrying the failed ones "+
		"would use an old list: %w", err)
}

// manualPaste is rotate's pause at a target that takes the key by hand.
func manualPaste(j *jobs.Job) rotator.ManualStep {
	return func(alias, where, pubkey string) bool {
		_, _ = fmt.Fprintf(j, "%s: this target takes the key by hand. %s\n", alias, where)
		return j.Ask("Paste this key where "+alias+" takes it, then confirm: authama will log in with it to prove it.",
			strings.TrimSpace(pubkey))
	}
}

// bundleRestoreSpec is `authama ssh restore <bundle> --yes`, for a bundle in the
// state home's dist/, with the identity from AUTHAMA_AGE_IDENTITY_FILE.
// The web takes no identity, and no passphrase for one.
func bundleRestoreSpec(f url.Values, h home, retain int) (jobSpec, error) {
	b := strings.TrimSpace(f.Get("bundle"))
	if !bundleRe.MatchString(b) {
		return jobSpec{}, badForm("bundle %q is not a bundle authama writes", b)
	}
	path := filepath.Join(h.p.DistDir(), b)
	if _, err := os.Stat(path); err != nil {
		return jobSpec{}, badForm("no bundle %s in %s", b, h.p.DistDir())
	}
	require := checked(f, "require_signature")
	args := []string{b, "--yes"}
	if require {
		args = append(args, "--require-signature")
	}
	return jobSpec{
		scope: mutation.Scope{Command: "restore", Args: args, Source: history.SourceWeb},
		what: []string{
			"checks the signature next to it (" + b + ".sig), if any, against bundle_signers: a bundle changed after it was signed is refused",
			"decrypts " + b + " with the identity in AUTHAMA_AGE_IDENTITY_FILE, which cannot have a passphrase here",
			"refuses it, writing nothing, if it sets SSH options that could redirect or weaken connections or sends a token to another host; " +
				"a bundle you made yourself is restored with `authama ssh restore " + b + " --allow-risky-options`",
			"lays its keys and config-home files back over what is there, snapshotting ~/.ssh first",
			"then sets every mode right and renders ~/.ssh/config",
		},
		run: func(j *jobs.Job) error { return bundleRestoreJob(j, h.p, retain, path, require) },
	}, nil
}

func bundleRestoreJob(j *jobs.Job, p paths.Paths, retain int, path string, requireSig bool) error {
	sig, err := bundlesig.Check(path, bundlesig.Options{Signers: bundlesig.SignersPath(p), Require: requireSig})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(j, sig.String())
	if w := sig.Warning(path); w != "" {
		_, _ = fmt.Fprintln(j, w)
	}
	ident := envnames.Get(nil, envnames.AgeIdentityFile)
	if ident == "" {
		return errors.New("AUTHAMA_AGE_IDENTITY_FILE is not set where authama serve runs; restore from a terminal " +
			"with `authama ssh restore " + filepath.Base(path) + " -i <identity>`")
	}
	mutation.SnapshotBeforeMutation(p, retain)
	if err := j.Step(); err != nil {
		return err
	}
	sum := newSummaryOf(j, "restore", "", "")
	sum.pending(bundleOwner(path)+"/keys", "restoring")
	res, err := bundler.New(p.SSHDir, p.ConfigDir, bundler.AgeCipher{}).WithKeyRoot(manifest.KeyRootAt(p.Manifest())).
		WithReplacedDir(bundler.ReplacedDir(p, time.Now())).Restore(path, ident, keystore.New().Fingerprint)
	if err != nil {
		sum.show([]rotator.SummaryKey{{Ref: bundleOwner(path) + "/keys", Result: "not restored", Severity: 2,
			Kind: rotator.KindFailed, Note: err.Error()}})
		return err
	}
	finishErr := bundler.FinishRestore(p)
	_, _ = fmt.Fprintln(j, res.Format())
	sum.show(restoreRows(path, res))
	if finishErr != nil {
		return fmt.Errorf("keys restored, but ~/.ssh is not usable yet: %w", finishErr)
	}
	return nil
}

type jobReview struct {
	Title   string
	Command string
	What    []string
	Items   []string
	Checks  []preflight
	Blocked bool
	Destroy bool
	Remote  bool // it logs in to other machines
	// CanCheck offers a dry run of this job first; Check says it is one.
	CanCheck, Check bool
	Fields          []formField
	Busy            *jobs.View
	// Back is the page the job was chosen on, and BackLabel names it: where
	// Cancel goes.
	Back, BackLabel string
	// Options are the switches the review can be done again with; Kept are
	// the fields carried past them.
	Options []jobOption
	Kept    []formField
	// Forced is a forced rotation; Backup says an encrypted backup is written
	// first.
	Forced, Backup bool
	// Picker is a bulk key job's picker, ticked as the form chose; Empty says
	// no key is chosen yet. Action is the job's form action.
	Picker *pickerData
	Empty  bool
	Action string
	// OldKey is a rotation's previous-key policy, as its facts show it:
	// "evicted" or "kept"; "" for any other job.
	OldKey string
}

// jobOption is one switch on a job's review: turning it reviews the job
// again with the field set or cleared.
type jobOption struct {
	Name, Label, Detail string
	On, Danger          bool
	// Text is a text field rather than a switch, holding Value.
	Text               bool
	Value, Placeholder string
	// Sticky is a switch that is on by default: its form sends a 0 after it,
	// so turning it off is kept when the review is done again. Send is what
	// it sends when on, "1" when empty: "auto" is on only by that default,
	// so it follows Force if Force is turned off again.
	Sticky bool
	Send   string
}

// jobOptions are the switches a job's review offers, and the fields carried
// past them unchanged.
func jobOptions(f url.Values, fields []formField) ([]jobOption, []formField) {
	var opts []jobOption
	switch f.Get("action") {
	case "rotate", "rotate-keys":
		opts = []jobOption{
			{Name: "no_backup", Label: "Skip the encrypted backup",
				Detail: "A clean rotation: no backup bundle is written. Each replaced key is still kept under old/ for a rollback."},
			{Name: "allow_unverified", Label: "Go on when a login cannot be verified",
				Detail: "Off, a key whose new login cannot be proved stops the job and keeps working as before."},
			{Name: "force", Label: "Force: replace what cannot rotate in place", Danger: true,
				Detail: "A factory reset of the keys chosen: a key never deployed, whose host cannot be reached, whose target takes the key by hand, or that no host uses, is replaced on this computer anyway and must be deployed next. Until then a host that trusted the old key cannot be logged in to with it; the old key stays under old/ for a rollback."},
			evictOption(checked(f, "force")),
			directOption,
		}
	case "deploy", "rollback":
		opts = []jobOption{directOption}
	case "revoke-keys":
		opts = []jobOption{{Name: "reason", Label: "Reason (optional)", Text: true, Placeholder: "laptop lost, contractor left…",
			Detail: "Kept with the revocation record and shown in the history."}}
	case "bundle-restore":
		opts = []jobOption{{Name: "require_signature", Label: "Require a trusted signature",
			Detail: "Refuse the bundle unless its .sig is a good signature by a key in bundle_signers, as restore --require-signature does."}}
	case "delete-keys", "delete-host", "delete-profile":
		opts = []jobOption{
			{Name: "revoke", Label: "Revoke each from its targets first",
				Detail: "Removes the key from every server it was deployed to before forgetting it."},
			{Name: "purge", Label: "Delete the key files too, after an encrypted backup", Danger: true,
				Detail: "Off, the files stay in ~/.ssh and only the declaration and record go."},
		}
	}
	names := map[string]bool{}
	for i := range opts {
		opts[i].On = checked(f, opts[i].Name)
		if opts[i].Name == "evict_old" {
			opts[i].On = evictOld(f)
			if v := f.Get("evict_old"); opts[i].Sticky && (v == "" || v == "auto") {
				opts[i].Send = "auto"
			}
		}
		opts[i].Value = f.Get(opts[i].Name)
		names[opts[i].Name] = true
	}
	var kept []formField
	for _, fl := range fields {
		if !names[fl.Name] && fl.Name != "check" {
			kept = append(kept, fl)
		}
	}
	return opts, kept
}

// directOption is deploy, rotate and rollback's --direct: connect to each
// host's hostname, user and port instead of its alias through the managed
// config (ssh.deploy_route direct for one job).
var directOption = jobOption{Name: "direct", Label: "Connect directly, not through the host's ssh config",
	Detail: "Off (the default), each host is reached as `ssh <alias>` reaches it, through its ProxyJump, ProxyCommand, Cloudflare Access or VM route. On, authama connects to the hostname, user and port the manifest names, as before; a host behind a jump or a tunnel is then out of reach."}

// evictOption is the previous-key switch on a rotation's review: off, the key
// in old/ is kept, and a key whose previous key still logs in somewhere does
// not rotate; on, that previous key is taken off those servers first. Under
// Force it is on by default, since a factory reset should leave only the
// new key, and it says so.
func evictOption(forced bool) jobOption {
	o := jobOption{Name: "evict_old", Label: "Take the previous key off servers",
		Detail: "The key a rotation leaves in old/ is kept unless this is on. On, where that previous key still logs in, it is taken off those servers first, then dropped; a server it cannot be taken off (one that takes keys by hand, or does not answer) is named, to remove it there yourself. Off, a key whose previous key still logs in somewhere is not rotated."}
	if forced {
		o.Sticky = true
		o.Detail = "On by default with Force: a factory reset leaves only the new key, so the key in old/ is taken off every server it still logs in to, then dropped; a server it cannot be taken off is named, to remove it there yourself. Turn it off to keep the previous key: a key whose previous key still logs in somewhere is then not replaced."
	}
	return o
}

// jobBack is the page a job was chosen on: a key's own page, the list it
// was picked from, Snapshots or Hosts.
func jobBack(f url.Values) (href, label string) {
	switch f.Get("action") {
	case "deploy", "rotate", "rollback", "revoke":
		if k := f.Get("key"); strings.Contains(k, "/") {
			return "/keys/" + k, k
		}
	case "bundle-restore":
		return "/snapshots", "Snapshots"
	case "knownhosts-init", "knownhosts-pin":
		return "/hosts", "Hosts"
	case "delete-host":
		return "/hosts/" + f.Get("profile") + "/" + f.Get("alias"), f.Get("alias")
	case "delete-profile":
		return "/profiles", "Profiles"
	}
	return "/keys", "Keys"
}

func jobCommand(s mutation.Scope) string {
	return strings.TrimSpace(brand.Line(s.Command) + " " + strings.Join(s.Args, " "))
}

func carriedJob(f url.Values) []formField {
	out := []formField{{"action", f.Get("action")}}
	for _, k := range jobFields[f.Get("action")] {
		// The switch and the 0 after it: the first value is the choice.
		if k == "evict_old" {
			if v := f.Get(k); v != "" {
				out = append(out, formField{k, v})
			}
			continue
		}
		// sel holds every key chosen, so every value goes on.
		for _, v := range f[k] {
			out = append(out, formField{k, v})
		}
	}
	return out
}

// jobPages holds the job handlers, kept off pages for the same reason pages
// is kept off Server: no type grows into a facade.
type jobPages struct{ s *Server }

func (h jobPages) fail(w http.ResponseWriter, r *http.Request, err error) { pages(h).fail(w, r, err) }

// parseJob builds the job a form describes: a review's form, sent or in its
// address, or the Start button's, which is always sent.
func (h jobPages) parseJob(w http.ResponseWriter, r *http.Request, f url.Values) (jobSpec, bool) {
	spec, err := buildJob(f, home{p: h.s.opts.Engine.Home(), retain: h.s.opts.Retain})
	if err != nil {
		h.s.renderError(w, r, http.StatusBadRequest, "That job cannot be run", err.Error())
		return jobSpec{}, false
	}
	describeJob(f, &spec)
	return spec, true
}

// bulkActions are the jobs that act on keys chosen in the picker: their
// review page is where the keys are chosen.
var bulkActions = map[string]string{"rotate-keys": "rotate", "revoke-keys": "revoke", "delete-keys": "delete"}

// bulkTitles name a bulk job's review before any key is chosen.
var bulkTitles = map[string]string{"rotate-keys": "Rotate keys", "revoke-keys": "Revoke keys", "delete-keys": "Delete keys"}

// chosen reports whether a bulk job's form names any key, profile or category.
func chosen(f url.Values) bool {
	if checked(f, "all") || strings.TrimSpace(f.Get("profile")) != "" {
		return true
	}
	for _, v := range f["sel"] {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// reviewPicker is the key picker a bulk job's review draws, ticked as f
// chose; nil for any other job.
func (h jobPages) reviewPicker(f url.Values) (*pickerData, error) {
	kind, ok := bulkActions[f.Get("action")]
	if !ok {
		return nil, nil
	}
	kv, err := h.s.opts.Engine.Keys()
	if err != nil {
		return nil, err
	}
	d := pickerData{Action: kind, Profiles: kv.Picker, Categories: kv.Categories, All: checked(f, "all"), Chosen: map[string]bool{}}
	for _, v := range f["sel"] {
		d.Chosen[strings.TrimSpace(v)] = true
	}
	if p := strings.TrimSpace(f.Get("profile")); p != "" {
		d.Chosen[p] = true
	}
	return &d, nil
}

// handleJobReview is a job's review: what it checks, does and works
// through, its options and its Start button. A bulk key job's review is also
// where its keys are chosen: opened from a link (GET) it shows the picker,
// with nothing chosen yet; each change sends the form again.
func (h jobPages) handleJobReview(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.s.renderError(w, r, http.StatusBadRequest, "Unreadable form", err.Error())
		return
	}
	f := r.Form
	// rotate --failed: the keys the last rotation or dry run left, from the
	// command line or the page, chosen for this one.
	if f.Get("action") == "rotate-keys" && checked(f, "failed") {
		left, err := rotator.LoadFailed(h.s.opts.Engine.Home())
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if len(left) == 0 {
			h.s.renderError(w, r, http.StatusBadRequest, "Nothing to run again", "No key was left by the last rotation or dry run.")
			return
		}
		f["sel"] = left
		f.Del("failed")
	}
	// Asked for by its address with no job named - a reload of an older
	// review, Back - it says so, as any form's answer does.
	if r.Method == http.MethodGet && f.Get("action") == "" {
		h.s.handleFormAnswerAgain(w, r)
		return
	}
	picker, err := h.reviewPicker(f)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if picker != nil && !chosen(f) {
		title := bulkTitles[f.Get("action")]
		rev := jobReview{Title: title, Picker: picker, Empty: true, Fields: carriedJob(f), Action: f.Get("action")}
		rev.Back, rev.BackLabel = jobBack(f)
		rev.Options, rev.Kept = jobOptions(f, rev.Fields)
		rev.Kept = withoutPicked(rev.Kept)
		h.s.render(w, http.StatusOK, "job_review", h.s.newView(r, "", title, rev))
		return
	}
	spec, ok := h.parseJob(w, r, f)
	if !ok {
		return
	}
	var what []string
	for _, w := range spec.what {
		if w != "" {
			what = append(what, w)
		}
	}
	rev := jobReview{Title: spec.title, Command: jobCommand(spec.scope), What: what, Items: spec.items,
		Destroy: spec.destroy, Remote: reachesServers(f), Fields: carriedJob(f), Picker: picker, Action: f.Get("action"),
		Check:    spec.check,
		CanCheck: !spec.check && (f.Get("action") == "rotate" || f.Get("action") == "rotate-keys")}
	if j := h.s.jobs.Running(); j != nil {
		v, _ := j.View()
		rev.Busy = &v
	}
	rev.Back, rev.BackLabel = jobBack(f)
	if !spec.check {
		rev.Options, rev.Kept = jobOptions(f, rev.Fields)
	}
	if picker != nil {
		rev.Kept = withoutPicked(rev.Kept)
	}
	rev.Forced, rev.Backup = checked(f, "force") && !spec.check, spec.backup
	if a := f.Get("action"); a == "rotate" || a == "rotate-keys" {
		rev.OldKey = "kept"
		if evictOld(f) {
			rev.OldKey = "evicted"
		}
	}
	rev.Checks = preflights(f, spec, rev.Busy != nil)
	rev.Blocked = blocked(rev.Checks)
	h.s.render(w, http.StatusOK, "job_review", h.s.newView(r, "", spec.title, rev))
}

// withoutPicked drops the fields the picker sends itself.
func withoutPicked(fields []formField) []formField {
	var out []formField
	for _, f := range fields {
		if f.Name != "sel" && f.Name != "all" && f.Name != "profile" {
			out = append(out, f)
		}
	}
	return out
}

func (h jobPages) handleJobStart(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.s.renderError(w, r, http.StatusBadRequest, "Unreadable form", err.Error())
		return
	}
	spec, ok := h.parseJob(w, r, r.PostForm)
	if !ok || !ownerGate(h).stepUp(w, r) {
		return
	}
	// The job is this session's: only it answers or cancels it (R-GAP-06).
	j, err := h.s.jobs.StartFor(sessionOwner(r), h.s.opts.Engine.Home(), spec.scope, spec.run)
	var busy jobs.ErrBusy
	switch {
	case errors.As(err, &busy):
		http.Redirect(w, r, "/jobs/"+busy.ID, http.StatusSeeOther)
	case err != nil:
		h.s.renderError(w, r, http.StatusConflict, "The job was not started", err.Error())
	default:
		j.SetTitle(spec.title)
		v, _ := j.View()
		http.Redirect(w, r, "/jobs/"+v.ID, http.StatusSeeOther)
	}
}

func (h jobPages) job(w http.ResponseWriter, r *http.Request) *jobs.Job {
	id := r.PathValue("id")
	j := h.s.jobs.Get(id)
	if j == nil || !nameRe.MatchString(id) {
		h.fail(w, r, ErrNotFound)
		return nil
	}
	return j
}

func (h jobPages) handleJob(w http.ResponseWriter, r *http.Request) {
	j := h.job(w, r)
	if j == nil {
		return
	}
	v, _ := j.View()
	v.Summary = pageSummary(v)
	page := jobPage{View: v, Mine: j.OwnedBy(sessionOwner(r))}
	h.s.render(w, http.StatusOK, "job", h.s.newView(r, "", brand.Line(v.Command), page))
}

// jobPage is a job's page: the job, and whether the session viewing it is
// the one that started it. Only that session is offered Answer and Cancel;
// any other sees the job read-only (review R-GAP-06).
type jobPage struct {
	jobs.View
	Mine bool
}

// sessionOwner is the owner id of the request's session, "" without one.
func sessionOwner(r *http.Request) string {
	if sess := sessionFrom(r.Context()); sess != nil {
		return sess.owner
	}
	return ""
}

// ownedJob is the job a POST names, when the session posting it started it
// and has given the PIN within the step-up window, as every other write
// needs; otherwise it renders the refusal and returns nil.
func (h jobPages) ownedJob(w http.ResponseWriter, r *http.Request) *jobs.Job {
	j := h.job(w, r)
	if j == nil {
		return nil
	}
	if !j.OwnedBy(sessionOwner(r)) {
		h.s.renderError(w, r, http.StatusForbidden, "Not your job",
			"This job was started from another sign-in: another browser, or this one before it signed in again. "+
				"Only the sign-in that started a job can answer or cancel it; here it can only be watched.")
		return nil
	}
	if err := r.ParseForm(); err != nil {
		h.s.renderError(w, r, http.StatusBadRequest, "Unreadable form", err.Error())
		return nil
	}
	if !ownerGate(h).stepUp(w, r) {
		return nil
	}
	return j
}

// pageSummary is the summary a job's page draws: the job's own, or, before
// the job has set one, a summary that is only starting - the keys it has
// planned waiting, or none yet - so the page draws one output from its first
// moment and never the old console in its place.
func pageSummary(v jobs.View) rotator.Summary {
	if sum, ok := v.Summary.(rotator.Summary); ok {
		return sum
	}
	sum := rotator.Summary{Command: strings.TrimSpace(brand.Line(v.Command) + " " + strings.Join(v.Args, " "))}
	if f := strings.Fields(v.Command); len(f) > 0 {
		sum.Verb = f[len(f)-1]
	}
	if v.Progress != nil && (v.State == jobs.Running || v.State == jobs.Waiting) {
		var names []string
		for _, it := range v.Progress.Items {
			names = append(names, it.Name)
		}
		sum.Keys = rotator.Pending(names, "")
	}
	return sum
}

// handleJobEvents streams a job's output as server-sent events: each new
// line as a "line" event, and the job's state as a "state" event whenever it
// changes. The stream ends with the job.
func (h jobPages) handleJobEvents(w http.ResponseWriter, r *http.Request) {
	j := h.job(w, r)
	if j == nil {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming is not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	sent, state, progress, items, summary := 0, "", "", "", 0
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		v, changed := j.View()
		// sent counts lines from the job's start; lines the job let go
		// (past jobs.MaxLines) are skipped, not resent out of order.
		if sent < v.Dropped {
			sent = v.Dropped
		}
		for ; sent-v.Dropped < len(v.Lines); sent++ {
			writeEvent(w, "line", v.Lines[sent-v.Dropped])
		}
		if v.Progress != nil {
			// "done total label": the label is the rest of the line.
			if pr := fmt.Sprintf("%d %d %s", v.Progress.Done, v.Progress.Total, v.Progress.Label); pr != progress {
				progress = pr
				writeEvent(w, "progress", pr)
			}
			// Each item's state, "name=state" joined by spaces: the page
			// marks a key done, running or failed as the job moves on.
			if len(v.Progress.Items) > 0 {
				parts := make([]string, len(v.Progress.Items))
				for i, it := range v.Progress.Items {
					parts[i] = it.Name + "=" + it.State
				}
				if it := strings.Join(parts, " "); it != items {
					items = it
					writeEvent(w, "items", it)
				}
			}
		}
		// The summary's version: the page fetches the summary again when it
		// changes, as a key finishes.
		if v.SummaryVersion != summary {
			summary = v.SummaryVersion
			writeEvent(w, "summary", strconv.Itoa(summary))
		}
		if v.State != state {
			state = v.State
			writeEvent(w, "state", state)
		}
		flusher.Flush()
		if state == jobs.Done || state == jobs.Failed || state == jobs.Cancelled {
			return
		}
		select {
		case <-changed:
		case <-heartbeat.C:
			_, _ = io.WriteString(w, ": still running\n\n")
		case <-r.Context().Done():
			return
		}
	}
}

// writeEvent writes one event. A line holds no newline, so it is one data field.
func writeEvent(w io.Writer, event, data string) {
	data = strings.NewReplacer("\r", "", "\n", " ").Replace(data)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
}

func (h jobPages) handleJobAnswer(w http.ResponseWriter, r *http.Request) {
	j := h.ownedJob(w, r)
	if j == nil {
		return
	}
	v, _ := j.View()
	if !h.s.jobs.Answer(v.ID, r.PostFormValue("answer") == "yes") {
		h.s.renderError(w, r, http.StatusConflict, "Nothing to answer", "The job is not waiting on a question.")
		return
	}
	http.Redirect(w, r, "/jobs/"+v.ID, http.StatusSeeOther)
}

func (h jobPages) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	j := h.ownedJob(w, r)
	if j == nil {
		return
	}
	v, _ := j.View()
	h.s.jobs.Cancel(v.ID)
	http.Redirect(w, r, "/jobs/"+v.ID, http.StatusSeeOther)
}

// revokeJob is `authama ssh key revoke` after its confirmation.
func revokeJob(j *jobs.Job, p paths.Paths, ref manifest.KeyRef, reason string) error {
	mutation.LockForMutation(p)
	if err := j.Step(); err != nil {
		return err
	}
	res, err := editor.New(p).Unattended(j).RevokeKey(ref, reason)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(j, "revoked %s (%s)\n", res.Key, res.Fingerprint)
	if len(res.Removed) > 0 {
		_, _ = fmt.Fprintf(j, "  removed from: %s\n", strings.Join(res.Removed, ", "))
	}
	if len(res.NotRemoved) > 0 {
		_, _ = fmt.Fprintf(j, "  NOT removed from (remove it there by hand): %s\n", strings.Join(res.NotRemoved, ", "))
		return errors.New("the key is revoked, but not every target could remove it; see above")
	}
	return nil
}

// backupStep is a rotation's first step: the encrypted backup, or, when it
// is skipped, what that means.
func backupStep(skip bool) string {
	if skip {
		return "writes no encrypted backup: a clean rotation, so a key replaced now can come back only from old/, until the next rotation replaces that too"
	}
	return "writes an encrypted backup of ~/.ssh and the config first, so it needs a backup recipient"
}

// rotateCheckSpec is a dry run of a rotation, `authama ssh rotate ... --check`:
// for each key, every server it is used on is asked whether it answers and the
// current key still logs in, and a target that takes keys by hand is named.
// Nothing changes, so it takes no backup and no snapshot.
func rotateCheckSpec(names, args []string, subjects []history.Subject, h home, o rotateOpts) jobSpec {
	force := o.force
	what := []string{
		fmt.Sprintf("tests %d key(s), one at a time, and changes nothing", len(names)),
		"for each server a key is used on: it answers, and the current key still logs in",
		"names each target that takes a new key by hand, where the real rotation will stop and ask",
		"a key that would not rotate cleanly is marked failed, with why",
	}
	if force {
		what = []string{
			fmt.Sprintf("tests %d key(s), one at a time, as the forced rotation would run them, and changes nothing", len(names)),
			"for each server a key is used on: it answers, and the current key still logs in",
			"forced: a key that would fail or pause - never deployed, its host unreachable, pasted by hand, or used by no host - would be replaced on this computer instead, and is marked so, with why",
			"passes when every key would be rotated or replaced",
		}
	}
	if o.evict {
		what = append(what, "the previous key in old/: where it still logs in, it would be evicted - taken off those hosts, then dropped - and each key says from how many")
	} else {
		what = append(what, "the previous key in old/ is kept: a key whose previous key still logs in somewhere would stop, and is marked failed")
	}
	return jobSpec{
		scope: mutation.Scope{Command: "rotate", Args: args, Source: history.SourceWeb, Subjects: subjects},
		what:  what,
		run:   func(j *jobs.Job) error { return rotateCheckJob(j, h.p, names, o) },
		items: names,
		check: true,
	}
}

func rotateCheckJob(j *jobs.Job, p paths.Paths, names []string, o rotateOpts) (err error) {
	force := o.force
	m, inv, err := loadState(p)
	if err != nil {
		return err
	}
	r := rotator.New(p, m, inv)
	r.Direct = o.direct
	r.EvictOld = o.evict
	j.Plan(names)
	var failed []string
	var reports []rotator.CheckReport
	began := time.Now()
	line := jobLine(j)
	show := func(rest []string, now string) rotator.Summary {
		sum := rotator.SummarizeCheck(reports, time.Since(began))
		if force {
			sum = rotator.SummarizeForcedCheck(reports, time.Since(began))
		}
		sum.Command = line
		sum.Keys = append(sum.Keys, rotator.Pending(rest, now)...)
		j.SetSummary(sum)
		return sum
	}
	// Kept however the job ends, and a failure to keep it fails the job, as
	// it does the CLI's rotate --check (audit B-06).
	defer func() {
		if saveErr := rotator.SaveFailed(p, show(nil, "").Failed()); saveErr != nil {
			err = errors.Join(err, retryListErr(saveErr))
		}
	}()
	for i, n := range names {
		if err := j.Step(); err != nil {
			return err
		}
		j.Progress(i, len(names), "testing "+n)
		show(names[i:], "testing")
		rep, err := r.Check(n)
		if err != nil {
			kind := rotator.KindFailed
			if force {
				// Forced, a key no host uses is replaced on this computer:
				// named for what it is, it reads "would replace here".
				kind = rotator.Classify(err.Error())
			}
			rep = rotator.CheckReport{Key: n, Problem: err.Error(), ProblemKind: kind}
			_, _ = fmt.Fprintf(j, "FAIL %s\n       %v\n", n, err)
		} else {
			_, _ = fmt.Fprint(j, rep.Format())
		}
		reports = append(reports, rep)
		// A forced dry run fails only a key the forced run could not replace
		// either; any other dry run, each key that would not rotate cleanly.
		fails := !rep.OK()
		if force {
			fails = len(rotator.SummarizeForcedCheck([]rotator.CheckReport{rep}, 0).Failed()) > 0
		}
		if fails {
			failed = append(failed, n)
			j.Failed(n)
		}
	}
	j.Progress(len(names), len(names), "")
	if len(failed) > 0 {
		return fmt.Errorf("%d of %d key(s) would not rotate cleanly: %s; nothing was changed", len(failed), len(names), strings.Join(failed, ", "))
	}
	if force {
		_, _ = fmt.Fprintf(j, "every key would be rotated or replaced; nothing was changed\n")
		return nil
	}
	_, _ = fmt.Fprintf(j, "every key would rotate; nothing was changed\n")
	return nil
}

// splitKey is a key selector's profile and key name, as the manifest
// resolves it; the selector as given when it does not resolve.
func splitKey(m *manifest.Manifest, key string) (profile, name string) {
	if ref, err := m.ResolveKeySelector(key); err == nil {
		return ref.Profile, ref.KeyName
	}
	if p, n, ok := strings.Cut(key, "/"); ok {
		return p, n
	}
	return "key", key
}

// jobLine is a job's command line as a terminal would read it:
// "authama ssh rotate --all --check".
func jobLine(j *jobs.Job) string {
	v, _ := j.View()
	return strings.TrimSpace(brand.Line(v.Command) + " " + strings.Join(v.Args, " "))
}

// without is the names in all that are not in some.
func without(all, some []string) []string {
	skip := map[string]bool{}
	for _, n := range some {
		skip[n] = true
	}
	var out []string
	for _, n := range all {
		if !skip[n] {
			out = append(out, n)
		}
	}
	return out
}

// forceStep is what a forced rotation adds, or "" for one that is not.
func forceStep(force bool) string {
	if !force {
		return ""
	}
	return "forced, a factory reset of the keys chosen: a key that cannot be rotated in place (never deployed, its host unreachable, a target that takes the key by hand, or used by no host) is replaced on this computer instead, without stopping to ask for a paste, its old key moved to old/. Until the new key is deployed, a host that trusted the old one cannot be logged in to with it; deploy it next, or roll back from old/"
}

// replaceFailed is a forced rotation's fallback: each key the rotation could
// not rotate is replaced on this computer instead. It returns the keys still
// failed. A previous key that still logs in is evicted first when the review
// chose to (Take the previous key off servers, on by default under Force),
// and otherwise keeps its key from being replaced (audit A-BUG-01).
func replaceFailed(j *jobs.Job, p paths.Paths, failed []string, o rotateOpts) []string {
	if !o.force || len(failed) == 0 {
		return failed
	}
	_, _ = fmt.Fprintf(j, "forced: replacing %d key(s) the rotation could not rotate, on this computer\n", len(failed))
	_, still := reconciler.ReplaceLocally(p, failed, platform.EmitUseKeychain(), o.evict, j)
	return still
}

// evictStep is what the evict policy adds to a rotation's steps, or "".
func evictStep(evict bool) string {
	if !evict {
		return ""
	}
	return "evicts the previous key in old/: where it still logs in, it is taken off those servers first, then dropped; a server it cannot be taken off (by hand, or not answering) is named, to remove it there yourself"
}

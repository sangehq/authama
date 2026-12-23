// Package editor does manifest editing - profile/host add·edit·delete. Edits
// go through the manifest (never a hand-edited
// config), are validated, and written atomically. Delete prunes the inventory
// deployment record so no dangling tracking is left behind.
//
// Note: remote key REVOCATION on delete needs the provider adapters (gh/glab/REST),
// which are a later wave; until then revoke prunes local deployment tracking but
// does not call a remote (matching v1's behavior for manual/web-panel providers).
package editor

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/sangehq/authama/src/internal/core/inventory"
	"github.com/sangehq/authama/src/internal/core/manifest"
	"github.com/sangehq/authama/src/internal/core/naming"
	"github.com/sangehq/authama/src/internal/core/providers"
	"github.com/sangehq/authama/src/internal/core/renderer"
	"github.com/sangehq/authama/src/internal/platform"
	"github.com/sangehq/authama/src/internal/util/log"
	"github.com/sangehq/authama/src/internal/util/paths"
	"github.com/sangehq/authama/src/internal/util/perms"
)

// DeleteResult is what one manifest-level deletion changed. It is data for the
// caller to fold into its own report - it carries no Format of its own, because
// the manifest half of a deletion is no longer the whole story: the lifecycle
// service composes this with the config re-render, the known_hosts pruning and
// whatever happened to the key files, and only it can describe the outcome
// truthfully.
type DeleteResult struct {
	Removed string
	Revoked []string
	// NotRevoked are targets the key is deployed to that could not be revoked
	// from - the provider cannot remove keys, or the call failed - so the key
	// must be removed there by hand.
	NotRevoked []string
	PrunedKeys []string
}

// Editor edits the manifest at the resolved home.
type Editor struct {
	p paths.Paths
	// unattended, when set, is where a provider call that reaches a target
	// writes, with no prompt it could answer: a job from the web UI.
	unattended io.Writer
}

// Unattended makes target calls run with nobody to answer a prompt, their
// output to w, as a deploy started from the web UI does.
func (e *Editor) Unattended(w io.Writer) *Editor {
	e.unattended = w
	return e
}

// New builds a manifest editor.
func New(p paths.Paths) *Editor { return &Editor{p: p} }

func (e *Editor) load() (*manifest.Manifest, error) { return manifest.Load(e.p.Manifest()) }

// save validates then writes (so a bad edit can't be persisted).
func (e *Editor) save(m *manifest.Manifest) error {
	if err := manifest.ReleaseUsed(m); err != nil {
		return err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	return m.Save(e.p.Manifest())
}

// --- profiles --------------------------------------------------------------

// AddProfile adds a new profile. keyScope defaults to per_service.
func (e *Editor) AddProfile(name, keyScope string, keyName *string) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	if _, ok := m.Profiles[name]; ok {
		return fmt.Errorf("profile %q already exists", name)
	}
	if keyScope == "" {
		keyScope = "per_service"
	}
	if err := needsSharedKeyName(name, keyScope, keyName, m.Defaults.KeyType); err != nil {
		return err
	}
	m.SetProfile(name, manifest.Profile{KeyScope: keyScope, KeyName: keyName})
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "profile.add", log.Field{Key: "profile", Value: name})
	return nil
}

// needsSharedKeyName refuses a shared profile with no key_name. Every host in a
// shared profile resolves to that one name, so without it the profile can
// never take a host: `host add` fails on it, after the profile was already
// saved as if it were usable. The error suggests a name in the usual shape.
func needsSharedKeyName(profile, scope string, keyName *string, keyType string) error {
	if scope != "shared" || (keyName != nil && *keyName != "") {
		return nil
	}
	if keyType == "" {
		keyType = "ed25519"
	}
	return fmt.Errorf("a shared profile uses one key for every host, so it needs one: pass --key-name "+
		"(for example --key-name %s-%s)", profile, keyType)
}

// EditProfile updates a profile's key_scope and/or key_name (nil/empty keeps).
func (e *Editor) EditProfile(name string, keyScope *string, keyName *string) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	p, ok := m.Profiles[name]
	if !ok {
		return fmt.Errorf("unknown profile: %q", name)
	}
	scope := p.KeyScope
	if keyScope != nil && *keyScope != "" {
		scope = *keyScope
	}
	if keyName != nil {
		p.KeyName = keyName
	}
	if err := needsSharedKeyName(name, scope, p.KeyName, m.Defaults.KeyType); err != nil {
		return err
	}
	// Mutate the loaded profile rather than rebuilding one from the fields this
	// command knows about, so a field it does not edit (keys) survives the edit.
	p.KeyScope = scope
	m.SetProfile(name, p)
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "profile.edit", log.Field{Key: "profile", Value: name})
	return nil
}

// SetKeyComment sets a profile's key_comment template; "" returns it to
// defaults.key_comment. It applies to keys minted from now on: a key's comment
// is written into its .pub when ssh-keygen creates it.
func (e *Editor) SetKeyComment(name, tmpl string) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	p, ok := m.Profiles[name]
	if !ok {
		return fmt.Errorf("unknown profile: %q", name)
	}
	p.KeyComment = tmpl
	m.SetProfile(name, p)
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "profile.edit", log.Field{Key: "profile", Value: name})
	return nil
}

// CategoryResult reports what SetCategory changed on disk.
type CategoryResult struct {
	From, To       string // profile directories, relative to ~/.ssh
	Moved          bool   // the key directory was renamed from From to To
	RecordsUpdated int    // inventory records re-pointed at the new location
}

// SetCategory files a profile under category ("" returns it to the flat
// layout) and brings the tree along: the profile's key directory is renamed
// into place when it is still at the old location, and inventory records are
// re-pointed. When the directory has already been moved by hand - the usual
// way a tree reaches this state - only the records change.
//
// It refuses when both locations exist, rather than choosing one: two key
// directories for one profile is a conflict for a person to resolve.
func (e *Editor) SetCategory(name, category string) (CategoryResult, error) {
	m, err := e.load()
	if err != nil {
		return CategoryResult{}, err
	}
	p, ok := m.Profiles[name]
	if !ok {
		return CategoryResult{}, fmt.Errorf("unknown profile: %q", name)
	}
	res := CategoryResult{From: m.ProfileRel(name)}
	oldDir := m.ProfileDir(e.p.SSHDir, name)
	oldIdent := m.IdentityFile(name, "")
	p.Category = category
	m.SetProfile(name, p)
	if err := m.Validate(); err != nil {
		return CategoryResult{}, err
	}
	res.To = m.ProfileRel(name)
	newDir := m.ProfileDir(e.p.SSHDir, name)
	newIdent := m.IdentityFile(name, "")
	if res.From == res.To {
		return res, nil
	}

	oldExists, newExists := isDir(oldDir), isDir(newDir)
	if oldExists && newExists {
		return CategoryResult{}, fmt.Errorf("both %s and %s exist - merge them by hand, then rerun",
			res.From, res.To)
	}
	if oldExists {
		if err := os.MkdirAll(filepath.Dir(newDir), perms.DirMode); err != nil {
			return CategoryResult{}, err
		}
		if err := os.Rename(oldDir, newDir); err != nil {
			return CategoryResult{}, err
		}
		res.Moved = true
	}
	undo := func() {
		if res.Moved {
			_ = os.Rename(newDir, oldDir)
		}
	}

	inv, err := inventory.Load(e.p.Inventory())
	if err != nil {
		undo()
		return CategoryResult{}, err
	}
	for fp, rec := range inv.Keys {
		if rec.Profile == name && strings.HasPrefix(rec.Path, oldIdent) {
			rec.Path = newIdent + strings.TrimPrefix(rec.Path, oldIdent)
			inv.Keys[fp] = rec
			res.RecordsUpdated++
		}
	}
	if err := m.Save(e.p.Manifest()); err != nil {
		undo()
		return CategoryResult{}, err
	}
	if res.RecordsUpdated > 0 {
		if err := inv.Save(e.p.Inventory()); err != nil {
			return res, fmt.Errorf("manifest updated but the inventory was not: %w", err)
		}
	}
	log.Audit(e.p.AuditLog(), "profile.category",
		log.Field{Key: "profile", Value: name}, log.Field{Key: "category", Value: category},
		log.Field{Key: "moved", Value: res.Moved})
	return res, nil
}

func isDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}

// DeleteProfile removes a profile, revoking/pruning its hosts' keys.
func (e *Editor) DeleteProfile(name string, revoke bool) (DeleteResult, error) {
	m, err := e.load()
	if err != nil {
		return DeleteResult{}, err
	}
	if _, ok := m.Profiles[name]; !ok {
		return DeleteResult{}, fmt.Errorf("unknown profile: %q", name)
	}
	inv, err := inventory.Load(e.p.Inventory())
	if err != nil {
		return DeleteResult{}, err
	}
	res := DeleteResult{Removed: "profile " + name}
	// Every key the profile owns, not just the ones its hosts resolve to: a key
	// the profile declares without a host has an inventory record too, and
	// leaving it behind would point tracking at a profile that no longer exists.
	refs, err := m.KeyRefs()
	if err != nil {
		return DeleteResult{}, err
	}
	affected := map[string]bool{}
	for _, ref := range refs {
		if ref.Profile == name {
			affected[m.IdentityFile(ref.Profile, ref.KeyName)] = true
		}
	}
	for _, host := range m.Profiles[name].Hosts {
		revokeHost(e, m, inv, name, host, revoke, &res)
	}
	m.DeleteProfile(name)
	if err := pruneIdents(e, m, inv, affected, &res); err != nil {
		return DeleteResult{}, err
	}
	if err := e.save(m); err != nil {
		return DeleteResult{}, err
	}
	if err := inv.Save(e.p.Inventory()); err != nil {
		return DeleteResult{}, err
	}
	log.Audit(e.p.AuditLog(), "profile.delete", log.Field{Key: "profile", Value: name}, log.Field{Key: "revoke", Value: revoke})
	return res, nil
}

// --- keys ------------------------------------------------------------------

// AddKey declares a key on a profile and, when hostAlias is set, points that
// host at it. Type and rotateAfterDays are optional overrides of the manifest
// defaults. It only edits the manifest - minting the key file is the caller's
// next step, so a failed edit never leaves a key on disk nothing refers to.
func (e *Editor) AddKey(profile, name string, keyType *string, rotateAfterDays *int, hostAlias string) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	p, ok := m.Profiles[profile]
	if !ok {
		return fmt.Errorf("unknown profile: %q", profile)
	}
	for _, k := range p.Keys {
		if k.Name == name {
			return fmt.Errorf("profile %q already declares key %q", profile, name)
		}
	}
	if hostAlias != "" {
		// In a shared profile every host uses the profile's key_name, so wiring
		// one host to a different key would silently do nothing.
		if p.KeyScope == "shared" {
			return fmt.Errorf("profile %q is shared - every host uses its key_name; "+
				"use `authama ssh profile edit %s --key-name %s` to switch the whole profile",
				profile, profile, name)
		}
		idx, host, err := findHost(m, profile, hostAlias)
		if err != nil {
			return err
		}
		host.KeyName = &name
		p.Hosts[idx] = host
	}
	p.Keys = append(p.Keys, manifest.KeySpec{Name: name, Type: keyType, RotateAfterDays: rotateAfterDays})
	m.SetProfile(profile, p)
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "key.add",
		log.Field{Key: "profile", Value: profile},
		log.Field{Key: "key", Value: name},
		log.Field{Key: "host", Value: hostAlias})
	return nil
}

// DeleteKey removes a key's declaration from its profile and drops its inventory
// record. It refuses while any host still resolves to the key: deleting it then
// would leave a Host block pointing at an IdentityFile that no longer exists,
// which ssh reports as a bare permission denial. Key files on disk are the
// caller's to remove (see the lifecycle service) so an accidental delete costs
// nothing but a manifest edit.
func (e *Editor) DeleteKey(ref manifest.KeyRef, revoke bool) (DeleteResult, error) {
	m, err := e.load()
	if err != nil {
		return DeleteResult{}, err
	}
	p, ok := m.Profiles[ref.Profile]
	if !ok {
		return DeleteResult{}, fmt.Errorf("unknown profile: %q", ref.Profile)
	}
	hosts, err := m.HostsForKey(ref)
	if err != nil {
		return DeleteResult{}, err
	}
	if len(hosts) > 0 {
		aliases := make([]string, 0, len(hosts))
		for _, h := range hosts {
			aliases = append(aliases, h.Alias)
		}
		return DeleteResult{}, fmt.Errorf("key %s is still used by %d host(s): %s - "+
			"point them at another key (`authama ssh host edit <alias> --key-name ...`) or "+
			"delete them first", ref, len(hosts), strings.Join(aliases, ", "))
	}
	kept := p.Keys[:0:0]
	found := false
	for _, k := range p.Keys {
		if k.Name == ref.KeyName {
			found = true
			continue
		}
		kept = append(kept, k)
	}
	if !found {
		return DeleteResult{}, fmt.Errorf("profile %q declares no key %q", ref.Profile, ref.KeyName)
	}
	p.Keys = kept
	m.SetProfile(ref.Profile, p)

	inv, err := inventory.Load(e.p.Inventory())
	if err != nil {
		return DeleteResult{}, err
	}
	res := DeleteResult{Removed: "key " + ref.String()}
	ident := m.IdentityFile(ref.Profile, ref.KeyName)
	for fp, rec := range inv.Keys {
		if rec.Path != ident {
			continue
		}
		if revoke {
			// The key is wired to no host now, but a deployment names the
			// host it went to, and that host may still be declared.
			pub := m.KeyPath(e.p.SSHDir, ref) + ".pub"
			for _, d := range rec.Deployments {
				if h, ok := hostByAlias(m, d.Target); ok && removeFromTarget(e, h, pub) {
					res.Revoked = append(res.Revoked, d.Target)
				} else {
					res.NotRevoked = append(res.NotRevoked, d.Target)
				}
			}
		}
		res.PrunedKeys = append(res.PrunedKeys, basename(rec.Path))
		delete(inv.Keys, fp)
	}
	if err := e.save(m); err != nil {
		return DeleteResult{}, err
	}
	if err := inv.Save(e.p.Inventory()); err != nil {
		return DeleteResult{}, err
	}
	log.Audit(e.p.AuditLog(), "key.delete",
		log.Field{Key: "profile", Value: ref.Profile},
		log.Field{Key: "key", Value: ref.KeyName},
		log.Field{Key: "revoke", Value: revoke})
	return res, nil
}

// --- hosts -----------------------------------------------------------------

// HostFields are the optional attributes for add/edit host (nil = unset/keep).
type HostFields struct {
	Hostname *string
	User     *string
	Port     *int
	Provider *string
	TokenEnv *string
	KeyName  *string
	// Tags are the tags a new host starts with (AddHost only).
	Tags []string
	// SetTags replaces an existing host's tags with this list (de-duplicated); an
	// empty list clears them. nil leaves them unchanged.
	SetTags *[]string
	// Untag removes these tags after any SetTags; a tag the host lacks is ignored.
	Untag []string
	// VM marks the host as a local VM whose address the hypervisor supplies at connect time.
	VM *manifest.VMSpec
	// PortSet says Port was asked for, not a flag's default (UpsertHost).
	PortSet bool
	// AddAliases and RemoveAliases change the host's extra names.
	AddAliases, RemoveAliases []string
	// RouteFields are the proxy, options and comments (see RouteFields).
	RouteFields
}

// AddHost adds a host to a profile.
func (e *Editor) AddHost(profile, alias string, f HostFields) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	if err := addHostTo(m, profile, alias, f); err != nil {
		return err
	}
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "host.add", log.Field{Key: "profile", Value: profile}, log.Field{Key: "alias", Value: alias})
	return nil
}

// addHostTo is AddHost's in-memory half, shared with ApplyHosts so a batch
// adds hosts exactly the way `host add` does.
func addHostTo(m *manifest.Manifest, profile, alias string, f HostFields) error {
	if _, ok := m.Profiles[profile]; !ok {
		return fmt.Errorf("unknown profile: %q", profile)
	}
	for _, h := range m.Profiles[profile].Hosts {
		if h.Alias == alias {
			return fmt.Errorf("host %q already exists in %q", alias, profile)
		}
	}
	// A server whose alias breaks the naming rules is refused when they say
	// error; warn is the caller's to print (manifest.NamingViolation). A VM
	// host is a devbox, not a server, and is not held to them.
	if f.VM == nil && manifest.ProfileNamingRules(m, profile).Enforce == naming.EnforceError {
		if v := manifest.NamingViolation(m, profile, alias); v != "" {
			return fmt.Errorf("naming: %s (see `authama ssh naming show`, or let `host add --env --role` name it)", v)
		}
	}
	port := 22
	if f.Port != nil {
		port = *f.Port
	}
	host := manifest.Host{
		Alias: alias, Hostname: deref(f.Hostname), User: deref(f.User), Port: port,
		Provider: f.Provider, TokenEnv: f.TokenEnv, KeyName: f.KeyName, Tags: f.Tags,
		VM: f.VM,
	}
	if err := applyAliases(&host, f.AddAliases, f.RemoveAliases); err != nil {
		return err
	}
	if err := applyRoute(&host, f.RouteFields); err != nil {
		return err
	}
	p := m.Profiles[profile]
	p.Hosts = append(p.Hosts, host)
	m.SetProfile(profile, p)
	return nil
}

// EditHost updates a host's fields (only the non-nil ones).
func (e *Editor) EditHost(profile, alias string, f HostFields) error {
	m, err := e.load()
	if err != nil {
		return err
	}
	if err := editHostIn(m, profile, alias, f); err != nil {
		return err
	}
	if err := e.save(m); err != nil {
		return err
	}
	log.Audit(e.p.AuditLog(), "host.edit", log.Field{Key: "profile", Value: profile}, log.Field{Key: "alias", Value: alias})
	return nil
}

// editHostIn is EditHost's in-memory half, shared with ApplyHosts. Tags change
// only through SetTags and Untag; Tags itself is for AddHost.
func editHostIn(m *manifest.Manifest, profile, alias string, f HostFields) error {
	idx, host, err := findHost(m, profile, alias)
	if err != nil {
		return err
	}
	if f.Hostname != nil {
		host.Hostname = *f.Hostname
	}
	if f.User != nil {
		host.User = *f.User
	}
	if f.Port != nil {
		host.Port = *f.Port
	}
	if f.Provider != nil {
		host.Provider = f.Provider
	}
	if f.TokenEnv != nil {
		host.TokenEnv = f.TokenEnv
	}
	if f.KeyName != nil {
		host.KeyName = f.KeyName
	}
	if err := applyAliases(&host, f.AddAliases, f.RemoveAliases); err != nil {
		return err
	}
	if err := applyRoute(&host, f.RouteFields); err != nil {
		return err
	}
	if f.VM != nil {
		vm := *f.VM
		host.VM = &vm
	}
	if f.SetTags != nil {
		host.Tags = nil
		for _, t := range *f.SetTags {
			if t != "" && !containsStr(host.Tags, t) {
				host.Tags = append(host.Tags, t)
			}
		}
	}
	if len(f.Untag) > 0 {
		kept := host.Tags[:0:0]
		for _, t := range host.Tags {
			if !containsStr(f.Untag, t) {
				kept = append(kept, t)
			}
		}
		host.Tags = kept
	}
	p := m.Profiles[profile]
	p.Hosts[idx] = host
	m.SetProfile(profile, p)
	return nil
}

// DeleteHost removes a host, revoking/pruning its key.
func (e *Editor) DeleteHost(profile, alias string, revoke bool) (DeleteResult, error) {
	m, err := e.load()
	if err != nil {
		return DeleteResult{}, err
	}
	idx, host, err := findHost(m, profile, alias)
	if err != nil {
		return DeleteResult{}, err
	}
	inv, err := inventory.Load(e.p.Inventory())
	if err != nil {
		return DeleteResult{}, err
	}
	res := DeleteResult{Removed: fmt.Sprintf("host %s (profile %s)", alias, profile)}
	kn, err := m.ResolvedKeyName(profile, host)
	if err != nil {
		return DeleteResult{}, err
	}
	affected := map[string]bool{m.IdentityFile(profile, kn): true}
	revokeHost(e, m, inv, profile, host, revoke, &res)
	p := m.Profiles[profile]
	p.Hosts = append(p.Hosts[:idx], p.Hosts[idx+1:]...)
	m.SetProfile(profile, p)
	if err := pruneIdents(e, m, inv, affected, &res); err != nil {
		return DeleteResult{}, err
	}
	if err := e.save(m); err != nil {
		return DeleteResult{}, err
	}
	if err := inv.Save(e.p.Inventory()); err != nil {
		return DeleteResult{}, err
	}
	log.Audit(e.p.AuditLog(), "host.delete", log.Field{Key: "profile", Value: profile}, log.Field{Key: "alias", Value: alias}, log.Field{Key: "revoke", Value: revoke})
	return res, nil
}

// --- helpers ---------------------------------------------------------------

func findHost(m *manifest.Manifest, profile, alias string) (int, manifest.Host, error) {
	if _, ok := m.Profiles[profile]; !ok {
		return 0, manifest.Host{}, fmt.Errorf("unknown profile: %q", profile)
	}
	for i, h := range m.Profiles[profile].Hosts {
		if h.Alias == alias {
			return i, h, nil
		}
	}
	return 0, manifest.Host{}, fmt.Errorf("unknown host %q in profile %q", alias, profile)
}

// revokeHost drops this host's deployment entry from the inventory record and,
// under revoke, asks the host's provider to remove the key from the target
// first. The record itself is pruned later by pruneIdents.
func revokeHost(e *Editor, m *manifest.Manifest, inv *inventory.Inventory, profile string, host manifest.Host, revoke bool, res *DeleteResult) {
	kn, err := m.ResolvedKeyName(profile, host)
	if err != nil {
		return
	}
	ident := m.IdentityFile(profile, kn)
	for fp, rec := range inv.Keys {
		if rec.Path != ident {
			continue
		}
		hasDep := false
		for _, d := range rec.Deployments {
			if d.Target == host.Alias {
				hasDep = true
				break
			}
		}
		if revoke && hasDep {
			if removeFromTarget(e, host, m.KeyPath(e.p.SSHDir, manifest.KeyRef{Profile: profile, KeyName: kn})+".pub") {
				res.Revoked = append(res.Revoked, host.Alias)
			} else {
				res.NotRevoked = append(res.NotRevoked, host.Alias)
			}
		}
		kept := rec.Deployments[:0:0]
		for _, d := range rec.Deployments {
			if d.Target != host.Alias {
				kept = append(kept, d)
			}
		}
		rec.Deployments = kept
		inv.Keys[fp] = rec
	}
}

// removeFromTarget asks host's provider to remove the public key at pubPath
// from the target, as rotation does for a key it replaces: GitHub and GitLab
// through their CLIs, a cloud API by its delete path, a server by editing its
// authorized_keys. It is best-effort and reports false when the provider
// cannot remove keys, the call fails, or there is no public key to match.
func removeFromTarget(e *Editor, host manifest.Host, path string) bool {
	text, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	t := providers.Target{
		Alias: host.Alias, Hostname: host.Hostname, User: host.User, Port: host.Port,
		PubkeyPath: path, PubkeyText: strings.TrimSpace(string(text)), TokenEnv: deref(host.TokenEnv),
		KnownHosts: filepath.Join(e.p.SSHDir, "known_hosts"), Unattended: e.unattended,
	}
	if m, err := e.load(); err == nil {
		t.ConfigFile = renderer.RouteConfig(m, e.p.SSHDir, e.p.StateDir(), platform.EmitUseKeychain(), false)
	}
	return providers.Resolve(deref(host.Provider), e.p.Providers()).Remove(t)
}

// hostByAlias finds a declared host by its alias, in any profile.
func hostByAlias(m *manifest.Manifest, alias string) (manifest.Host, bool) {
	for _, name := range m.ProfileNames() {
		for _, h := range m.Profiles[name].Hosts {
			if h.Alias == alias {
				return h, true
			}
		}
	}
	return manifest.Host{}, false
}

// pruneIdents drops inventory records for the affected key paths that nothing in
// the surviving manifest owns any more.
//
// "Owns", not "has a host for". A profile can declare a key no host references,
// and that key still has files on disk and a record tracking its expiry and
// deployments. Deriving the surviving set from hosts alone silently dropped the
// record of a key that had merely become unwired - deleting the last host using
// a declared key left the key itself in place with nothing tracking it, which
// expiry and rotation then could not see.
//
// Failing to compute the surviving set is not a licence to prune - it means we
// cannot prove a record is unused - so the error is returned rather than
// swallowed per host as it used to be.
func pruneIdents(e *Editor, m *manifest.Manifest, inv *inventory.Inventory, affected map[string]bool, res *DeleteResult) error {
	refs, err := m.KeyRefs()
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, ref := range refs {
		used[m.IdentityFile(ref.Profile, ref.KeyName)] = true
	}
	for fp, rec := range inv.Keys {
		if affected[rec.Path] && !used[rec.Path] {
			res.PrunedKeys = append(res.PrunedKeys, basename(rec.Path))
			delete(inv.Keys, fp)
		}
	}
	// The inventory is a map, so iteration order is randomized; sort so the same
	// deletion always reports the same list.
	sort.Strings(res.PrunedKeys)
	return nil
}

// basename is the last segment of an identity path. Inventory paths are always
// written in the "~/.ssh/..." forward-slash form, but a caller could hand this a
// native path, so both separators are honoured rather than only the one that
// happens to be right on this machine.
func basename(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

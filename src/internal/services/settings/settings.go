// Package settings reads the user's two settings files - <config home>/.env and
// <config home>/authama.json - into the process environment at start-up.
//
// Every setting authama has is an AUTHAMA_* environment variable (see
// envnames). The files are two more ways to supply them, and the order is:
//
//	command-line flags > the real environment > .env > authama.json > defaults
//
// That order is kept by construction: a file only ever sets a variable the
// environment does not already have (under either its current or legacy
// name), .env is applied before authama.json, and flags are read by each
// command ahead of the variable. The tool's own state - the history database,
// logs, snapshots, bundles, the lock - is not configuration and lives apart,
// in the state home (see paths).
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sangehq/authama/src/internal/core/recency"
	"github.com/sangehq/authama/src/internal/services/feed"
	"github.com/sangehq/authama/src/internal/util/envnames"
)

// SchemaURL is where the published JSON Schema for authama.json lives.
const SchemaURL = "https://raw.githubusercontent.com/sangehq/authama/main/docs/schema/authama.schema.json"

// Version is the authama.json format version this build reads.
const Version = 1

// Kind is a setting's value type.
type Kind string

const (
	KindString Kind = "string"
	KindPath   Kind = "path"
	KindInt    Kind = "integer"
	KindBool   Kind = "boolean"
	KindEnum   Kind = "enum"
	// KindList is a comma-separated list, each item one of Enum.
	KindList Kind = "list"
)

// Spec is one user setting: its place in authama.json and the variable it
// supplies.
type Spec struct {
	Section, Name string
	Env           string
	Kind          Kind
	Enum          []string
	Min           int
	Default       string
	Doc           string
	// Check, when set, is a string setting's own rule, applied wherever
	// the value is checked (settings set, settings validate, Parse).
	Check func(string) error
}

// Key is the dotted authama.json path, e.g. "backup.age_recipient".
func (s Spec) Key() string { return s.Section + "." + s.Name }

// Specs is every setting authama.json can hold, in documentation order. The
// published schema is generated from it (TestSchemaIsCurrent).
var Specs = []Spec{
	{Section: "paths", Name: "state_dir", Env: envnames.StateDir, Kind: KindPath,
		Default: "$XDG_STATE_HOME/authama or ~/.local/state/authama",
		Doc:     "Where authama keeps its own state: the history database and audit log, snapshots, bundles, the lock and caches."},
	{Section: "paths", Name: "age_identity_file", Env: envnames.AgeIdentityFile, Kind: KindPath,
		Doc: "The age identity (private key) `ssh restore` decrypts bundles with."},
	{Section: "paths", Name: "tokens_config", Env: envnames.TokensConfig, Kind: KindPath,
		Default: "./authama-tokens.json, else <config home>/tokens.json",
		Doc:     "The token config: which environment variables build which registry credential."},
	{Section: "paths", Name: "tokens_catalog", Env: envnames.TokensCatalog, Kind: KindPath,
		Default: "the built-in catalog",
		Doc:     "A catalog.json to use instead of the built-in token services and providers."},
	{Section: "backup", Name: "age_recipient", Env: envnames.AgeRecipient, Kind: KindString,
		Doc: "The age recipient (public key) bundles are encrypted to. Required for `ssh bundle` and the backups destructive commands take first."},
	{Section: "backup", Name: "snapshot_retain", Env: envnames.SnapshotRetain, Kind: KindInt, Min: 1, Default: "10",
		Doc: "How many ~/.ssh snapshots to keep."},
	{Section: "backup", Name: "old_key_max_age_days", Env: envnames.OldKeyMaxAgeDays, Kind: KindInt, Min: 0, Default: "90",
		Doc: "Days an archived predecessor key may stay before doctor flags it; 0 turns the check off."},
	{Section: "ssh", Name: "auto_pin", Env: envnames.AutoPin, Kind: KindBool, Default: "true",
		Doc: "Pin a new host's key on first use (trust on first use) when a profile is minted."},
	{Section: "ssh", Name: "deploy_route", Env: envnames.DeployRoute, Kind: KindEnum, Enum: []string{"alias", "direct"}, Default: "alias",
		Doc: "How deploy, verify, rotate and remove reach a server: alias runs ssh with the host's alias against a flat copy of the managed config (-F), so its ProxyJump, ProxyCommand, cloudflared or VM route applies; direct connects to the manifest's hostname, user and port, as before. `--direct` on deploy and rotate picks direct for one run."},
	{Section: "export", Name: "save_to", Env: envnames.ExportSaveTo, Kind: KindEnum, Enum: []string{"user", "manifest"}, Default: "user",
		Doc: "Where a saved export selection goes: user keeps it in this account's state (private to you), manifest in the manifest's defaults.export, so it travels with the manifest. Both are read; on a name in both, yours wins."},
	{Section: "git", Name: "mode", Env: envnames.GitMode, Kind: KindEnum, Enum: []string{"profile", "ssh", "https"},
		Default: "the manifest's defaults.git.mode, else profile",
		Doc:     "How `ssh git` rewrites remotes."},
	{Section: "tokens", Name: "docker_creds_store", Env: envnames.DockerCredsStore, Kind: KindEnum, Enum: []string{"login", "refuse"},
		Default: "ask at a terminal, else refuse",
		Doc:     "What to do with registries Docker keeps in a credential store: store them with `docker login` or refuse and warn."},
	{Section: "tokens", Name: "vendor_presets", Env: envnames.TokensVendorPresets, Kind: KindBool, Default: "true",
		Doc: "Let `token set --service <vendor>` (scramble-pro, laravel-nova, laravel-spark, magento, unlock-sh; see `token providers`) fill in the vendor's host and ask for the values by the vendor's names, such as account email and license key. Off: those services need --server and --username like any other."},
	{Section: "tokens", Name: "composer_repository", Env: envnames.TokensComposerRepository, Kind: KindEnum, Enum: []string{"print", "off"}, Default: "print",
		Doc: "After `token set` or `token paste` saves a vendor's credential, print the composer.json repositories entry the vendor needs (print) or nothing (off). `token composer-repo` adds the entry to a project either way."},
	{Section: "tokens", Name: "paste", Env: envnames.TokensPaste, Kind: KindBool, Default: "true",
		Doc: "Let `token paste` read a vendor's pasted auth.json or install instructions and save the http-basic credential it names, asking only for what the paste leaves out. Off: `token paste` refuses."},
	{Section: "history", Name: "enabled", Env: envnames.History, Kind: KindBool, Default: "true",
		Doc: "Record every change in the history database (`authama history`)."},
	{Section: "history", Name: "permanent", Env: envnames.HistoryPermanent, Kind: KindBool, Default: "false",
		Doc: "Keep the history for good: `history reset` and the web UI's Start the history again refuse, so the record of every change cannot be set aside."},
	{Section: "keys", Name: "new_window_days", Env: envnames.KeysNewWindowDays, Kind: KindInt, Min: 0, Default: "7",
		Doc: "Days a key stays labelled new after one of keys.new_events, in `ssh key list` and the web UI; 0 turns the label off. `authama ssh key ack` clears it sooner."},
	{Section: "keys", Name: "new_events", Env: envnames.KeysNewEvents, Kind: KindList, Enum: recency.Eligible,
		Default: "created,added,rotated,deployed",
		Doc:     "Which events make a key new, comma-separated: created (minted), added (minted, adopted or imported), rotated (the successor a rotation minted), deployed (installed on a target) and restored (brought back by a rollback)."},
	{Section: "keys", Name: "new_until", Env: envnames.KeysNewUntil, Kind: KindEnum, Enum: recency.Untils, Default: "window",
		Doc: "How long a key stays new: window ends the label after keys.new_window_days, or sooner on `authama ssh key ack`; acknowledged keeps it until `authama ssh key ack`, however long that takes. keys.new_window_days 0 turns the label off under either."},
	{Section: "keys", Name: "age_pills", Env: envnames.KeysAgePills, Kind: KindString, Default: "0.5,1.0", Check: checkPills,
		Doc: "When a key's age turns its pill ageing (warn) and old (bad): two fractions of the key's rotate_after_days, warn then bad, comma-separated, each above 0 and at most 10. Expiry (due soon, overdue), a revocation or a retirement still win over age."},
	{Section: "notifications", Name: "desktop", Env: envnames.Notifications, Kind: KindBool, Default: "true",
		Doc: "Show desktop notifications for keys due for rotation and dangling keys."},
	{Section: "vm", Name: "hypervisors", Env: envnames.VMHypervisors, Kind: KindString,
		Default: "every built-in driver and every custom one in the hypervisors section",
		Doc:     "The hypervisors you have and use, comma-separated (e.g. \"parallels,vmpal\"). `ssh vm list`, `ssh vm sync`, doctor and the web UI query only these; a VM host on another hypervisor is reported, never changed."},
	{Section: "vm", Name: "multiplex", Env: envnames.VMMultiplex, Kind: KindBool, Default: "true",
		Doc: "Share one SSH connection per VM host (ControlMaster, kept 10 minutes), so a run of docker or ssh commands asks the hypervisor for the address once. Not on Windows, whose OpenSSH has no ControlMaster."},
	{Section: "vm", Name: "prune_gone", Env: envnames.VMPruneGone, Kind: KindBool, Default: "true",
		Doc: "Let `ssh vm sync` remove the host entry (never its key files) and Docker context of a VM its hypervisor no longer has. Off: sync only reports it."},
	{Section: "vm", Name: "repin_changed", Env: envnames.VMRepin, Kind: KindBool, Default: "false",
		Doc: "Let `ssh vm sync` replace a VM host's known_hosts pin when the guest's host key changed (a rebuilt VM), as `--repin` does. Off: sync reports it."},
	{Section: "api", Name: "enabled", Env: envnames.API, Kind: KindBool, Default: "false",
		Doc: "Serve the read API at /api/v1/ on `serve`, for programs holding an API token (`authama api token create`). It reads only: profiles, keys, hosts, which tokens are set (never a secret), the history, the event feed and doctor. Off: /api/v1/ is not served."},
	{Section: "events", Name: "source", Env: envnames.EventsSource, Kind: KindEnum, Enum: feed.Sources, Default: feed.SourceSangeSh,
		Doc: "The base of each event's source, the URL naming this install by a random id in the event feed, webhooks, the read API and MCP: sange.sh gives https://sange.sh/authama/install/<id>, simtabi.com gives https://simtabi.com/sange/authama/install/<id>. The id is the same under both. A receiver keyed on source sees a change."},
	{Section: "webhooks", Name: "enabled", Env: envnames.Webhooks, Kind: KindBool, Default: "false",
		Doc: "Have `serve` send each new event (a change finished, a watched file changed) to the endpoints added with `authama webhook add`, signed as Standard Webhooks do. Off: nothing is sent; `authama webhook deliver` still sends by hand."},
	{Section: "webhooks", Name: "allow_private", Env: envnames.WebhooksAllowPrivate, Kind: KindBool, Default: "false",
		Doc: "Let an endpoint be on this machine or a private network (loopback, 10/8, 172.16/12, 192.168/16, link-local), and use plain http on loopback. Off: only https to public addresses, so a webhook cannot be aimed at services behind your firewall."},
	{Section: "webhooks", Name: "include_details", Env: envnames.WebhooksIncludeDetails, Kind: KindBool, Default: "false",
		Doc: "Put an operation's error text and subjects (the hosts, keys and profiles it touched) in webhook payloads. Off: a webhook says which command ran and whether it failed, never why or on what, since an error can name hosts, addresses, users and remote output; the read API and MCP still show both."},
	{Section: "mcp", Name: "enabled", Env: envnames.MCP, Kind: KindBool, Default: "false",
		Doc: "Let `authama mcp` serve the Model Context Protocol over stdio, for an AI client that starts it. Its tools read only, as the API does. Off: `authama mcp` refuses to start."},
	{Section: "web", Name: "addr", Env: envnames.WebAddr, Kind: KindString, Default: "127.0.0.1",
		Doc: "The address `serve` listens on. A non-loopback address still needs --allow-remote."},
	{Section: "web", Name: "port", Env: envnames.WebPort, Kind: KindInt, Min: 1, Default: "7822",
		Doc: "The port `serve` listens on first. When it is taken a port the OS picks is used, as with the default; only --port makes a taken port an error."},
	{Section: "web", Name: "base_path", Env: envnames.WebBasePath, Kind: KindString, Default: "/",
		Doc: "A path the web UI is served under, such as /authama, so it can sit behind a reverse proxy beside other sites. Every link, form and redirect carries it."},
	{Section: "web", Name: "menu_export", Env: envnames.WebMenuExport, Kind: KindBool, Default: "true",
		Doc: "Show Export in the web UI's menu: every list in any format, filtered and with the columns you choose. Off hides the menu item; the page and each list's download stay."},
	{Section: "web", Name: "remember_days", Env: envnames.WebRememberDays, Kind: KindInt, Min: 0, Default: "30",
		Doc: "How many days a browser that signed in with a link from `authama` is remembered after it was last used, so opening the web UI's address signs it in again with no new link. 0 remembers none. Remembered browsers are listed, and forgotten, on the Settings page and by `authama serve browsers`; changes still ask for the owner PIN."},
	{Section: "display", Name: "timezone", Env: envnames.Timezone, Kind: KindString, Default: "", Check: CheckTimezone,
		Doc: "The IANA time zone times are shown in, by the CLI and the web UI (America/New_York, Europe/Berlin, UTC). Empty: this system's own zone. Times are stored in UTC either way. `authama settings timezone list` names every zone; --tz overrides it for one command."},
	{Section: "log", Name: "level", Env: envnames.LogLevel, Kind: KindEnum, Enum: []string{"debug", "info", "warn", "error"}, Default: "info",
		Doc: "The least level authama.log records: debug adds every web request and more detail; info records commands, changes, jobs, watcher events and sign-ins; warn and error record only what went wrong. Secrets are never logged at any level."},
	{Section: "log", Name: "retention_days", Env: envnames.LogRetentionDays, Kind: KindInt, Min: 1, Default: "14",
		Doc: "How many days rotated logs are kept before they are removed. `authama logs` and the Logs page read them."},
	{Section: "log", Name: "max_size_mb", Env: envnames.LogMaxSizeMB, Kind: KindInt, Min: 1, Default: "5",
		Doc: "The size in MB at which authama.log is rotated: it is renamed with the time and a new one begun."},
	{Section: "web", Name: "auto_restart", Env: envnames.WebAutoRestart, Kind: KindBool, Default: "true",
		Doc: "Restart `serve` by itself when its binary is rebuilt or reinstalled (make install), on the same address with the same sign-in, and reload every open page into the new build; a page with unsaved input offers Reload instead. Off: a page says it is from an older build and offers Restart now."},
}

// Find returns the spec for a dotted key.
func Find(key string) (Spec, bool) {
	for _, s := range Specs {
		if s.Key() == key {
			return s, true
		}
	}
	return Spec{}, false
}

// File is a parsed authama.json: the dotted key of each setting it sets,
// with the value as the environment variable will carry it.
type File struct {
	Path   string
	Values map[string]string
	// VM holds the structured "hypervisors" and "devboxes" sections, which
	// have no environment variable.
	VM VMConfig
}

// ValidationError lists every problem found in an authama.json.
type ValidationError struct {
	Path     string
	Problems []string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("%s is not valid:\n  %s\n(run `authama settings validate` after fixing it; "+
		"the schema is at %s)", e.Path, strings.Join(e.Problems, "\n  "), SchemaURL)
}

// LoadFile reads and validates authama.json. A missing file is (nil, nil).
func LoadFile(path string) (*File, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return Parse(path, b)
}

// Parse validates authama.json content.
func Parse(path string, b []byte) (*File, error) {
	bad := &ValidationError{Path: path}
	var top map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&top); err != nil {
		bad.Problems = append(bad.Problems, "not a JSON object: "+err.Error())
		return nil, bad
	}
	if dec.More() {
		bad.Problems = append(bad.Problems, "extra content after the JSON object")
	}
	f := &File{Path: path, Values: map[string]string{}}
	sections := map[string]bool{}
	for _, s := range Specs {
		sections[s.Section] = true
	}
	if raw, ok := top["version"]; ok {
		var v json.Number
		if err := json.Unmarshal(raw, &v); err != nil || v.String() != strconv.Itoa(Version) {
			bad.Problems = append(bad.Problems, fmt.Sprintf("version: this build reads version %d, got %s", Version, string(raw)))
		}
	}
	for _, name := range sortedKeys(top) {
		if name == "$schema" || name == "version" {
			continue
		}
		if structured[name] {
			bad.Problems = append(bad.Problems, parseStructured(f, name, top[name])...)
			continue
		}
		if !sections[name] {
			bad.Problems = append(bad.Problems, fmt.Sprintf("%s: unknown section (known: %s)", name, strings.Join(sectionNames(), ", ")))
			continue
		}
		var sec map[string]json.RawMessage
		d := json.NewDecoder(bytes.NewReader(top[name]))
		d.UseNumber()
		if err := d.Decode(&sec); err != nil || sec == nil {
			bad.Problems = append(bad.Problems, name+": must be an object")
			continue
		}
		for _, key := range sortedKeys(sec) {
			spec, ok := Find(name + "." + key)
			if !ok {
				bad.Problems = append(bad.Problems, fmt.Sprintf("%s.%s: unknown setting (known in %s: %s)", name, key, name, strings.Join(namesIn(name), ", ")))
				continue
			}
			v, err := spec.convert(sec[key])
			if err != nil {
				bad.Problems = append(bad.Problems, spec.Key()+": "+err.Error())
				continue
			}
			f.Values[spec.Key()] = v
		}
	}
	bad.Problems = append(bad.Problems, f.VM.crossCheck()...)
	if len(bad.Problems) > 0 {
		return nil, bad
	}
	return f, nil
}

// convert checks a JSON value against the spec and renders it as the
// environment variable's value. null is refused: leave the key out instead.
func (s Spec) convert(raw json.RawMessage) (string, error) {
	switch s.Kind {
	case KindString, KindPath, KindEnum:
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return "", fmt.Errorf("must be a string, got %s", string(raw))
		}
		if strings.TrimSpace(v) == "" {
			return "", errors.New("must not be empty (leave the key out to use the default)")
		}
		if s.Kind == KindEnum && !contains(s.Enum, v) {
			return "", fmt.Errorf("must be one of %s, got %q", strings.Join(s.Enum, ", "), v)
		}
		if s.Check != nil {
			if err := s.Check(v); err != nil {
				return "", err
			}
		}
		return v, nil
	case KindList:
		var v string
		if err := json.Unmarshal(raw, &v); err != nil {
			return "", fmt.Errorf("must be a string, got %s", string(raw))
		}
		var items []string
		for _, it := range strings.Split(v, ",") {
			if it = strings.TrimSpace(it); it == "" {
				continue
			}
			if !contains(s.Enum, it) {
				return "", fmt.Errorf("each item must be one of %s, got %q", strings.Join(s.Enum, ", "), it)
			}
			items = append(items, it)
		}
		if len(items) == 0 {
			return "", fmt.Errorf("must name at least one of %s", strings.Join(s.Enum, ", "))
		}
		return strings.Join(items, ","), nil
	case KindInt:
		var n json.Number
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&n); err != nil {
			return "", fmt.Errorf("must be an integer, got %s", string(raw))
		}
		i, err := strconv.Atoi(n.String())
		if err != nil {
			return "", fmt.Errorf("must be an integer, got %s", string(raw))
		}
		if i < s.Min {
			return "", fmt.Errorf("must be >= %d, got %d", s.Min, i)
		}
		return strconv.Itoa(i), nil
	case KindBool:
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			return "", fmt.Errorf("must be true or false, got %s", string(raw))
		}
		if b {
			return "1", nil
		}
		return "0", nil
	}
	return "", fmt.Errorf("unsupported kind %s", s.Kind)
}

// ApplyResult is what applying authama.json did.
type ApplyResult struct {
	Set, Kept []string // variables
}

// Apply puts the file's values into the environment, never over a variable
// already set (by the environment or by .env), under either spelling. Paths
// starting with ~ are expanded.
func (f *File) Apply(env Env) ApplyResult {
	env = env.orOS()
	var res ApplyResult
	if f == nil {
		return res
	}
	for _, s := range Specs {
		v, ok := f.Values[s.Key()]
		if !ok {
			continue
		}
		if envnames.IsSet(env.Lookup, s.Env) {
			res.Kept = append(res.Kept, s.Env)
			continue
		}
		if s.Kind == KindPath {
			v = expandHome(v)
		}
		if env.Setenv(s.Env, v) == nil {
			res.Set = append(res.Set, s.Env)
			appliedFromFile.Store(s.Env, true)
		}
	}
	return res
}

// appliedFromFile holds, for this process, the variables Apply set from
// authama.json: their value is the file's, not one the environment gave.
var appliedFromFile sync.Map

// AppliedFromFile reports whether this process set name from authama.json
// (Apply), so a reader can tell the file's value from the environment's even
// when the two are equal.
func AppliedFromFile(name string) bool {
	_, ok := appliedFromFile.Load(name)
	return ok
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return h
			}
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

// Starter is the authama.json `settings init` writes: the schema reference
// and the version, nothing else, so every setting keeps its default until
// the user sets it.
func Starter() []byte {
	return []byte("{\n  \"$schema\": \"" + SchemaURL + "\",\n  \"version\": " + strconv.Itoa(Version) + "\n}\n")
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sectionNames() []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range Specs {
		if !seen[s.Section] {
			seen[s.Section] = true
			out = append(out, s.Section)
		}
	}
	return append(out, structuredNames...)
}

func scalarSectionNames() []string {
	var out []string
	for _, s := range sectionNames() {
		if !structured[s] {
			out = append(out, s)
		}
	}
	return out
}

func namesIn(section string) []string {
	var out []string
	for _, s := range Specs {
		if s.Section == section {
			out = append(out, s.Name)
		}
	}
	return out
}

// checkPills is keys.age_pills' rule: recency's own parser.
func checkPills(v string) error {
	_, _, err := recency.ParsePills(v)
	return err
}

// CheckTimezone accepts an IANA zone name, or empty for this system's zone.
func CheckTimezone(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if v == "Local" || strings.HasPrefix(v, "/") || strings.Contains(v, "..") {
		return fmt.Errorf("%q is not an IANA time zone name (America/New_York, UTC); leave it empty for this system's zone", v)
	}
	if _, err := time.LoadLocation(v); err != nil {
		return fmt.Errorf("%q is not an IANA time zone name (America/New_York, UTC); `authama settings timezone list` names them", v)
	}
	return nil
}

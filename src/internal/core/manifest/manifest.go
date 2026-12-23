// Package manifest is the authama manifest domain model. The manifest is
// the single source of truth;
// this package loads/validates it and exposes the per-host key resolution the
// renderer and reconciler depend on (per_service default, shared opt-in).
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode"

	"github.com/sangehq/authama/src/internal/core/key"
	"github.com/sangehq/authama/src/internal/util/fs"
	"github.com/sangehq/authama/src/internal/util/strictjson"
)

const (
	schemaVersion = 1
	sshToken      = "~/.ssh" // IdentityFile paths render in the ~ form
)

var controlChars = regexp.MustCompile(`[\x00-\x1f\x7f]`)

// optionKeyword is the shape of an ssh_config keyword. ssh splits a config line
// on the first run of whitespace or '=', so a key with either in it ("ProxyCommand ",
// "ProxyCommand=x") renders as a different keyword than the one the dangerous
// check below looked up. Holding every key to this shape first is what makes
// that lookup sound.
var optionKeyword = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*$`)

// configSyntaxChars mean something to ssh's config parser, so none may appear in
// an alias, hostname or user, which are rendered unquoted. A quote makes ssh
// refuse the whole file ("invalid quotes"), taking every host offline; '#'
// starts a comment, '!' negates a Host pattern, ',' and '=' separate lists and
// keywords.
const configSyntaxChars = `"'#!,=`

// sshHostRefused are the characters ssh refuses in a destination or HostName
// ("hostname contains invalid characters", OpenSSH valid_hostname), and
// sshUserRefused those it refuses in a user (valid_ruser), which keeps '$' and
// '\' for names like DOMAIN\user. A host carrying one can never connect, and
// `ssh -G` stops on it, so `config check` fails for every host.
const (
	sshHostRefused = "`$\\;&|<>(){}"
	sshUserRefused = "`;&|<>(){}"
)

// dangerousOptions run a command, load an object, pull in further config, or
// open a new block, and are never allowed in raw_options / global_options
// (ProxyJump is a host, allowed). XAuthLocation is the path of the xauth
// program ssh runs for X11 forwarding. Host and Match start a section: a raw
// "Host" key ended the managed block and applied every option after it to the
// hosts it named (review R-SEC-03).
var dangerousOptions = map[string]bool{
	"proxycommand": true, "localcommand": true, "permitlocalcommand": true,
	"remotecommand": true, "match": true, "include": true, "host": true,
	"knownhostscommand": true, "pkcs11provider": true, "securitykeyprovider": true,
	"xauthlocation": true,
}

// IsDangerousOption reports whether an SSH option key can execute commands / pull
// in config (dropped on import, rejected by validation). Case-insensitive.
func IsDangerousOption(key string) bool { return dangerousOptions[strings.ToLower(key)] }

var keyScopes = map[string]bool{"per_service": true, "shared": true}

// DefaultGlobalOptions are the canonical Host* defaults used by Starter.
var DefaultGlobalOptions = map[string]string{
	"AddKeysToAgent": "yes", "IgnoreUnknown": "UseKeychain", "UseKeychain": "yes",
	"IdentitiesOnly": "yes", "ServerAliveInterval": "60",
}

// OrderedOptions is an SSH-option map that preserves JSON key order (the renderer
// emits options in that order) and stringifies values the way v1 did.
type OrderedOptions struct {
	keys []string
	vals map[string]string
	// raw is how a value that was not a JSON string was spelled when read
	// (60, true). Written back while the value is unchanged, so saving the
	// manifest for another reason does not turn ServerAliveInterval 60 into "60".
	raw map[string]json.RawMessage
}

func (o *OrderedOptions) UnmarshalJSON(b []byte) error {
	o.keys = nil
	o.vals = map[string]string{}
	o.raw = map[string]json.RawMessage{}
	dec := json.NewDecoder(bytes.NewReader(b))
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if t == nil {
		return nil // null -> empty
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return fmt.Errorf("options must be a JSON object")
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		k := kt.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if _, seen := o.vals[k]; !seen {
			o.keys = append(o.keys, k)
		}
		o.vals[k] = stringifyJSON(raw)
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] != '"' {
			o.raw[k] = append(json.RawMessage(nil), t...)
		}
	}
	_, err = dec.Token() // consume '}'
	return err
}

// MarshalJSON emits the options in their preserved order.
func (o OrderedOptions) MarshalJSON() ([]byte, error) {
	if len(o.keys) == 0 {
		return []byte("{}"), nil
	}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, _ := json.Marshal(o.vals[k])
		if r, ok := o.raw[k]; ok && stringifyJSON(r) == o.vals[k] {
			vb = r
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// NewOrderedOptions builds an OrderedOptions from ordered key/value pairs (later
// duplicates overwrite the value but keep the first position).
func NewOrderedOptions(pairs [][2]string) OrderedOptions {
	o := OrderedOptions{vals: map[string]string{}}
	for _, p := range pairs {
		if _, seen := o.vals[p[0]]; !seen {
			o.keys = append(o.keys, p[0])
		}
		o.vals[p[0]] = p[1]
	}
	return o
}

// Len, Keys, and Get expose the options in order.
func (o OrderedOptions) Len() int            { return len(o.keys) }
func (o OrderedOptions) Keys() []string      { return o.keys }
func (o OrderedOptions) Get(k string) string { return o.vals[k] }

// Set gives key k the value v, in place when the key is there in any case
// (ssh keywords are case-insensitive), else at the end. Import uses it to keep
// a user's own Host * values for the options authama's Host * also sets.
func (o *OrderedOptions) Set(k, v string) {
	if o.vals == nil {
		o.vals = map[string]string{}
	}
	for _, have := range o.keys {
		if strings.EqualFold(have, k) {
			o.vals[have] = v
			return
		}
	}
	o.keys = append(o.keys, k)
	o.vals[k] = v
}

func stringifyJSON(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if len(s) >= 1 && s[0] == '"' {
		var str string
		_ = json.Unmarshal(raw, &str)
		return str
	}
	switch s {
	case "true":
		return "True" // the spelling v1 wrote for a true value
	case "false":
		return "False"
	case "null":
		return "None"
	}
	return s // number token, e.g. "60"
}

// Host is a single SSH host entry.
type Host struct {
	Alias       string         `json:"alias"`
	Hostname    string         `json:"hostname"`
	User        string         `json:"user"`
	Port        int            `json:"port"`
	Provider    *string        `json:"provider,omitempty"`
	TokenEnv    *string        `json:"token_env,omitempty"`
	KeyName     *string        `json:"key_name,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	RequiresVPN bool           `json:"requires_vpn"`
	VPNName     *string        `json:"vpn_name,omitempty"`
	VPNURL      *string        `json:"vpn_url,omitempty"`
	RawOptions  OrderedOptions `json:"raw_options,omitempty"`
	// VM marks a local VM whose address the hypervisor supplies at connect time.
	VM *VMSpec `json:"vm,omitempty"`
	// Proxy routes connections through a proxy command, e.g. Cloudflare Access.
	Proxy *ProxySpec `json:"proxy,omitempty"`
	// Aliases are more names for the same Host block (Host <alias> <aliases...>).
	Aliases []string `json:"aliases,omitempty"`
	// Section is a heading rendered as a comment above the host; hosts after
	// it with no section of their own sit under the same heading.
	Section string `json:"section,omitempty"`
	// Comment is rendered as a comment line inside the host's block.
	Comment string `json:"comment,omitempty"`
	// Variants are other routes to the same server (see Variant).
	Variants []Variant `json:"variants,omitempty"`
	// Services are reachability dependencies this host's primary route needs
	// (cloudflare-access, cloudflare-warp, …, or a defaults.services name).
	Services []string `json:"services,omitempty"`
}

func (h *Host) UnmarshalJSON(b []byte) error {
	type alias Host
	aux := alias{Port: 22}
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*h = Host(aux)
	return nil
}

// MarshalJSON emits every field in declaration order (null for unset pointers, []
// for no tags), matching the files v1 and v2 wrote. raw_options serializes
// {} when empty via OrderedOptions.
func (h Host) MarshalJSON() ([]byte, error) {
	type wire struct {
		Alias       string         `json:"alias"`
		Hostname    string         `json:"hostname"`
		User        string         `json:"user"`
		Port        int            `json:"port"`
		Provider    *string        `json:"provider"`
		TokenEnv    *string        `json:"token_env"`
		KeyName     *string        `json:"key_name"`
		Tags        []string       `json:"tags"`
		RequiresVPN bool           `json:"requires_vpn"`
		VPNName     *string        `json:"vpn_name"`
		VPNURL      *string        `json:"vpn_url"`
		RawOptions  OrderedOptions `json:"raw_options"`
		VM          *VMSpec        `json:"vm,omitempty"` // omitted when unset: older files stay byte-identical
		Proxy       *ProxySpec     `json:"proxy,omitempty"`
		Aliases     []string       `json:"aliases,omitempty"`
		Section     string         `json:"section,omitempty"`
		Comment     string         `json:"comment,omitempty"`
		Variants    []Variant      `json:"variants,omitempty"`
		Services    []string       `json:"services,omitempty"`
	}
	tags := h.Tags
	if tags == nil {
		tags = []string{}
	}
	return json.Marshal(wire{
		Alias: h.Alias, Hostname: h.Hostname, User: h.User, Port: h.Port,
		Provider: h.Provider, TokenEnv: h.TokenEnv, KeyName: h.KeyName, Tags: tags,
		RequiresVPN: h.RequiresVPN, VPNName: h.VPNName, VPNURL: h.VPNURL, RawOptions: h.RawOptions,
		VM: h.VM, Proxy: h.Proxy, Aliases: h.Aliases, Section: h.Section, Comment: h.Comment, Variants: h.Variants,
		Services: h.Services,
	})
}

// KeySpec declares a key as a first-class member of its profile, independent of
// any host that uses it. Type and rotate_after_days are optional and inherit the
// manifest defaults when unset (see KeyTypeFor / RotateAfterDaysFor).
//
// Declaring is optional in both directions: a host whose key_name names a key
// absent from the list still implicitly declares it, so every pre-`keys`
// manifest loads and renders unchanged. The list exists so a profile can own a
// key no host references yet - a second identity for the same org, or a key
// minted ahead of the host it will serve - which previously could not be
// expressed at all, since a key existed only as a property of a host.
type KeySpec struct {
	Name string `json:"name"`
	// Unset (rather than defaulted-on-load) so re-saving a manifest does not
	// bake today's defaults into every key, freezing them against a later
	// change to defaults.key_type / defaults.rotate_after_days.
	Type            *string `json:"type,omitempty"`
	RotateAfterDays *int    `json:"rotate_after_days,omitempty"`
	// Path adopts a key where it already is: the private key's path relative
	// to ~/.ssh, in forward-slash form ("id_ed25519", "work/deploy_key").
	// authama references it there and never moves, renames or deletes it;
	// empty keeps the key in its profile directory. Rotation archives the old
	// pair in the profile's old/ and mints the successor at the same path.
	Path string `json:"path,omitempty"`
	// Role is "host" (default, empty) or "tool". A tool key lives in the
	// shared <key root>/tools/<tool>/ folder, still declared under this profile.
	Role string `json:"role,omitempty"`
	// Tool is the folder slug under tools/ (git, docker, …); required for role tool.
	Tool string `json:"tool,omitempty"`
	// ToolKind is the binding (git-signing, docker, …); empty inherits Tool.
	ToolKind string `json:"tool_kind,omitempty"`
	// Reserved marks a key kept on purpose while no host uses it - minted ahead
	// of a server that does not exist yet, say - so doctor lists it as
	// information instead of failing on it.
	Reserved *KeyReservation `json:"reserved,omitempty"`
}

func (k *KeySpec) UnmarshalJSON(b []byte) error {
	type alias KeySpec
	var aux alias
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*k = KeySpec(aux)
	return nil
}

// Profile groups hosts that share an identity, plus the keys it owns.
//
// Category optionally files the profile under a grouping directory -
// profiles/<category>/<profile>/ instead of profiles/<profile>/ - and moves its
// Host blocks out of the root config into profiles/<category>/config, which the
// root config Includes. Empty keeps the flat layout and inline rendering, so a
// manifest written before categories existed behaves exactly as it did.
//
// KeyStore says where the profile's private keys live: "file" (the default,
// written as an omitted field) keeps them under ~/.ssh; "1password" keeps them
// as SSH Key items in OPVault, with only the public half on disk.
type Profile struct {
	Category string `json:"category,omitempty"`
	// Code is the organisation's code name, the first part of its servers'
	// aliases under the naming rules (simtabi's is simbi: simbi-prd-web-00).
	Code string `json:"code,omitempty"`
	// Naming, when set, overrides defaults.naming for this profile, field by
	// field: a client with a convention of its own.
	Naming   *Naming `json:"naming,omitempty"`
	KeyStore string  `json:"key_store,omitempty"`
	OPVault  string  `json:"op_vault,omitempty"`
	KeyScope string  `json:"key_scope"`
	KeyName  *string `json:"key_name,omitempty"`
	// KeyComment is the ssh-keygen -C template for keys minted in this
	// profile; empty inherits defaults.key_comment (see KeyCommentTemplate).
	KeyComment string `json:"key_comment,omitempty"`
	// Git is the identity the profile commits as, and how it signs; nil
	// leaves git alone (see ProfileGit).
	Git   *ProfileGit `json:"git,omitempty"`
	Keys  []KeySpec   `json:"keys,omitempty"`
	Hosts []Host      `json:"hosts"`
}

func (p *Profile) UnmarshalJSON(b []byte) error {
	type alias Profile
	aux := alias{KeyScope: "per_service"}
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*p = Profile(aux)
	return nil
}

// MarshalJSON emits key_scope, key_name (null when unset), and hosts ([] when
// none) in declaration order, matching those files. category and keys are
// emitted only when set: both are v2 additions with no counterpart there, and
// omitting them keeps a manifest that uses neither - i.e. every manifest
// written before these fields existed - byte-identical across a load/save cycle.
func (p Profile) MarshalJSON() ([]byte, error) {
	type wire struct {
		Category   string      `json:"category,omitempty"`
		Code       string      `json:"code,omitempty"`
		Naming     *Naming     `json:"naming,omitempty"`
		KeyStore   string      `json:"key_store,omitempty"`
		OPVault    string      `json:"op_vault,omitempty"`
		KeyScope   string      `json:"key_scope"`
		KeyName    *string     `json:"key_name"`
		KeyComment string      `json:"key_comment,omitempty"`
		Git        *ProfileGit `json:"git,omitempty"`
		Keys       []KeySpec   `json:"keys,omitempty"`
		Hosts      []Host      `json:"hosts"`
	}
	hosts := p.Hosts
	if hosts == nil {
		hosts = []Host{}
	}
	return json.Marshal(wire{Category: p.Category, Code: p.Code, Naming: p.Naming, KeyStore: p.KeyStore, OPVault: p.OPVault, KeyScope: p.KeyScope, KeyName: p.KeyName, KeyComment: p.KeyComment, Git: p.Git, Keys: p.Keys, Hosts: hosts})
}

// ExpiryCheck is the notifier policy.
type ExpiryCheck struct {
	Enabled       bool `json:"enabled"`
	DebounceHours int  `json:"debounce_hours"`
	DesktopNotify bool `json:"desktop_notify"`
}

func newExpiryCheck() ExpiryCheck {
	return ExpiryCheck{Enabled: true, DebounceHours: 24, DesktopNotify: true}
}

func (e *ExpiryCheck) UnmarshalJSON(b []byte) error {
	type alias ExpiryCheck
	aux := alias(newExpiryCheck())
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*e = ExpiryCheck(aux)
	return nil
}

// Defaults are manifest-wide defaults.
type Defaults struct {
	KeyType         string         `json:"key_type"`
	KeyScope        string         `json:"key_scope"`
	RotateAfterDays int            `json:"rotate_after_days"`
	WarnBeforeDays  []int          `json:"warn_before_days"`
	ExpiryCheck     ExpiryCheck    `json:"expiry_check"`
	GlobalOptions   OrderedOptions `json:"global_options"`
	// OnePasswordAgent overrides the 1Password SSH agent socket a profile with
	// key_store "1password" renders as its IdentityAgent. Empty = the
	// platform's standard path (see OnePasswordAgentSocket).
	OnePasswordAgent string `json:"onepassword_agent,omitempty"`
	// KeyComment is the ssh-keygen -C template every profile inherits; empty
	// means DefaultKeyComment.
	KeyComment string `json:"key_comment,omitempty"`
	// Git configures `authama ssh git` and the rendered `Host github.com` block.
	Git *GitDefaults `json:"git,omitempty"`
	// KeyRoot is the directory under ~/.ssh holding the profile directories;
	// empty means DefaultKeyRoot ("profiles"). Read it through KeyRoot.
	KeyRoot string `json:"key_root,omitempty"`
	// Naming holds the rules servers and keys are named by; nil is the
	// defaults (see NamingRules).
	Naming *Naming `json:"naming,omitempty"`
	// Export holds what `authama export` keeps in the manifest: saved
	// selections; nil when none are saved.
	Export *ExportDefaults `json:"export,omitempty"`
	// Services is the catalog of named reachability dependencies hosts and
	// variants may attach (see ServiceSpec). Built-in kinds work without entries.
	Services []ServiceSpec `json:"services,omitempty"`
}

func newDefaults() Defaults {
	return Defaults{
		KeyType: "ed25519", KeyScope: "per_service", RotateAfterDays: 365,
		WarnBeforeDays: []int{30, 14, 7, 1}, ExpiryCheck: newExpiryCheck(),
		GlobalOptions: OrderedOptions{},
	}
}

func (d *Defaults) UnmarshalJSON(b []byte) error {
	type alias Defaults
	aux := alias(newDefaults())
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*d = Defaults(aux)
	return nil
}

// MarshalJSON emits warn_before_days as [] when empty (not null) and global_options
// as {} via OrderedOptions, in declaration order.
func (d Defaults) MarshalJSON() ([]byte, error) {
	type wire struct {
		KeyType          string          `json:"key_type"`
		KeyScope         string          `json:"key_scope"`
		RotateAfterDays  int             `json:"rotate_after_days"`
		WarnBeforeDays   []int           `json:"warn_before_days"`
		ExpiryCheck      ExpiryCheck     `json:"expiry_check"`
		GlobalOptions    OrderedOptions  `json:"global_options"`
		OnePasswordAgent string          `json:"onepassword_agent,omitempty"`
		KeyComment       string          `json:"key_comment,omitempty"`
		Git              *GitDefaults    `json:"git,omitempty"`
		KeyRoot          string          `json:"key_root,omitempty"`
		Naming           *Naming         `json:"naming,omitempty"`
		Export           *ExportDefaults `json:"export,omitempty"`
		Services         []ServiceSpec   `json:"services,omitempty"`
	}
	warn := d.WarnBeforeDays
	if warn == nil {
		warn = []int{}
	}
	return json.Marshal(wire{
		KeyType: d.KeyType, KeyScope: d.KeyScope, RotateAfterDays: d.RotateAfterDays,
		WarnBeforeDays: warn, ExpiryCheck: d.ExpiryCheck, GlobalOptions: d.GlobalOptions,
		OnePasswordAgent: d.OnePasswordAgent, KeyComment: d.KeyComment, Git: d.Git,
		KeyRoot: d.KeyRoot, Naming: d.Naming, Export: d.Export, Services: d.Services,
	})
}

// ResolvedKey pairs a host with its resolved key name + IdentityFile path.
type ResolvedKey struct {
	Profile      string
	Host         Host
	KeyName      string
	IdentityFile string
}

// Manifest is the whole manifest.
type Manifest struct {
	Version  int                `json:"version"`
	Defaults Defaults           `json:"defaults"`
	Profiles map[string]Profile `json:"profiles"`
	// ReservedKeys are loose ~/.ssh keys kept on purpose, by file name (0.1.4).
	ReservedKeys map[string]ReservedKey `json:"reserved_keys,omitempty"`

	// profileOrder is the JSON insertion order of profile keys. The renderer
	// emits in name order, but the read views (query.groups) iterate the manifest
	// in file order, so we preserve it to match v1's list/view output order.
	profileOrder []string
}

func (m *Manifest) UnmarshalJSON(b []byte) error {
	type alias Manifest
	aux := alias{Version: schemaVersion, Defaults: newDefaults(), Profiles: map[string]Profile{}}
	if err := decodeStrict(b, &aux); err != nil {
		return err
	}
	*m = Manifest(aux)
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) == nil {
		if pr, ok := top["profiles"]; ok {
			m.profileOrder = objectKeyOrder(pr)
		}
	}
	return nil
}

// MarshalJSON emits {version, defaults, profiles[, reserved_keys]} with profiles in manifest (file)
// order - a Go map would otherwise marshal its keys sorted. Compact output;
// Save re-indents it to two spaces, the indentation those files used.
func (m Manifest) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"version":`)
	vb, err := json.Marshal(m.Version)
	if err != nil {
		return nil, err
	}
	b.Write(vb)
	b.WriteString(`,"defaults":`)
	db, err := json.Marshal(m.Defaults)
	if err != nil {
		return nil, err
	}
	b.Write(db)
	b.WriteString(`,"profiles":{`)
	for i, name := range m.ProfileNames() {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(name)
		b.Write(kb)
		b.WriteByte(':')
		pb, err := json.Marshal(m.Profiles[name])
		if err != nil {
			return nil, err
		}
		b.Write(pb)
	}
	b.WriteByte('}')
	if err := marshalReserved(&m, &b); err != nil {
		return nil, err
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// objectKeyOrder returns a JSON object's keys in their textual order (nil if raw
// is not an object), the same token-stream technique OrderedOptions uses.
func objectKeyOrder(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	t, err := dec.Token()
	if err != nil {
		return nil
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return nil
	}
	var keys []string
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return keys
		}
		keys = append(keys, kt.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

// ProfileNames returns profile names in manifest (file) order. Falls back to
// name order for a programmatically built manifest with no captured order.
func (m *Manifest) ProfileNames() []string {
	if len(m.profileOrder) == len(m.Profiles) {
		return m.profileOrder
	}
	return m.sortedProfileNames()
}

// SetProfile adds or replaces a profile, preserving file order (a new profile is
// appended, as v1 did).
func (m *Manifest) SetProfile(name string, p Profile) {
	if _, ok := m.Profiles[name]; !ok {
		m.profileOrder = append(m.profileOrder, name)
	}
	if m.Profiles == nil {
		m.Profiles = map[string]Profile{}
	}
	m.Profiles[name] = p
}

// DeleteProfile removes a profile and its order entry.
func (m *Manifest) DeleteProfile(name string) {
	delete(m.Profiles, name)
	for i, n := range m.profileOrder {
		if n == name {
			m.profileOrder = append(m.profileOrder[:i], m.profileOrder[i+1:]...)
			break
		}
	}
}

// Validate re-runs the manifest validators (so a bad edit can't be persisted).
func (m *Manifest) Validate() error { return m.validate() }

// decodeStrict decodes with DisallowUnknownFields: an unknown key is a typo or
// a newer file, and silently dropping it loses configuration the user wrote.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// --- validation --------------------------------------------------------------

func rejectControl(field, value string) error {
	if controlChars.MatchString(value) {
		return fmt.Errorf("%s contains a control character or newline", field)
	}
	return nil
}

func safeSegment(field, value string) error {
	if err := rejectControl(field, value); err != nil {
		return err
	}
	bad := value == "" || value == "." || value == ".." ||
		strings.ContainsAny(value, `/\*?`) || strings.HasPrefix(value, "-")
	if !bad {
		for _, r := range value {
			if unicode.IsSpace(r) {
				bad = true
				break
			}
		}
	}
	if bad {
		return fmt.Errorf("%s=%q is not a safe name "+
			"(no empty/'.'/'..'/'/'/'\\'/leading '-'/whitespace/'*'/'?')", field, value)
	}
	return nil
}

func safeValue(field, value string) error {
	if err := rejectControl(field, value); err != nil {
		return err
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("%s=%q must not start with '-'", field, value)
	}
	for _, r := range value {
		if unicode.IsSpace(r) {
			return fmt.Errorf("%s=%q must not contain whitespace", field, value)
		}
	}
	return rejectConfigSyntax(field, value)
}

// rejectConfigSyntax refuses a value carrying any of configSyntaxChars. Applied
// to the alias, hostname and user, which are written into a Host block as-is.
func rejectConfigSyntax(field, value string) error {
	if strings.ContainsAny(value, configSyntaxChars) {
		return fmt.Errorf("%s=%q must not contain any of %s "+
			"(ssh's config parser reads them as syntax)", field, value, configSyntaxChars)
	}
	return nil
}

// rejectSSHRefused refuses a value carrying any of chars, which ssh itself
// would refuse at connect time.
func rejectSSHRefused(field, value, chars string) error {
	if strings.ContainsAny(value, chars) {
		return fmt.Errorf("%s=%q must not contain any of %s (ssh refuses them)", field, value, chars)
	}
	return nil
}

func checkOptions(field string, opts OrderedOptions) error {
	for _, k := range opts.keys {
		v := opts.vals[k]
		if err := rejectControl(fmt.Sprintf("%s key %q", field, k), k); err != nil {
			return err
		}
		if !optionKeyword.MatchString(k) {
			return fmt.Errorf("%s key %q is not an ssh keyword (letters and digits only)", field, k)
		}
		if err := rejectControl(fmt.Sprintf("%s[%s]", field, k), v); err != nil {
			return err
		}
		if dangerousOptions[strings.ToLower(k)] {
			return fmt.Errorf("%s key %q is not allowed (it can execute commands, load config or start a new block)", field, k)
		}
	}
	return nil
}

// managedHostOptions are the keywords every rendered host block already sets
// from a field of its own, each mapped to what to set instead. A raw_option for
// one of them is never what ssh uses: ssh keeps the first value it obtains, and
// the managed line comes first. IdentitiesOnly and IdentityAgent are absent on
// purpose - a raw value for those replaces the managed line, as a per-host
// override. So is IdentityFile: ssh tries every IdentityFile line, so a raw one
// has always added a second key to offer, and dropping it would take that away.
//
// They are reported rather than rejected. The importer carries every option it
// does not parse into raw_options, so manifests imported before this existed
// hold UserKnownHostsFile today; refusing them would stop every command from
// loading the manifest at all.
var managedHostOptions = map[string]string{
	"hostname":           `set "hostname" instead`,
	"user":               `set "user" instead`,
	"port":               `set "port" instead`,
	"userknownhostsfile": `pin host keys with authama ssh knownhosts pin instead (authama keeps every pin in ~/.ssh/known_hosts)`,
}

// ManagedHostOption reports whether a raw_options key duplicates a line the
// renderer writes for every host, and what to set instead. Case-insensitive,
// as ssh reads keywords.
func ManagedHostOption(key string) (useInstead string, ok bool) {
	useInstead, ok = managedHostOptions[strings.ToLower(key)]
	return useInstead, ok
}

// RawOptionOverlaps lists, as "profile/alias: ..." lines in manifest order, each
// raw_options key that duplicates a managed line. The renderer emits only the
// managed value (bar a raw Port at the default port), so these keys read as if
// they applied when they do not.
func RawOptionOverlaps(m *Manifest) []string {
	var out []string
	for _, pname := range m.ProfileNames() {
		for _, h := range m.Profiles[pname].Hosts {
			for _, k := range h.RawOptions.Keys() {
				use, ok := ManagedHostOption(k)
				if !ok {
					continue
				}
				if strings.EqualFold(k, "port") && (h.Port == 0 || h.Port == 22) {
					// No managed Port line is written at the default, so this
					// one does apply - but authama's own pinning and deploys read
					// the field and would talk to port 22.
					out = append(out, fmt.Sprintf("%s/%s: raw_options %q is the port ssh uses, but authama "+
						"reads the port field and would pin and deploy on 22 - move it to \"port\" instead",
						pname, h.Alias, k))
					continue
				}
				out = append(out, fmt.Sprintf("%s/%s: raw_options %q duplicates a line authama writes "+
					"for every host, so ssh never uses it - remove it and %s",
					pname, h.Alias, k, use))
			}
		}
	}
	return out
}

func checkKeyScope(value string) error {
	if !keyScopes[value] {
		return fmt.Errorf("key_scope must be one of [per_service shared] (got %q)", value)
	}
	return nil
}

// checkAliasCollisions rejects a Host alias declared more than once anywhere in
// the manifest, in any profile.
//
// Under inline rendering every Host block lives in one file, so a duplicate
// alias is no longer a doctor warning about which per-profile file Include
// happened to expand first - it is dead config, deterministically: ssh takes
// the first Host block it sees for that alias and silently ignores every
// other one, in manifest (file) order. That is unambiguous enough to reject
// outright rather than merely report.
func checkAliasCollisions(m *Manifest) error {
	count := map[string]int{}
	profiles := map[string]map[string]bool{}
	for _, pname := range m.sortedProfileNames() {
		for _, h := range m.Profiles[pname].Hosts {
			for _, name := range h.Names() {
				count[name]++
				if profiles[name] == nil {
					profiles[name] = map[string]bool{}
				}
				profiles[name][pname] = true
			}
		}
	}
	aliases := make([]string, 0, len(count))
	for a := range count {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	for _, alias := range aliases {
		if count[alias] < 2 {
			continue
		}
		profs := make([]string, 0, len(profiles[alias]))
		for p := range profiles[alias] {
			profs = append(profs, p)
		}
		sort.Strings(profs)
		return fmt.Errorf("alias %q is declared more than once (profiles: %s) - "+
			"every Host block renders into one file, so only the first would take effect",
			alias, strings.Join(profs, ", "))
	}
	return nil
}

// checkCategories rejects a category that would share a directory with
// something else. A category is a path segment, and two layouts meet under
// profiles/:
//
//   - an uncategorized profile named like a category owns profiles/<name>/ as
//     its key directory, so its keys and the category's config and profile
//     directories would land in one place;
//   - a categorized profile named "config" would need profiles/<category>/config
//     as a directory, where the category's rendered config file already is;
//   - a categorized profile named "old" puts its keys at
//     profiles/<category>/old/<key>, the exact shape of a flat profile's
//     rotation archive, so they would be read as retired keys.
func checkCategories(m *Manifest) error {
	for _, name := range m.sortedProfileNames() {
		c := m.Profiles[name].Category
		if c == "" {
			continue
		}
		if err := safeSegment("category", c); err != nil {
			return err
		}
		if name == "config" || name == "old" {
			return fmt.Errorf("profile %q cannot have a category: profiles/%s/%s is reserved "+
				"(config is the category's rendered file, old/ is a rotation archive)", name, c, name)
		}
		if other, ok := m.Profiles[c]; ok && other.Category == "" {
			return fmt.Errorf("category %q (profile %q) collides with the uncategorized profile %q: "+
				"both would own profiles/%s/ - give %q a category or rename one", c, name, c, c, c)
		}
	}
	return nil
}

// Key stores. The empty string is the file store, so it never has to be
// written; anything else must be named here, because a typo would otherwise
// silently fall back to looking for private keys on disk.
const (
	KeyStoreFile        = "file"
	KeyStoreOnePassword = "1password"
)

// checkKeyStores validates each profile's key_store and the vault it needs.
func checkKeyStores(m *Manifest) error {
	if err := rejectControl("onepassword_agent", m.Defaults.OnePasswordAgent); err != nil {
		return err
	}
	for _, name := range m.sortedProfileNames() {
		p := m.Profiles[name]
		switch p.KeyStore {
		case "", KeyStoreFile:
			if p.OPVault != "" {
				return fmt.Errorf("profile %q sets op_vault but its key_store is not %q", name, KeyStoreOnePassword)
			}
		case KeyStoreOnePassword:
			if strings.TrimSpace(p.OPVault) == "" {
				return fmt.Errorf("profile %q uses key_store %q but names no op_vault", name, KeyStoreOnePassword)
			}
			if err := rejectControl("op_vault", p.OPVault); err != nil {
				return err
			}
		default:
			return fmt.Errorf("profile %q: key_store must be %q or %q (got %q)",
				name, KeyStoreFile, KeyStoreOnePassword, p.KeyStore)
		}
	}
	return nil
}

// OnePasswordAgentSocket is the IdentityAgent a 1Password profile renders: the
// defaults override when set, else the platform's standard socket (checked
// against 1password.dev/ssh/get-started, 2026-10-19). "" on Windows, where
// Microsoft OpenSSH talks to one fixed pipe and per-host agents do not apply.
func (d Defaults) OnePasswordAgentSocket() string {
	if d.OnePasswordAgent != "" {
		return d.OnePasswordAgent
	}
	return onePasswordAgentFor(runtime.GOOS)
}

func onePasswordAgentFor(goos string) string {
	switch goos {
	case "darwin":
		return "~/Library/Group Containers/2BUA8C4S2C.com.1password/t/agent.sock"
	case "windows":
		return ""
	default:
		return "~/.1password/agent.sock"
	}
}

// checkOnePasswordKeys rejects two key setups that 1Password cannot hold
// apart or cannot make. It runs after the per-profile checks, because it
// resolves every profile's key names.
//
//   - A vault item is titled with the bare key name, and key names are unique
//     only within a profile. Two 1Password profiles sharing a vault and a key
//     name would find each other's item: two identities, one key.
//   - 1Password generates Ed25519 keys only, so any other key_type on a
//     1Password profile would be silently ignored.
func checkOnePasswordKeys(m *Manifest) error {
	refs, err := m.KeyRefs()
	if err != nil {
		return err
	}
	owner := map[string]string{} // vault\x00key -> profile
	for _, ref := range refs {
		p := m.Profiles[ref.Profile]
		if !p.InOnePassword() {
			continue
		}
		if kt := m.KeyTypeFor(ref); kt != "ed25519" {
			return fmt.Errorf("key %s is kept in 1Password, which generates ed25519 keys only, "+
				"but its key_type is %q", ref, kt)
		}
		k := strings.ToLower(p.OPVault) + "\x00" + ref.KeyName
		if other, ok := owner[k]; ok && other != ref.Profile {
			return fmt.Errorf("profiles %q and %q both keep key %q in 1Password vault %q - the vault "+
				"item is titled with the key name, so they would share one key; rename one of them",
				other, ref.Profile, ref.KeyName, p.OPVault)
		}
		owner[k] = ref.Profile
	}
	return nil
}

// InOnePassword reports whether the profile keeps its private keys in 1Password.
func (p Profile) InOnePassword() bool { return p.KeyStore == KeyStoreOnePassword }

// UsesOnePassword reports whether any profile keeps its keys in 1Password. A
// function rather than a method: Manifest carries a method ceiling (see
// TestNoTypeHasBecomeTheFacadeAgain), and this needs nothing private.
func UsesOnePassword(m *Manifest) bool {
	for _, p := range m.Profiles {
		if p.KeyStore == KeyStoreOnePassword {
			return true
		}
	}
	return false
}

// checkDeclaredKeys validates one profile's keys list. Names are path segments
// (they become file names under profiles/<profile>/) and unique within the
// profile - not globally, since a profile models an org and the same person's
// key name legitimately recurs across orgs.
func checkDeclaredKeys(profileName string, p Profile) error {
	seen := map[string]bool{}
	for _, k := range p.Keys {
		if err := safeSegment("key name", k.Name); err != nil {
			return err
		}
		if seen[k.Name] {
			return fmt.Errorf("profile %q declares key %q more than once", profileName, k.Name)
		}
		seen[k.Name] = true
		if k.Type != nil && !key.IsKnownAlgo(*k.Type) {
			return fmt.Errorf("key %q in profile %q has an unknown type %q", k.Name, profileName, *k.Type)
		}
		if k.RotateAfterDays != nil && *k.RotateAfterDays < 0 {
			return fmt.Errorf("key %q in profile %q has a negative rotate_after_days", k.Name, profileName)
		}
		if k.Path != "" {
			if p.KeyStore == KeyStoreOnePassword {
				return fmt.Errorf("key %q in profile %q sets a path, but the profile keeps its keys in 1Password", k.Name, profileName)
			}
			if err := CheckAdoptedPath(k.Path); err != nil {
				return fmt.Errorf("key %q in profile %q: %w", k.Name, profileName, err)
			}
		}
		if err := checkKeyPurpose(profileName, k); err != nil {
			return err
		}
	}
	return nil
}

// sshOwned are names directly in ~/.ssh that are never a key to adopt.
var sshOwned = map[string]bool{
	"config": true, "known_hosts": true, "known_hosts.old": true, "authorized_keys": true,
	"authorized_keys2": true, "environment": true, "rc": true,
}

// CheckAdoptedPath reports why p cannot name an adopted key: it must be a
// relative, forward-slash path inside ~/.ssh, with no "..", not a .pub, and
// not a file ssh itself owns.
func CheckAdoptedPath(p string) error {
	clean := path.Clean(p)
	switch {
	case p == "" || clean == "." || strings.HasPrefix(clean, "/") || strings.Contains(p, `\`) || filepath.IsAbs(p):
		return fmt.Errorf("path %q must be relative to ~/.ssh, in forward-slash form", p)
	case clean != p:
		return fmt.Errorf("path %q is not in its plain form (%q)", p, clean)
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return fmt.Errorf("path %q leaves ~/.ssh", p)
	case strings.HasSuffix(clean, ".pub"):
		return fmt.Errorf("path %q is a public key; name the private half", p)
	case sshOwned[clean]:
		return fmt.Errorf("path %q is a file ssh owns, not a key", p)
	}
	for _, seg := range strings.Split(clean, "/") {
		if strings.HasPrefix(seg, ".") {
			return fmt.Errorf("path %q goes through a hidden directory or file", p)
		}
	}
	return nil
}

// checkAdoptedUnique refuses two keys adopting one file.
func checkAdoptedUnique(m *Manifest) error {
	seen := map[string]string{}
	for _, pname := range m.ProfileNames() {
		for _, k := range m.Profiles[pname].Keys {
			if k.Path == "" {
				continue
			}
			who := pname + "/" + k.Name
			if other, dup := seen[k.Path]; dup {
				return fmt.Errorf("keys %s and %s both adopt %s", other, who, k.Path)
			}
			seen[k.Path] = who
		}
	}
	return nil
}

func (m *Manifest) validate() error {
	if err := checkOptions("global_options", m.Defaults.GlobalOptions); err != nil {
		return err
	}
	if err := checkKeyScope(m.Defaults.KeyScope); err != nil {
		return err
	}
	if err := checkKeyComment("defaults.key_comment", m.Defaults.KeyComment); err != nil {
		return err
	}
	if err := checkAliasCollisions(m); err != nil {
		return err
	}
	if err := checkCategories(m); err != nil {
		return err
	}
	if err := checkAdoptedUnique(m); err != nil {
		return err
	}
	if err := checkKeyStores(m); err != nil {
		return err
	}
	if err := checkServices(m); err != nil {
		return err
	}
	if err := checkGit(m); err != nil {
		return err
	}
	if err := checkProfileGit(m); err != nil {
		return err
	}
	if err := checkReserved(m); err != nil {
		return err
	}
	if err := checkToolsReserved(m); err != nil {
		return err
	}
	if err := checkKeyRootFor(m); err != nil {
		return err
	}
	if err := checkNaming(m); err != nil {
		return err
	}
	if err := checkExport(m); err != nil {
		return err
	}
	for name, p := range m.Profiles {
		if err := safeSegment("profile name", name); err != nil {
			return err
		}
		if err := checkKeyScope(p.KeyScope); err != nil {
			return err
		}
		if p.KeyName != nil {
			if err := safeSegment("profile key_name", *p.KeyName); err != nil {
				return err
			}
		}
		if err := checkKeyComment(fmt.Sprintf("profile %q key_comment", name), p.KeyComment); err != nil {
			return err
		}
		if err := checkDeclaredKeys(name, p); err != nil {
			return err
		}
		for _, h := range p.Hosts {
			if err := validateHost(name, h); err != nil {
				return fmt.Errorf("profile %q host %q: %w", name, h.Alias, err)
			}
		}
	}
	return checkOnePasswordKeys(m)
}

// ValidateHost reports whether one host of the named profile would pass the
// manifest's validation, so a caller assembling hosts (import) can leave out
// the one that fails rather than the whole batch.
func ValidateHost(profile string, h Host) error {
	return validateHost(profile, h)
}

// validateHost checks one host's fields. Its errors are wrapped with the profile
// and alias by validate, so a manifest that fails to load says which host to fix.
func validateHost(name string, h Host) error {
	if err := safeSegment("alias", h.Alias); err != nil {
		return err
	}
	// safeSegment already refuses '*' and '?'; an alias is also a Host
	// pattern, so the parser's own syntax is refused on top.
	if err := rejectConfigSyntax("alias", h.Alias); err != nil {
		return err
	}
	// The alias is what `ssh <alias>` is given, so ssh checks it as a
	// destination hostname.
	if err := rejectSSHRefused("alias", h.Alias, sshHostRefused); err != nil {
		return err
	}
	if h.KeyName != nil {
		if err := safeSegment("key_name", *h.KeyName); err != nil {
			return err
		}
	}
	if err := safeValue("hostname", h.Hostname); err != nil {
		return err
	}
	if err := rejectSSHRefused("hostname", h.Hostname, sshHostRefused); err != nil {
		return err
	}
	if err := safeValue("user", h.User); err != nil {
		return err
	}
	if err := rejectSSHRefused("user", h.User, sshUserRefused); err != nil {
		return err
	}
	if err := checkOptions("raw_options", h.RawOptions); err != nil {
		return err
	}
	if err := checkVM(name, h); err != nil {
		return err
	}
	if err := checkProxy(name, h); err != nil {
		return err
	}
	return checkRoutes(name, h)
}

func (m *Manifest) sortedProfileNames() []string {
	names := make([]string, 0, len(m.Profiles))
	for n := range m.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// --- key resolution --------------------------------------------------------

// ResolvedKeyName resolves a host's key name (per_service derives it; shared uses
// the profile key_name).
func (m *Manifest) ResolvedKeyName(profileName string, host Host) (string, error) {
	profile, ok := m.Profiles[profileName]
	if !ok {
		return "", fmt.Errorf("no such profile: %q", profileName)
	}
	if profile.KeyScope == "shared" {
		if profile.KeyName == nil || *profile.KeyName == "" {
			return "", fmt.Errorf("profile %q is shared but sets no key_name", profileName)
		}
		return *profile.KeyName, nil
	}
	if host.KeyName != nil && *host.KeyName != "" {
		return *host.KeyName, nil
	}
	return derivedKeyName(m, profileName, host.Alias)
}

// ProfileRel is a profile's key directory relative to ~/.ssh, in forward-slash
// form: <root>/<category>/<profile> when the profile has a category, else
// <root>/<profile>, where <root> is KeyRoot ("profiles" unless
// defaults.key_root names another). An undeclared profile resolves to the flat
// form, which is where every key lived before categories existed.
//
// This is the one place the layout is decided. Every path to a key, its .pub,
// or its old/ directory goes through ProfileRel or ProfileDir; a hand-built
// filepath.Join(sshDir, "profiles", profile) is the defect a categorized
// profile exposes, because it silently points one directory too high.
//
// Every part goes through the util/fs guards: a name that is not one plain
// path element (which the validator refuses on load) cannot point the path
// out of the key root.
func (m *Manifest) ProfileRel(profileName string) string {
	root, name := fs.LocalRel(KeyRoot(m)), fs.Segment(profileName)
	if c := m.Profiles[profileName].Category; c != "" {
		return root + "/" + fs.Segment(c) + "/" + name
	}
	return root + "/" + name
}

// ProfileDir is ProfileRel as an absolute path under sshDir.
func (m *Manifest) ProfileDir(sshDir, profileName string) string {
	return filepath.Join(sshDir, filepath.FromSlash(m.ProfileRel(profileName)))
}

// KeyPath is the absolute path to a key's private half under sshDir: its
// adopted path when it has one, else its file in the profile directory.
func (m *Manifest) KeyPath(sshDir string, ref KeyRef) string {
	if rel := AdoptedPath(m, ref); rel != "" {
		return filepath.Join(sshDir, filepath.FromSlash(fs.LocalRel(rel)))
	}
	dir := m.ProfileDir(sshDir, ref.Profile)
	if spec, ok := m.KeySpecFor(ref); ok {
		if rel := ToolKeyRel(m, spec); rel != "" {
			return filepath.Join(sshDir, filepath.FromSlash(rel))
		}
	}
	return filepath.Join(dir, fs.Segment(ref.KeyName))
}

// AdoptedPath is the key's adopted path relative to ~/.ssh, or "" when the
// key lives in its profile directory.
func AdoptedPath(m *Manifest, ref KeyRef) string {
	if spec, ok := m.KeySpecFor(ref); ok {
		return spec.Path
	}
	return ""
}

// ArchiveDir is where a key's rotated-out predecessors go: the profile's
// old/, for an adopted key too, so adopting never adds a directory beside the
// user's own files.
func ArchiveDir(m *Manifest, sshDir string, ref KeyRef) string {
	return filepath.Join(m.ProfileDir(sshDir, ref.Profile), "old")
}

// Categories returns the distinct categories in use, in first-seen manifest
// (file) order, so the root config Includes them in a stable order.
func (m *Manifest) Categories() []string {
	var out []string
	seen := map[string]bool{}
	for _, name := range m.ProfileNames() {
		c := m.Profiles[name].Category
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out
}

// IdentityFile is the rendered ~ form path for a key (always forward slashes).
// It names the private key. For a 1Password profile the private key is never on
// disk, so the renderer points ssh at its .pub instead; inventory records and
// every other caller keep this one, so a key has the same identity in both stores.
func (m *Manifest) IdentityFile(profileName, keyName string) string {
	ref := KeyRef{Profile: profileName, KeyName: keyName}
	if rel := AdoptedPath(m, ref); rel != "" {
		return sshToken + "/" + filepath.ToSlash(rel)
	}
	base := sshToken + "/" + m.ProfileRel(profileName)
	if spec, ok := m.KeySpecFor(ref); ok {
		if rel := ToolKeyRel(m, spec); rel != "" {
			return sshToken + "/" + rel
		}
	}
	return base + "/" + keyName
}

// KeyRef names one key: the profile that owns it plus the file name inside that
// profile's directory. Key names are unique per profile, not globally - a person
// working under two orgs uses the same file name in both profile directories.
type KeyRef struct {
	Profile string
	KeyName string
}

// String renders the composite "profile/key" selector form.
func (r KeyRef) String() string { return r.Profile + "/" + r.KeyName }

// ResolveKeySelector turns a user-supplied key selector into a single KeyRef.
// It accepts the composite "profile/key" form, or a bare key name when exactly
// one profile uses it. A bare name matched by several profiles is an error
// listing the candidates, because the caller would otherwise operate on one
// profile's files while touching another's hosts.
func (m *Manifest) ResolveKeySelector(selector string) (KeyRef, error) {
	if selector == "" {
		return KeyRef{}, errors.New("no key given")
	}
	refs, err := m.KeyRefs()
	if err != nil {
		return KeyRef{}, err
	}
	if pname, kname, ok := strings.Cut(selector, "/"); ok {
		for _, r := range refs {
			if r.Profile == pname && r.KeyName == kname {
				return r, nil
			}
		}
		if _, exists := m.Profiles[pname]; !exists {
			return KeyRef{}, fmt.Errorf("no such profile: %q", pname)
		}
		return KeyRef{}, fmt.Errorf("no key %q in profile %q", kname, pname)
	}
	var matches []KeyRef
	for _, r := range refs {
		if r.KeyName == selector {
			matches = append(matches, r)
		}
	}
	switch len(matches) {
	case 0:
		return KeyRef{}, fmt.Errorf("no such key: %q", selector)
	case 1:
		return matches[0], nil
	default:
		names := make([]string, 0, len(matches))
		for _, r := range matches {
			names = append(names, r.String())
		}
		return KeyRef{}, fmt.Errorf("key %q is ambiguous - it exists in %d profiles; "+
			"use one of: %s", selector, len(matches), strings.Join(names, ", "))
	}
}

// KeyRefs lists every distinct key in the manifest - the union of the keys each
// profile declares and the keys its hosts resolve to - deduplicated per profile
// so that hosts sharing one key yield a single ref. Refs are grouped by profile
// in manifest (file) order; within a profile, host-derived keys come first in
// host order, then any declared key no host uses.
//
// The union is what makes a declared key real: it has no Host block, so walking
// IterResolved alone (which iterates hosts) leaves it invisible to reconcile,
// validate, doctor, list and expiry - present in the manifest, never minted,
// never checked.
func (m *Manifest) KeyRefs() ([]KeyRef, error) {
	resolved, err := m.IterResolved()
	if err != nil {
		return nil, err
	}
	fromHosts := map[string][]string{}
	for _, rk := range resolved {
		fromHosts[rk.Profile] = append(fromHosts[rk.Profile], rk.KeyName)
	}
	seen := map[KeyRef]bool{}
	var out []KeyRef
	add := func(profile, keyName string) {
		// A ref names files: each part is one plain path element.
		ref := KeyRef{Profile: fs.Segment(profile), KeyName: fs.Segment(keyName)}
		if seen[ref] {
			return
		}
		seen[ref] = true
		out = append(out, ref)
	}
	for _, pname := range m.ProfileNames() {
		for _, kname := range fromHosts[pname] {
			add(pname, kname)
		}
		for _, spec := range m.Profiles[pname].Keys {
			add(pname, spec.Name)
		}
	}
	return out, nil
}

// KeySpecFor returns the profile's declaration for one key, if it has one. A
// key that only exists because a host names it has no spec and inherits every
// default.
func (m *Manifest) KeySpecFor(ref KeyRef) (KeySpec, bool) {
	for _, spec := range m.Profiles[ref.Profile].Keys {
		if spec.Name == ref.KeyName {
			return spec, true
		}
	}
	return KeySpec{}, false
}

// KeyTypeFor resolves the algorithm to mint a key with: the declared type when
// the profile declares one, else the manifest default.
func (m *Manifest) KeyTypeFor(ref KeyRef) string {
	if spec, ok := m.KeySpecFor(ref); ok && spec.Type != nil && *spec.Type != "" {
		return *spec.Type
	}
	return m.Defaults.KeyType
}

// RotateAfterDaysFor resolves a key's rotation interval the same way.
func (m *Manifest) RotateAfterDaysFor(ref KeyRef) int {
	if spec, ok := m.KeySpecFor(ref); ok && spec.RotateAfterDays != nil {
		return *spec.RotateAfterDays
	}
	return m.Defaults.RotateAfterDays
}

// HostsForKey returns the hosts that use one key, scoped to its own profile.
func (m *Manifest) HostsForKey(ref KeyRef) ([]Host, error) {
	resolved, err := m.IterResolved()
	if err != nil {
		return nil, err
	}
	var hosts []Host
	for _, rk := range resolved {
		if rk.Profile == ref.Profile && rk.KeyName == ref.KeyName {
			hosts = append(hosts, rk.Host)
		}
	}
	return hosts, nil
}

// KnownHostsFile is the single, user-wide host-key trust store path. Every
// rendered host block points at this same file: splitting it per profile gave
// up cross-profile duplicate detection for no isolation ssh itself enforces
// (any profile's ssh invocation can read any other profile's known_hosts), so
// there is exactly one store, tagged and reference-counted per line instead of
// separated by directory.
func (m *Manifest) KnownHostsFile() string {
	return sshToken + "/known_hosts"
}

// IterResolved returns every host with its resolved key, in manifest (file)
// order - the order v1 resolved them in. Order
// is observable in order-preserving consumers like doctor's unpinned-host list;
// the rendered config is order-independent (the root config uses Include).
func (m *Manifest) IterResolved() ([]ResolvedKey, error) {
	var out []ResolvedKey
	for _, pname := range m.ProfileNames() {
		for _, h := range m.Profiles[pname].Hosts {
			kname, err := m.ResolvedKeyName(pname, h)
			if err != nil {
				return nil, err
			}
			out = append(out, ResolvedKey{
				Profile: pname, Host: h, KeyName: kname,
				IdentityFile: m.IdentityFile(pname, kname),
			})
		}
	}
	return out, nil
}

// NonEmptyProfiles lists profiles that have at least one host, in manifest (file)
// order - the order v1 listed non-empty profiles in.
func (m *Manifest) NonEmptyProfiles() []string {
	var out []string
	for _, n := range m.ProfileNames() {
		if len(m.Profiles[n].Hosts) > 0 {
			out = append(out, n)
		}
	}
	return out
}

// --- repository ------------------------------------------------------------

// defaultGlobalOptions is the starter SSH global-options block (declaration order
// matters - it is the rendered order). Mirrors manifest.DEFAULT_GLOBAL_OPTIONS.
var defaultGlobalOptions = [][2]string{
	{"AddKeysToAgent", "yes"},
	{"IgnoreUnknown", "UseKeychain"},
	{"UseKeychain", "yes"},
	{"IdentitiesOnly", "yes"},
	{"ServerAliveInterval", "60"},
}

// Starter returns a minimal valid manifest for `authama init` - defaults and no
// profiles. Off macOS, the UseKeychain option is dropped. Mirrors Manifest.starter.
func Starter(emitUseKeychain bool) *Manifest {
	pairs := defaultGlobalOptions
	if !emitUseKeychain {
		filtered := make([][2]string, 0, len(pairs))
		for _, p := range pairs {
			if p[0] != "UseKeychain" {
				filtered = append(filtered, p)
			}
		}
		pairs = filtered
	}
	d := newDefaults()
	d.GlobalOptions = NewOrderedOptions(pairs)
	return &Manifest{Version: schemaVersion, Defaults: d, Profiles: map[string]Profile{}}
}

// Load reads and validates a manifest from path.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("manifest not found: %s (run: authama init)", path)
		}
		return nil, fmt.Errorf("manifest could not be read: %s: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("manifest failed validation: %s: %w", path, strictjson.Explain(err))
	}
	if err := m.validate(); err != nil {
		return nil, fmt.Errorf("manifest failed validation: %s: %w (fix it in that file: no command loads it until then)", path, err)
	}
	return &m, nil
}

// Save writes the manifest as indented JSON, atomically.
//
// Via a temp file and a rename, not os.WriteFile: WriteFile truncates the target
// first, so a crash or a full disk mid-write leaves a truncated manifest - and
// the manifest is the only description of every profile, host and key, with
// nothing to rebuild it from. It also keeps whatever mode the file already had,
// while this re-asserts 0600 on every write.
func (m *Manifest) Save(path string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return fs.WriteTextAtomic(path, string(b)+"\n", 0o600)
}

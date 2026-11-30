// Package envnames is the one table of the environment variables authama reads.
//
// Every name is AUTHAMA_*, and every read goes through Get, Source or IsSet
// with one of these constants, so no call site spells a variable itself. The
// SSH_MANAGER_* and SSHMGR_* names releases before 0.1.1 read were removed on
// 2026-11-07, after a deprecation notice; they are not read at all now.
//
// One family is outside this table on purpose: the auth-token-manager names
// ($AUTH_TOKEN_MANAGER_CONFIG, $COMPOSER_AUTH_CONFIG, $AUTH_TOKEN_MANAGER_CATALOG)
// belong to a different tool whose config authama imports rather than reads in
// place, so tokensvc consults them itself and its notice points at
// `token import` instead of naming an AUTHAMA_* replacement.
package envnames

import (
	"os"
	"sort"
)

// The current names. Each constant is the only spelling the code uses.
const (
	ConfigDir        = "AUTHAMA_CONFIG_DIR"
	StateDir         = "AUTHAMA_STATE_DIR"
	DevRoot          = "AUTHAMA_DEV_ROOT"
	NoDotenv         = "AUTHAMA_NO_DOTENV"
	AgeRecipient     = "AUTHAMA_AGE_RECIPIENT"
	AgeIdentityFile  = "AUTHAMA_AGE_IDENTITY_FILE"
	SnapshotRetain   = "AUTHAMA_SNAPSHOT_RETAIN"
	OldKeyMaxAgeDays = "AUTHAMA_OLD_KEY_MAX_AGE_DAYS"
	AutoPin          = "AUTHAMA_AUTO_PIN"
	// DeployRoute is how deploy, verify and remove reach a server: alias
	// (through the managed config, so ProxyJump, ProxyCommand, cloudflared
	// and VM routes apply) or direct (the manifest's hostname, user and port).
	DeployRoute      = "AUTHAMA_DEPLOY_ROUTE"
	History          = "AUTHAMA_HISTORY"
	HistoryPermanent = "AUTHAMA_HISTORY_PERMANENT"
	GitMode          = "AUTHAMA_GIT_MODE"
	TokensConfig     = "AUTHAMA_TOKENS_CONFIG"
	TokensCatalog    = "AUTHAMA_TOKENS_CATALOG"
	DockerCredsStore = "AUTHAMA_DOCKER_CREDS_STORE"
	// TokensVendorPresets, TokensComposerRepository and TokensPaste switch the
	// vendor license-key helpers of `token set`, the composer.json
	// repositories hint after it, and `token paste`.
	TokensVendorPresets      = "AUTHAMA_TOKENS_VENDOR_PRESETS"
	TokensComposerRepository = "AUTHAMA_TOKENS_COMPOSER_REPOSITORY"
	TokensPaste              = "AUTHAMA_TOKENS_PASTE"
	Notifications            = "AUTHAMA_NOTIFICATIONS"
	// AskpassMode and AskpassSecret are set by authama for the copy of itself
	// it runs as ssh-keygen's askpass helper (util/askpass), never by a user.
	AskpassMode   = "AUTHAMA_ASKPASS_MODE"
	AskpassSecret = "AUTHAMA_ASKPASS_SECRET"
	// HelloCheck asks the Windows Hello script for availability only; set by
	// authama for the powershell.exe it runs, never by a user.
	HelloCheck     = "AUTHAMA_HELLO_CHECK"
	VMHypervisors  = "AUTHAMA_VM_HYPERVISORS"
	VMMultiplex    = "AUTHAMA_VM_MULTIPLEX"
	VMPruneGone    = "AUTHAMA_VM_PRUNE_GONE"
	VMRepin        = "AUTHAMA_VM_REPIN"
	WebAddr        = "AUTHAMA_WEB_ADDR"
	WebPort        = "AUTHAMA_WEB_PORT"
	WebBasePath    = "AUTHAMA_WEB_BASE_PATH"
	WebAutoRestart = "AUTHAMA_WEB_AUTO_RESTART"
	WebMenuExport  = "AUTHAMA_WEB_MENU_EXPORT"
	// WebRememberDays is how many days a browser signed in with a link is
	// remembered, so the address alone signs it in again; 0 remembers none.
	WebRememberDays = "AUTHAMA_WEB_REMEMBER_DAYS"
	// Timezone is the IANA zone times are shown in; empty is this system's.
	Timezone = "AUTHAMA_TIMEZONE"
	// LogLevel is the least level authama.log records: debug, info, warn, error.
	LogLevel = "AUTHAMA_LOG_LEVEL"
	// LogRetentionDays is how many days of rotated logs are kept.
	LogRetentionDays = "AUTHAMA_LOG_RETENTION_DAYS"
	// LogMaxSizeMB is the size at which authama.log is rotated.
	LogMaxSizeMB = "AUTHAMA_LOG_MAX_SIZE_MB"
	// API serves the read API (/api/v1/) on `serve`, for API tokens; off by default.
	API = "AUTHAMA_API"
	// Webhooks has `serve` deliver the event feed to registered endpoints.
	Webhooks = "AUTHAMA_WEBHOOKS"
	// WebhooksAllowPrivate lets an endpoint be on a loopback or private address.
	WebhooksAllowPrivate = "AUTHAMA_WEBHOOKS_ALLOW_PRIVATE"
	// WebhooksIncludeDetails puts an operation's error text and subjects in
	// webhook payloads; off by default (audit A-SEC-12).
	WebhooksIncludeDetails = "AUTHAMA_WEBHOOKS_INCLUDE_DETAILS"
	// EventsSource picks the base of the event source URL: sange.sh or simtabi.com.
	EventsSource = "AUTHAMA_EVENTS_SOURCE"
	// MCP lets `authama mcp` serve MCP over stdio.
	MCP = "AUTHAMA_MCP"
	// ExportSaveTo is where a saved export selection goes: user or manifest.
	ExportSaveTo = "AUTHAMA_EXPORT_SAVE_TO"
	// ServeHandoff is set by a restarting `serve` for the one replacing it,
	// never by a user: "file:" and an owner-only file holding the handoff.
	ServeHandoff = "AUTHAMA_SERVE_HANDOFF"
	// KeysNewWindowDays is how many days a key stays labelled new; 0 is off.
	KeysNewWindowDays = "AUTHAMA_KEYS_NEW_WINDOW_DAYS"
	// KeysNewEvents is which key events make a key new, comma-separated.
	KeysNewEvents = "AUTHAMA_KEYS_NEW_EVENTS"
	// KeysNewUntil is how long a key stays new: window or acknowledged.
	KeysNewUntil = "AUTHAMA_KEYS_NEW_UNTIL"
	// KeysAgePills is the ageing and old thresholds, "warn,bad", as fractions
	// of a key's rotate_after_days.
	KeysAgePills = "AUTHAMA_KEYS_AGE_PILLS"
	// OwnerStore set to "file" keeps the owner's sealing key in an owner-only
	// file instead of the OS credential store (see services/owner).
	OwnerStore = "AUTHAMA_OWNER_STORE"
)

// Names returns every name authama reads, sorted.
func Names() []string {
	out := []string{
		API, AgeIdentityFile, AgeRecipient, AskpassMode, AskpassSecret, AutoPin, ConfigDir, DeployRoute,
		DevRoot, DockerCredsStore, EventsSource, ExportSaveTo, GitMode, HelloCheck, History, HistoryPermanent, KeysAgePills, KeysNewEvents, KeysNewUntil, KeysNewWindowDays,
		LogLevel, LogMaxSizeMB, LogRetentionDays, MCP, NoDotenv, Notifications,
		OldKeyMaxAgeDays, OwnerStore, ServeHandoff, SnapshotRetain, StateDir, Timezone, TokensCatalog, TokensComposerRepository, TokensConfig, TokensPaste, TokensVendorPresets,
		VMHypervisors, VMMultiplex, VMPruneGone, VMRepin, WebAddr, WebAutoRestart, WebBasePath, WebMenuExport, WebPort, WebRememberDays, Webhooks, WebhooksAllowPrivate,
		WebhooksIncludeDetails,
	}
	sort.Strings(out)
	return out
}

// Getenv is an environment lookup. nil means os.Getenv.
type Getenv func(string) string

// Get returns the variable's value ("" when it is unset or empty).
func Get(get Getenv, name string) string {
	v, _ := Source(get, name)
	return v
}

// Source is Get that also says which variable supplied the value: name when
// it is set and non-empty, "" otherwise.
func Source(get Getenv, name string) (value, from string) {
	if get == nil {
		get = os.Getenv
	}
	if v := get(name); v != "" {
		return v, name
	}
	return "", ""
}

// IsSet reports whether the variable is present in the environment, even as
// an empty string. The .env and authama.json loaders use it, so a value a user
// exported is never replaced by one from a file.
func IsSet(lookup func(string) (string, bool), name string) bool {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	_, ok := lookup(name)
	return ok
}

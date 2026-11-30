package cli

import (
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/sangehq/authama/src/internal/brand"
)

// The command surface, checked against the implementation it was ported from.
//
// Transcribed from the v1 CLI, which declared every flag inline. This is the "same flags" half of the parity
// definition the matrix header uses, and it is the thing most at risk in a CLI
// port: a verb quietly renamed, a flag dropped in translation, a shorthand that
// silently changed meaning. None of that shows up in a service-level test.
//
// The table is checked in BOTH directions. A v1 flag that is missing fails;
// a Go verb or flag with no v1 counterpart fails too, unless it is listed in
// `goOnly` with the deviation that authorises it. So the surface cannot widen
// without someone writing down why.

// v1Surface is verb -> the long flags v1 declared on it. Subcommands are
// spelled "parent child". Verbs with no flags map to an empty slice.
var v1Surface = map[string][]string{
	"version":   {},
	"tui":       {},
	"recover":   {},
	"doctor":    {"fix", "json"},
	"init":      {"force", "backup"},
	"migrate":   {"force"},
	"import":    {"dry-run", "force"},
	"reconcile": {"dry-run", "passphrase", "no-passphrase", "no-pin"},
	"diff":      {},
	"keygen":    {"passphrase", "no-passphrase", "force", "no-pin"},
	"deploy":    {},
	"list":      {"profile", "provider", "type", "tag"},
	"view":      {},
	"load":      {},
	"rotate":    {"allow-unverified", "passphrase", "no-passphrase"},
	"rollback":  {},
	"expiry":    {},
	"providers": {"export", "force"},
	"net":       {},
	"validate":  {},
	"audit":     {"notify"},
	"bundle":    {"recipient", "output"},
	"restore":   {"identity"},

	"config check":  {},
	"config render": {"dry-run"},
	"config show":   {},

	"profile add":    {"shared", "key-name"},
	"profile edit":   {"key-scope", "key-name"},
	"profile delete": {"revoke"},

	"host add":    {"hostname", "user", "port", "provider", "token-env", "key-name", "tag"},
	"host edit":   {"hostname", "user", "port", "provider", "token-env", "key-name"},
	"host delete": {"revoke"},

	"notify install": {},
	"notify test":    {},

	"snapshots list":    {},
	"snapshots restore": {},
	"snapshots prune":   {"keep"},

	"knownhosts init": {"all", "force"},
	"knownhosts pin":  {"all", "port", "yes"},
}

// v1Dropped names every v1 flag deliberately NOT carried into Go, with
// the decision that removed it.
//
// It exists because omission is invisible. v1Surface is a transcription, and
// the check below can only compare what was transcribed - so a flag left out of
// it is unverified in both directions at once: nothing notices it is gone, and
// nothing notices if it comes back. --user was recorded that way, as a comment
// next to a shortened list, which documents the decision for a reader and
// asserts nothing. Listing it here makes the removal a checked fact.
var v1Dropped = map[string]string{
	"knownhosts init --user": "D4: there is one trust store now, not one per profile " +
		"plus the user's, so there is nothing left for the flag to select",
}

// v1RemovedVerbs names every v1 verb deliberately removed from Go, with the
// decision. Each must be absent from the visible tree; a hidden stub that says
// where the feature went is allowed.
var v1RemovedVerbs = map[string]string{
	"tui": "removed 2026-11-06 by owner decision: the web UI is the interactive surface. " +
		"The hidden stub that pointed at `serve` was removed 2026-11-07 with the other deprecated names",
}

// goOnly names every verb and flag with no v1 counterpart, against the
// deviation that authorises it. An entry here is a decision someone made; an
// addition without one is a test failure.
var goOnly = map[string]string{
	"logs":                      "owner, 2026-11-22: authama.log, every command, web action, job, file change and sign-in, redacted",
	"logs export":               "owner, 2026-11-22: the log's records as JSON lines, for a report",
	"logs path":                 "owner, 2026-11-22: where authama.log is",
	"logs level":                "owner, 2026-11-22: log.level from the terminal",
	"logs retention":            "owner, 2026-11-22: log.retention_days from the terminal",
	"serve browsers":            "owner, 2026-11-22: the browsers the web UI remembers after a link sign-in",
	"serve browsers forget":     "owner, 2026-11-22: sign a remembered browser out for good",
	"settings timezone":         "owner, 2026-11-22: the zone every time is shown in",
	"settings timezone show":    "owner, 2026-11-22: the zone in use and the time there",
	"settings timezone set":     "owner, 2026-11-22: set display.timezone, checked against the IANA zones",
	"settings timezone list":    "owner, 2026-11-22: search the IANA zones",
	"settings set":              "owner, 2026-11-11: edit a setting from the web UI's Settings page or the terminal, previewed",
	"settings unset":            "owner, 2026-11-11: send a setting back to its default",
	"settings backup-key":       "owner, 2026-11-11: make and set up an age key so a job's backup check can be fixed in one step",
	"history reset":             "owner, 2026-11-11: start the history again, moving history.db and audit.log aside (kept); refused while history.permanent is on",
	"checklist":                 "owner, 2026-11-08: a checklist for every revocable item, of where it is used and what is left to rotate or revoke it",
	"checklist show":            "owner, 2026-11-08: one item's checklist, with the command for each step left",
	"checklist tick":            "owner, 2026-11-08: tick a step authama cannot check (the issuer, a copy in CI)",
	"checklist untick":          "owner, 2026-11-08: undo a tick",
	"checklist revoking":        "owner, 2026-11-08: a token has no revoked state, so its revocation checklist starts when asked",
	"notify send":               "go-notifykit - the notify verbs every Simtabi Go program shares",
	"notify ping":               "go-notifykit - hand a notification to the running web UI",
	"notify doctor":             "go-notifykit - whether desktop notifications work here, and why not",
	"events":                    "D1 - every change seen to a tracked file under ~/.ssh, the config home or a token file",
	"export":                    "exports - any list as CSV, TSV, JSON, YAML, a PHP or JS array, Markdown or HTML, filtered, the web UI's Export page at the command line",
	"export selections":         "exports - selections saved by name, in the user's store or the manifest's",
	"export selections list":    "exports",
	"export selections show":    "exports",
	"export selections save":    "exports",
	"export selections delete":  "exports",
	"export schedule":           "exports - saved selections written to a folder by a daily job",
	"export schedule add":       "exports",
	"export schedule list":      "exports",
	"export schedule remove":    "exports",
	"export schedule run":       "exports",
	"export schedule install":   "exports",
	"export schedule uninstall": "exports",
	"man":                       "D1 - the help of every command as section-1 manual pages",
	"key":                       "D1 - key add/list/delete, the dangling-key lifecycle v1 had no verb for",
	"key add":                   "D1",
	"key list":                  "D1",
	"key delete":                "D1",
	"show":                      "D1 - reconciles manifest, key files, rendered config and trust store in one view",
	"clean":                     "D1 - prunes stale pins and records left by deletions",

	"deploy --direct":             "owner, 2026-11-22: deploy reaches a host through its alias and the managed config; --direct connects to the manifest's hostname as before",
	"rotate --direct":             "owner, 2026-11-22: as deploy --direct, for the rotation's deploy, verify and removal",
	"rollback --direct":           "owner, 2026-11-22: as deploy --direct, for the rollback's deploy and verify",
	"bundle --sign-key":           "owner, 2026-11-22: P-06 signed bundles; writes <bundle>.sig with ssh-keygen -Y sign",
	"restore --require-signature": "owner, 2026-11-22: P-06; refuse a bundle not signed by a trusted signer",
	"restore --signers":           "owner, 2026-11-22: P-06; the allowed_signers file restore trusts, else bundle_signers",
	"rotate --force":              "owner, 2026-11-12: a forced rotation replaces on this computer each key that cannot be rotated in place, to deploy afterwards",
	"api":                         "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": the read API's tokens",
	"api token":                   "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": make, list and revoke API tokens",
	"api token create":            "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": an API token, shown once, kept as its hash",
	"api token list":              "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": API tokens, never the tokens",
	"api token revoke":            "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": an API token stops working at once",
	"webhook":                     "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": the event feed sent to your endpoints",
	"webhook add":                 "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": an endpoint, its whsec_ secret shown once",
	"webhook list":                "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": endpoints and delivery state",
	"webhook remove":              "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": forget an endpoint",
	"webhook enable":              "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": resume an endpoint",
	"webhook disable":             "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": pause an endpoint",
	"webhook test":                "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": send one test event",
	"webhook deliver":             "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": send what is due by hand",
	"mcp":                         "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": MCP over stdio, read-only tools",
	"api token create --expires":  "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": days until the token expires",
	"api token list --json":       "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": the list as JSON",
	"webhook add --event":         "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": event type prefixes an endpoint is sent",
	"webhook list --json":         "owner, 2026-11-12: \"add support for rest api + events + webhooks + mcp securely ... most features are off by default\": the list as JSON",
	"rotate --failed":             "owner, 2026-11-12: runs again the keys the last rotation or dry run left, as the summary's re-run line says",
	"init --no-backup":            "owner, 2026-11-14 (review R-BUG-02): init --force keeps a backup by default; this keeps none",
	"init --yes":                  "owner, 2026-11-14 (review R-BUG-02): init --force asks at a terminal; this skips the question",
	"rotate --evict-old":          "review R-BUG-12, 2026-11-14: a rotation stops while the predecessor in old/ still logs in somewhere; this evicts it (takes it off those hosts, then drops it) - owner 2026-11-16, force-evict redesign",
	"rotate --keep-old":           "owner, 2026-11-16 (force-evict redesign): --force evicts the previous key by default; this keeps it",
	"rotate --check":              "owner, 2026-11-11: a dry run that tests each key's rotation (servers answer, the current key logs in) and changes nothing",
	"doctor --strict":             "settings - CI gate: escalates every dangling-key state to fatal",
	"list --csv":                  "exports - every host as CSV, the columns the web UI downloads",
	"audit --csv":                 "exports - every key's deployments as CSV, the columns the web UI downloads",

	"snapshots list --csv": "exports - every snapshot as CSV, the columns the web UI downloads",

	// The key lifecycle: a lifetime per key or by default, and revocation that
	// keeps the key declared. v1 had neither.
	"key lifetime":      "key lifecycle - set a key's rotate_after_days and count its expiry again",
	"owner":             "owner binding - a PIN, and a seal over the state files bound to this account and machine",
	"owner status":      "owner binding - whether the home is bound, where the key is, whether a PIN is set",
	"owner init":        "owner binding - keep a sealing key in the OS store and seal the state files",
	"owner verify":      "owner binding - name the state files changed outside authama",
	"owner reseal":      "owner binding - accept outside changes and seal them",
	"owner forget":      "owner binding - remove the key, seal and PIN",
	"owner pin":         "owner binding - the PIN's lifecycle",
	"owner pin set":     "owner binding - set or change the PIN",
	"owner pin reset":   "owner binding - replace a forgotten PIN by proving the OS account",
	"owner pin remove":  "owner binding - turn the PIN off",
	"owner fingerprint": "owner binding - fingerprint unlock through fprintd",
	"key adopt":         "key layout - manage a key where it already is in ~/.ssh",
	"key root":          "key layout - show or move the directory under ~/.ssh holding the profile directories",
	"key root --yes":    "key layout",

	// The naming rules: how servers and keys are named, and generating the
	// next server's alias. v1 named keys one fixed way and every alias by hand.
	"naming":                        "naming - the rules servers and keys are named by",
	"naming show":                   "naming - the rules in effect and each profile's code",
	"naming check":                  "naming - the hosts whose alias breaks the rules",
	"naming check --strict":         "naming",
	"naming set":                    "naming - the alias template, allowed envs and roles, enforcement",
	"naming set --alias":            "naming",
	"naming set --envs":             "naming",
	"naming set --roles":            "naming",
	"naming set --enforce":          "naming",
	"naming key-template":           "naming - how new keys are named, keeping existing keys' names",
	"naming key-template --yes":     "naming",
	"host add --env":                "naming - with no alias, the environment the generated alias names",
	"host add --role":               "naming - with no alias, the role the generated alias names",
	"profile add --code":            "naming - the organisation's code name, the first part of its servers' aliases",
	"profile edit --code":           "naming",
	"naming set --profile":          "naming - one profile's own rules, over the manifest's",
	"naming set --start":            "naming - number from 00 or 01",
	"naming set --code-fallback":    "naming - the code of a profile with none",
	"naming key-template --profile": "naming",
	"repair":                        "repair - find and fix what is wrong with the home, ~/.ssh and the token files",
	"reset":                         "factory reset - move the home aside, kept, and start again",
	"key lifetime --default":        "key lifecycle - the lifetime every key without its own inherits",
	"key lifetime --clear":          "key lifecycle - drop a key's own lifetime",
	"key lifetime --yes":            "key lifecycle",
	"key revoke":                    "key lifecycle - remove a key from every target, never deploy it again",
	"key revoke --reason":           "key lifecycle - why, recorded with the revocation",
	"key revoke --yes":              "key lifecycle",
	"key ack":                       "key recency (R-FEAT-01) - clear the new label on keys you have seen",
	"key ack --all":                 "key recency",
	"key ack --category":            "key recency",
	"key list --json":               "key recency - each key with its events, ages, is_new and pill",
	"key list --new":                "key recency - only the keys labelled new",

	// Categories group profiles under profiles/<category>/ with one Include per
	// category. v1 had only the flat layout.
	// Bulk key work: rotate a selection instead of one key at a time, and
	// rebuild public keys from their private key or 1Password item.
	"rotate --all":             "bulk rotation - every key a host uses",
	"rotate --category":        "bulk rotation - every key in a category's profiles",
	"rotate --dry-run":         "bulk rotation - list the batch, change nothing",
	"key regen-pub":            "rebuild .pub files from the private key or the 1Password item",
	"key regen-pub --all":      "regen-pub - every key",
	"key regen-pub --category": "regen-pub - every key in a category",
	"key regen-pub --dry-run":  "regen-pub - report only",
	"key regen-pub --yes":      "confirm-before-changing",

	// Reserved keys (0.1.4): keep a loose ~/.ssh key on purpose.
	"key reserve":           "reserved keys - keep a loose key on purpose",
	"key reserve --for":     "reserved keys - what it is kept for",
	"key reserve --note":    "reserved keys - a note",
	"key reserve --dry-run": "reserved keys - report only",
	"key reserve --yes":     "confirm-before-changing",
	"key unreserve":         "reserved keys - drop the reservation",
	"key unreserve --yes":   "confirm-before-changing",

	// Git remote modes (3.4.0): profile SSH by default, plain SSH or HTTPS on demand,
	// switched per checkout with an ls-remote check before origin is rewritten.
	"git":                   "git remote modes - group",
	"git status":            "git remote modes - each checkout's mode, owner and profile",
	"git use":               "git remote modes - point origin at profile, ssh or https",
	"git use --mode":        "git remote modes - the mode when not given as the first argument",
	"git use --profile":     "git remote modes - override the owner-to-profile mapping",
	"git use --dry-run":     "git remote modes - show the rewrite, touch nothing",
	"git use --yes":         "confirm-before-changing",
	"git use --json":        "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): authama's view of the checkouts it would switch",
	"git resolve":           "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): how owner/repo would be reached, read-only",
	"git clone":             "owner, 2026-11-22: \"git committing ssh\" with git-over-SSH remote management: clone through the profile's alias",
	"git sign":              "owner, 2026-11-22: SSH commit signing per profile and per directory (gpg.format ssh, allowed_signers, includeIf)",
	"git sign set":          "owner, 2026-11-22: set a profile's git identity and signing in the manifest, then apply",
	"git sign apply":        "owner, 2026-11-22: render fragments, allowed_signers and the managed includeIf block",
	"git sign status":       "owner, 2026-11-22: which identity each profile and checkout commits as, read-only",
	"git sign use":          "owner, 2026-11-22: make one checkout commit as a profile wherever it is",
	"git sign verify":       "owner, 2026-11-22: check recent commits' signatures against allowed_signers",
	"setup":                 "owner, 2026-11-22: import and export ssh, tokens etc - a secrets-free document and an encrypted full export",
	"setup export":          "owner, 2026-11-22: write the setup document, or with --encrypt the passphrase-encrypted full export",
	"setup import":          "owner, 2026-11-22: merge either into this home with a preview and --on-conflict keep|replace|fail",
	"export pack":           "owner, 2026-11-22: the web UI's Export / Import picker at a terminal - any exports, chosen by part, in one zip",
	"structure":             "owner, 2026-11-22: a watcher that detects ~/.ssh changes and moves keys into the expected structure, once approved",
	"structure list":        "owner, 2026-11-22: the suggested moves, never carried out unasked",
	"structure check":       "owner, 2026-11-22: scan for changes and refresh suggestions; what the background job runs",
	"structure diagram":     "owner, 2026-11-24: draw ~/.ssh as a labelled tree, as Help → SSH folder diagram shows it",
	"structure approve":     "owner, 2026-11-22: preview then carry out approved moves, backed up and in history",
	"structure dismiss":     "owner, 2026-11-22: hide a suggestion the owner means to leave",
	"structure install":     "owner, 2026-11-22: the optional background check (launchd, systemd user timer, Scheduled Task)",
	"structure uninstall":   "owner, 2026-11-22: remove the background check",
	"git resolve --mode":    "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): the mode, as git use",
	"git resolve --profile": "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): the profile instead of the owner's mapping",
	"git resolve --json":    "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): profile, mode, url, hostAlias, keyFingerprint",
	"companion":             "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): the group a companion tool asks",
	"companion info":        "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): the capability handshake",
	"companion info --json": "owner, 2026-11-12: \"Yes, build them\" (sange's companion contract v1, companion-authama.md section 3): name, version, contractVersions, capabilities, configHome, stateHome",

	// Devboxes (3.4.0): a VM's address comes from its hypervisor at connect time.
	"vm":                  "devboxes - group",
	"vm list":             "devboxes - every hypervisor's VMs and the host using each",
	"vm add":              "devboxes - add a VM as a host",
	"vm add --hypervisor": "devboxes - which hypervisor",
	"vm add --vm":         "devboxes - the VM's name",
	"vm add --user":       "devboxes - guest user",
	"vm add --key-name":   "devboxes - key override, as host add",
	"vm add --yes":        "confirm-before-changing",
	"vm docker-context":   "devboxes - Docker context ssh://<alias>",

	// VM upkeep (0.1.3): keep VM hosts in line with their hypervisors, and
	// adopt a loose key onto a VM.
	"vm sync":                       "vm-sync - reconcile VM hosts with their hypervisors",
	"vm sync --dry-run":             "vm-sync - show the plan only",
	"vm sync --yes":                 "confirm-before-changing",
	"vm sync --quiet":               "vm-sync - quiet when nothing changed, for a schedule",
	"vm sync --repin":               "vm-sync - replace a changed guest host key pin",
	"vm sync --no-probe":            "vm-sync - ask the hypervisors only, connect to no guest",
	"vm sync --install-schedule":    "vm-sync - daily job with launchd, systemd/cron or Task Scheduler",
	"vm sync --remove-schedule":     "vm-sync - remove the daily job",
	"vm adopt-key":                  "vm-sync - adopt a loose keypair onto a VM host",
	"vm adopt-key --hypervisor":     "vm-sync - which hypervisor",
	"vm adopt-key --vm":             "vm-sync - the VM's name",
	"vm adopt-key --user":           "vm-sync - guest user",
	"vm adopt-key --key-name":       "vm-sync - the key's name in the profile",
	"vm adopt-key --move":           "vm-sync - move rather than copy the loose files",
	"vm adopt-key --docker-context": "vm-sync - also make the Docker context",
	"vm adopt-key --dry-run":        "vm-sync - show the plan only",
	"vm adopt-key --yes":            "confirm-before-changing",
	"doctor --dry-run":              "vm-sync - show what --fix would do",
	"doctor --yes":                  "confirm-before-changing",

	// Exports (3.4.0): copies for tools that cannot read the split config. Neither
	// touches ~/.ssh; both refuse a file `config render` owns as their target.
	"config export":              "exports - the config as one file for another tool",
	"config export --flat":       "exports - every host inline, absolute paths, no Include",
	"config export --out":        "exports - target file, or - for stdout",
	"config adopt":               "review R-BUG-09 (2026-11-16): move hand-written Host blocks that duplicate managed hosts out of ~/.ssh/config, the migration for homes imported before import adopted its blocks",
	"config adopt --dry-run":     "review R-BUG-09: show the blocks and the diff only",
	"config adopt --yes":         "confirm-before-changing",
	"termius":                    "exports - group for the Termius app",
	"termius keys":               "exports - Termius key label per host; copy one host's private key to the clipboard",
	"termius keys --include-git": "exports - also list git hosts",
	"termius keys --print":       "exports - print the key instead of copying, with a stderr warning",
	"termius keys --clear":       "exports - empty the clipboard",
	"history":                    "history - the operation history in log/history.db",
	"history --host":             "history - filter by host alias",
	"history --profile":          "history - filter by profile",
	"history --key":              "history - filter by key",
	"history --since":            "history - lower time bound",
	"history --until":            "history - upper time bound",
	"history --command":          "history - filter by command or command group",
	"history --source":           "history - filter by cli, tui, web or backfill",
	"history --limit":            "history - cap the number listed",
	"history --json":             "history - one JSON object per operation",
	"history show":               "history - one operation, its events and its manifest diff",
	"serve":                      "web UI - the read-only pages in internal/web",
	"serve --addr":               "web UI - listen address, host or host:port",
	"serve --port":               "web UI - listen port; pinned when given",
	"serve --allow-remote":       "web UI - permit a non-loopback bind",
	"serve --allow-host":         "web UI - extra Host header for a proxy",
	"serve --read-only":          "web UI - serve no route that changes anything",
	"serve --no-open":            "web UI - do not open a browser",
	"serve --token-file":         "web UI - write the sign-in address to a 0600 file",
	"termius keys --clear-after": "exports - auto-clear the clipboard after a delay",

	// Cloudflare Access (3.4.0): a host reached through cloudflared, rendered by authama since
	// raw_options may not set a ProxyCommand.
	"host add --proxy":  "cloudflare access - route the host through cloudflared",
	"host edit --proxy": "cloudflare access - set the proxy (cloudflared, none = ProxyCommand none) or remove it (off)",

	// Host routes (AT-13): extra Host names, proxies and ssh options of any
	// kind, comments, route variants, create-or-update, and keeping hand edits
	// made to a managed file instead of overwriting them.
	"host add --alias":            "AT-13 - more names on the Host line (simbi-web-cf)",
	"host add --update":           "AT-13 - create-or-update: change the host if the profile has it",
	"host add --proxy-command":    "AT-13 - a ProxyCommand of the user's own, held as an argv and quoted",
	"host add --proxy-jump":       "AT-13 - ProxyJump",
	"host add --connect-timeout":  "AT-13 - ConnectTimeout",
	"host add --option":           "AT-13 - any ssh_config option OpenSSH knows, KEY=VALUE",
	"host add --section":          "AT-13 - a heading comment above the host's block",
	"host add --comment":          "AT-13 - a comment inside the host's block",
	"host edit --alias":           "AT-13 - add a name to the Host line",
	"host edit --remove-alias":    "AT-13 - take a name off the Host line",
	"host edit --proxy-command":   "AT-13 - set or remove ('') a ProxyCommand of the user's own",
	"host edit --proxy-jump":      "AT-13 - set or remove ('') ProxyJump",
	"host edit --connect-timeout": "AT-13 - set or remove (0) ConnectTimeout",
	"host edit --option":          "AT-13 - set any ssh_config option OpenSSH knows",
	"host edit --unset-option":    "AT-13 - remove an ssh option",
	"host edit --section":         "AT-13 - set or remove the heading above the block",
	"host edit --comment":         "AT-13 - set or remove the comment inside the block",
	"host variant":                "AT-13 - route variants: warp-<alias> twins sharing the host's user and key",
	"host variant set":            "AT-13 - create or update a route variant",
	"host variant remove":         "AT-13 - remove a route variant",
	"config keep-edits":           "AT-13 - take hand edits in the managed files into the manifest",
	"config tree":                 "any-layout - show the Include tree of ~/.ssh/config and the source file of each host",
	"config tree --json":          "any-layout - machine-readable Include tree",
	"config render --force":       "AT-13 - render over hand edits, after backing the files up",
	"host edit --tag":             "G7 - replace a host's tags; nothing else could take one off",
	"host edit --untag":           "G7 - remove one tag from a host",

	// Compact host specs (unreleased): add-or-update one host or many from
	// `<alias> <host>[:port] <user> [role]`.
	"host apply": "host specs - upsert hosts from compact specs, a file or JSON",

	"profile add --category":     "categories - file a new profile under profiles/<category>/",
	"profile add --key-scope":    "G8 - the --key-scope profile edit takes; --shared is its shorthand",
	"profile edit --shared":      "G8 - the shorthand profile add takes, so the two commands match",
	"profile add --key-comment":  "G11 - ssh-keygen -C template for the profile's keys",
	"profile edit --key-comment": "G11 - set or clear (\"\") the profile's key_comment",
	"profile edit --category":    "categories - move a profile's keys and records under profiles/<category>/",

	// Confirmation and safety flags. v1 prompted; the Go verbs take an
	// explicit --yes so they are usable from a script, and refuse to destroy key
	// material without a backup path.
	// Every verb that changes ~/.ssh now confirms first when there is a terminal
	// to ask at, and --yes is how a script says "go ahead" explicitly rather than
	// relying on the absence of one. v1 prompted only on the destructive
	// verbs and had no flag at all.
	"reconcile --yes":                "confirm-before-changing; see confirmChange",
	"keygen --yes":                   "confirm-before-changing; also answers the per-key overwrite prompts",
	"import --yes":                   "confirm-before-changing",
	"deploy --yes":                   "confirm-before-changing",
	"clean --yes":                    "confirm-before-changing",
	"config render --yes":            "confirm-before-changing",
	"knownhosts init --yes":          "confirm-before-changing",
	"migrate --yes":                  "confirm-before-changing",
	"notify install --yes":           "confirm-before-changing",
	"keygen --no-key-backup":         "refuses to destroy key material unless told; no v1 counterpart",
	"rotate --yes":                   "confirmation flag",
	"rollback --yes":                 "confirmation flag",
	"restore --yes":                  "confirmation flag",
	"owner forget --confirm":         "audit A-SEC-08 (2026-11-16): the typed word that clears a sealing key left in the OS store",
	"restore --allow-risky-options":  "audit A-SEC-13 (2026-11-16): restore a bundle whose manifest sets risky SSH options, refused without it",
	"snapshots restore --yes":        "confirmation flag",
	"profile delete --yes":           "confirmation flag",
	"profile delete --purge":         "D1 - removes the key files, not just the manifest entry",
	"profile delete --no-key-backup": "as keygen",
	"host delete --yes":              "confirmation flag",
	"host delete --purge":            "D1",
	"host delete --no-key-backup":    "as keygen",

	"bundle --keep":          "retention for the encrypted bundles",
	"clean --dry-run":        "D1",
	"clean --adopt":          "D1",
	"rotate --no-key-backup": "as keygen",

	// The token group (4.0.0): auth-token-manager's CLI, ported. Each verb is
	// one of its flags-as-actions; see docs/tools/tokens.md for the mapping.
	"token list":                      "tokens - atm --list: what the credential files hold, masked",
	"token list --json":               "tokens - atm --list --json",
	"token list --reveal":             "tokens - atm --show-secrets",
	"token list --yes":                "tokens - atm --yes: reveal without asking",
	"token list --target":             "tokens - atm --target",
	"token list --project":            "tokens - atm --project",
	"token set":                       "tokens - atm --add",
	"token set --target":              "tokens - atm --target",
	"token set --service":             "tokens - atm --service",
	"token set --server":              "tokens - atm --host, renamed: ssh's --host is a host alias, not a server",
	"token set --username":            "tokens - atm --username",
	"token set --scope":               "tokens - atm --scope",
	"token set --project":             "tokens - atm --project",
	"token set --creds-store-mode":    "tokens - docker credential stores: docker login or refuse (security fix)",
	"token delete":                    "tokens - atm --remove",
	"token delete --project":          "tokens - atm --project",
	"token delete --yes":              "tokens - confirmation at a terminal, as every ssh delete asks",
	"token copy":                      "tokens - atm --copy",
	"token copy --project":            "tokens - atm --project",
	"token apply":                     "tokens - atm's default action: resolve the config and write the files",
	"token apply --config":            "tokens - atm --config",
	"token apply --target":            "tokens - atm --target",
	"token apply --project":           "tokens - atm --project",
	"token apply --source":            "tokens - atm --source",
	"token apply --exports":           "tokens - atm --env, renamed so env is not a verb with two meanings",
	"token apply --dry-run":           "tokens - atm --stdout, masked; named like reconcile --dry-run and host apply --dry-run",
	"token apply --no-env-hint":       "tokens - atm --no-env-hint",
	"token apply --creds-store-mode":  "tokens - docker credential stores: docker login or refuse (security fix)",
	"token examples":                  "tokens - atm --template",
	"token examples --project":        "tokens - atm --template --project",
	"token examples --target":         "tokens - atm --target",
	"token examples --json":           "tokens - atm --template --stdout, masked JSON",
	"token init":                      "tokens - atm --init",
	"token init --target":             "tokens - atm --init --target",
	"settings":                        "settings - user settings (authama.json + .env), named apart from ssh config",
	"settings path":                   "settings - where the config home, state home, .env and authama.json are",
	"settings path --json":            "settings",
	"settings show":                   "settings - the settings file as validated",
	"settings show --effective":       "settings - every setting with its effective value and source",
	"settings show --json":            "settings",
	"settings validate":               "settings - check authama.json against the schema and .env for malformed lines",
	"settings init":                   "settings - write a starter authama.json",
	"settings init --force":           "settings",
	"token providers":                 "tokens - atm --services, plus the catalog's known registries and git hosts",
	"token audit":                     "tokens - atm --doctor",
	"token audit --config":            "tokens - atm --config with --doctor",
	"token audit --target":            "tokens - atm --target with --doctor",
	"token audit --project":           "tokens - atm --project with --doctor",
	"token import":                    "tokens - move an auth-token-manager (or any named) config to tokens.json",
	"token import --dry-run":          "tokens - check the config parses and where it would go, as ssh import --dry-run",
	"token show":                      "tokens - one entry of token list in full (new: a complete token manager inspects one entry)",
	"token show --project":            "tokens - atm --project",
	"token show --json":               "tokens - as token list --json, one object",
	"token show --reveal":             "tokens - atm --show-secrets, for one entry",
	"token show --yes":                "tokens - reveal without asking, as token list --yes",
	"token status":                    "tokens - new: config in use, file paths, modes, counts and unset variables, read-only",
	"token status --config":           "tokens - atm --config",
	"token status --project":          "tokens - atm --project",
	"token status --json":             "tokens - machine-readable status",
	"token shell-aliases":             "tokens - atm-aliases: the atm shell aliases",
	"token composer-repo":             "tokens - add a vendor's Composer repository to a project's composer.json through composer config (owner 2026-11-30)",
	"token paste":                     "tokens - save the http-basic credential a vendor's pasted auth.json names (owner 2026-11-30)",
	"token shell-aliases --install":   "tokens - atm-aliases install",
	"token shell-aliases --uninstall": "tokens - atm-aliases remove",
	"token shell-aliases --print":     "tokens - atm-aliases print",
	"token shell-aliases --file":      "tokens - atm-aliases --file",
	"token shell-aliases --login":     "tokens - atm-aliases --login",
	"token shell-aliases --no-backup": "tokens - atm-aliases --no-backup",
	"token shell-aliases --quiet":     "tokens - atm-aliases --quiet",

	// AT-14: purpose keys under tools/<tool>/, a services catalog, and
	// structure classification with optional auto-apply rules. Git signing
	// path updates are handed off to sange; authama does not write gitconfig.
	"structure classify":                "AT-14 - classify purpose keys and leftover copies, optionally as a dry-run plan",
	"structure classify --json":         "AT-14",
	"structure classify --dry-run":      "AT-14 - print the plan; write nothing",
	"structure rules":                   "AT-14 - remembered purpose-classification rules",
	"structure rules list":              "AT-14",
	"structure rules list --json":       "AT-14",
	"structure rules add":               "AT-14 - store a rule",
	"structure rules add --profile":     "AT-14",
	"structure rules add --name":        "AT-14",
	"structure rules add --comment":     "AT-14",
	"structure rules add --fingerprint": "AT-14",
	"structure rules add --tool":        "AT-14",
	"structure rules add --kind":        "AT-14",
	"structure rules add --auto":        "AT-14 - later identical suggestions may be applied (off by default)",
	"structure rules add --yes":         "confirm-before-changing",
	"structure rules set":               "AT-14 - turn auto-apply on or off",
	"structure rules set --auto":        "AT-14",
	"structure rules set --yes":         "confirm-before-changing",
	"structure rules remove":            "AT-14",
	"structure rules remove --yes":      "confirm-before-changing",
	"tool":                              "AT-14 - tool keys under tools/<tool>/",
	"tool list":                         "AT-14",
	"tool list --json":                  "AT-14",
	"tool show":                         "AT-14",
	"tool status":                       "AT-14",
	"tool status --json":                "AT-14",
	"service":                           "AT-14 - reachability services and read-only health checks",
	"service list":                      "AT-14",
	"service list --json":               "AT-14",
	"service show":                      "AT-14",
	"service health":                    "AT-14 - read-only; never starts a tunnel or changes WARP",
	"service health --json":             "AT-14",
	"service status":                    "AT-14 - alias of health",
	"service status --json":             "AT-14",
	"service add":                       "AT-14 - catalog entry in defaults.services",
	"service add --kind":                "AT-14",
	"service add --binary":              "AT-14",
	"service add --label":               "AT-14",
	"service edit":                      "AT-14",
	"service edit --kind":               "AT-14",
	"service edit --binary":             "AT-14",
	"service edit --label":              "AT-14",
	"service remove":                    "AT-14",
	"service remove --yes":              "confirm-before-changing",
	"host add --service":                "AT-14 - attach a reachability service to the host",
	"host edit --service":               "AT-14 - attach a reachability service",
	"host edit --remove-service":        "AT-14 - detach a reachability service",
	"host variant set --service":        "AT-14 - attach a reachability service to the variant",
	"host variant set --remove-service": "AT-14 - detach a reachability service from the variant",
}

// walk collects the tree as "parent child" -> long flag names. The ssh group
// is walked as if its verbs were top-level, which they were in v1 and still
// are as hidden spellings: v1's "config check" is "ssh config check" now.
func walk(c *cobra.Command, prefix string, out map[string][]string) {
	for _, sub := range c.Commands() {
		if sub.Hidden || sub.Name() == "help" || sub.Name() == "completion" {
			continue
		}
		if !c.HasParent() && sub.Name() == sshGroup {
			walk(sub, prefix, out)
			continue
		}
		name := strings.TrimSpace(prefix + " " + sub.Name())
		var flags []string
		sub.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.Name != "help" {
				flags = append(flags, f.Name)
			}
		})
		sort.Strings(flags)
		out[name] = flags
		walk(sub, name, out)
	}
}

func TestTheCommandSurfaceMatchesTheOneItReplaced(t *testing.T) {
	got := map[string][]string{}
	walk(newRootCmd(), "", got)

	// Groups exist only to hold subcommands; v1 had them as sub-apps
	// with no flags of their own.
	groups := map[string]bool{"config": true, "profile": true, "host": true,
		"notify": true, "snapshots": true, "knownhosts": true, "key": true, "token": true}

	// 1. Everything v1 had, Go still has - verb and flag.
	for verb, want := range v1Surface {
		if why, removed := v1RemovedVerbs[verb]; removed {
			if _, present := got[verb]; present {
				t.Errorf("%q is listed as removed (%s) but is visible in the Go tree", verb, why)
			}
			continue
		}
		have, ok := got[verb]
		if !ok {
			t.Errorf("%q is in v1's CLI and gone from the Go tree", verb)
			continue
		}
		for _, f := range want {
			if !contains(have, f) {
				t.Errorf("%s: --%s was declared in v1 and is missing here (have: %v)", verb, f, have)
			}
		}
	}

	// 2. Nothing widened without a written reason.
	for verb, flags := range got {
		if groups[verb] {
			continue
		}
		known, inV1 := v1Surface[verb]
		if !inV1 {
			if _, allowed := goOnly[verb]; !allowed {
				t.Errorf("%q has no v1 counterpart and no entry in goOnly; "+
					"add the deviation that authorises it", verb)
			}
			continue
		}
		for _, f := range flags {
			if contains(known, f) {
				continue
			}
			if _, allowed := goOnly[verb+" --"+f]; !allowed {
				t.Errorf("%s: --%s is not in v1 and has no entry in goOnly; "+
					"add the deviation that authorises it", verb, f)
			}
		}
	}

	// 3. goOnly is the record of why each addition exists, so it must not carry
	//    entries for things that are not there. An unused allowlist entry is
	//    silently ignored - three sat here claiming a --no-passphrase that was
	//    dropped in the 2.0.0 rewrite, and docs/features.md documented it because
	//    this table said it existed.
	present := map[string]bool{}
	for verb, flags := range got {
		present[verb] = true
		for _, f := range flags {
			present[verb+" --"+f] = true
		}
	}
	for entry := range goOnly {
		if !present[entry] {
			t.Errorf("goOnly has an entry for %q, which does not exist. "+
				"Remove it: an unused justification reads as documentation of a real flag.", entry)
		}
	}

	// 4. A dropped flag stays dropped, and every drop is a recorded decision.
	//    Both halves matter: re-adding one silently would undo the design change
	//    that removed it, and an entry here for a flag that is present would mean
	//    the record and the tree disagree about what the tool does.
	for entry, why := range v1Dropped {
		if present[entry] {
			t.Errorf("%q is listed in v1Dropped (%s) but exists in the Go tree. "+
				"Either the removal was reverted, or the record is stale.", entry, why)
		}
		verb := strings.TrimSpace(strings.Split(entry, " --")[0])
		if _, ok := got[verb]; !ok {
			t.Errorf("v1Dropped names %q, whose verb %q does not exist; "+
				"the entry can no longer be checked against anything", entry, verb)
		}
	}

	// 5. Every command explains itself. A verb with no Short is invisible in
	//    `authama --help`, which is the only place most users look.
	var noShort []string
	var check func(c *cobra.Command, prefix string)
	check = func(c *cobra.Command, prefix string) {
		for _, sub := range c.Commands() {
			if sub.Hidden || sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			name := strings.TrimSpace(prefix + " " + sub.Name())
			if strings.TrimSpace(sub.Short) == "" {
				noShort = append(noShort, name)
			}
			sub.LocalFlags().VisitAll(func(f *pflag.Flag) {
				if f.Name != "help" && strings.TrimSpace(f.Usage) == "" {
					noShort = append(noShort, name+" --"+f.Name)
				}
			})
			check(sub, name)
		}
	}
	check(newRootCmd(), "")
	if len(noShort) > 0 {
		sort.Strings(noShort)
		t.Errorf("these carry no description and so are undocumented in --help: %v", noShort)
	}
}

// pflag reads the first `backticked` word of a flag's usage as the value's name,
// so "see `authama ssh providers`" printed as "--provider authama providers" in --help.
// A flag that names a value does it with a plain word instead.
func TestFlagUsageHasNoBackticks(t *testing.T) {
	var bad []string
	inspected := 0
	var check func(c *cobra.Command, prefix string)
	check = func(c *cobra.Command, prefix string) {
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			inspected++
			if strings.Contains(f.Usage, "`") {
				bad = append(bad, strings.TrimSpace(prefix+" --"+f.Name))
			}
		})
		for _, sub := range c.Commands() {
			check(sub, strings.TrimSpace(prefix+" "+sub.Name()))
		}
	}
	check(newRootCmd(), "")
	if inspected < 100 {
		t.Fatalf("inspected only %d flags; the walk is not reaching the tree", inspected)
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		t.Errorf("these flags show a backticked phrase as their value name in --help: %v", bad)
	}
}

// The root's own contract: --version answers without a manifest, and an unknown
// verb is an error rather than a silent no-op.
func TestTheRootAnswersVersionAndRejectsAnUnknownVerb(t *testing.T) {
	editHome(t)
	if out := run(t, "--version"); !strings.Contains(out, brand.Command) {
		t.Errorf("--version printed %q", out)
	}
	if _, err := runErr(t, "no-such-verb"); err == nil {
		t.Error("an unknown verb should be an error")
	}
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

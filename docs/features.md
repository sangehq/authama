# Feature catalog

The complete, tested surface of authama (Authentication Access Manager): SSH
management under `authama ssh`, auth tokens under `authama token`, and the
shared commands at the top level. SSH verbs are listed by their short name
(`reconcile` is `authama ssh reconcile`; the top-level spelling still works). Every row is exercised by the test suite:
**U** = unit tests (`go test ./...`), **E** = end-to-end smoke (`make e2e`), **F** =
per-command feature check (`make feature-check`, which exercises every command in
a sandbox). Run all three with `make test e2e feature-check`.

## At a glance

- **One manifest, reproducible `~/.ssh`.** Profiles (who you are) hold hosts
  (where you go); `reconcile` mints missing keys and renders a managed block of
  `~/.ssh/config`, leaving everything outside it alone.
- **Isolated identities.** Per-profile keys, `IdentitiesOnly`, and profile-prefixed
  aliases keep two GitHub accounts on one machine from acting as each other.
- **Key delivery.** `deploy` installs a public key through `ssh-copy-id`, `gh`,
  `glab`, a cloud provider's REST API (DigitalOcean, Hetzner, Vultr, Linode,
  Scaleway, …) or a manual paste step.
- **Safe rotation.** Staged, verified, zero-downtime `rotate` with rollback,
  expiry reminders, and snapshots of `~/.ssh` before every write.
- **Trust and reachability.** Host-key pinning (`knownhosts`), VPN-gated hosts
  (`net`), Cloudflare Access proxies, and local VMs addressed by name (`vm`).
- **Self-maintaining VM hosts.** `vm sync` (daily, or from `doctor --fix`) re-pins, re-installs keys,
  refreshes Docker contexts and drops hosts whose VM is gone, with backups; the hypervisors you use
  are configured, any other VM tool plugs in as a command driver, and `vm adopt-key` adopts a loose key; `key reserve` (or a devbox declared without a `vm`) keeps one for later.
- **Revocation checklists.** Every SSH key and auth token has a checklist of where it is used and
  what is left to rotate or revoke it (`checklist`); steps authama can check update on their own,
  the rest are ticked by hand.
- **Backups and recovery.** `age`-encrypted bundles, restore onto a new machine,
  and a break-glass `recover` script.
- **Auth tokens.** `auth.json`, `.npmrc`, Docker `config.json`,
  `.git-credentials` and `.netrc` built from environment variables, owner-only and
  atomic, with `audit` and masked listing.
- **Two front ends.** The CLI and a local web UI (`serve`, or a bare `authama`)
  that previews every change; every change lands in `history`.

The mental model: the **manifest** in `~/.config/authama/manifest.json` is the single source
of truth; `~/.ssh` is generated, reproducible output. Profiles model *identity*
(work · personal · acme · ...), not technology, and everything for an identity
lives isolated under `~/.ssh/profiles/<profile>/`, or `~/.ssh/profiles/<category>/<profile>/`
when the profile has a category.

## Home & setup

| Command | What it does | Tests |
|---|---|---|
| `init` | Create/converge the per-user homes (`~/.config/authama` for config, `~/.local/state/authama` for state): every run (re)creates the dir structure (`log/`, `snapshots/`, `.state/`) + re-asserts perms (dirs 700, secrets 600) and seeds any **missing** starter files (manifest, inventory, `.env`) - never clobbering existing ones. `providers.json` is not seeded (the shipped catalog is used unless you create your own). | U·E·F |
| `init --force` | Overwrite the seed files with fresh defaults, after copying the old ones into `~/.local/state/authama/.state/init-backup-<ts>/` (the state home). Asks first at a terminal (`-y` skips it). | U·F |
| `init --force --no-backup` | Same, keeping no copy. (`--backup` is still accepted, and deprecated: a backup is the default.) | U·F |
| `migrate [--force] [-y]` | Copy a pre-0.1.1 home (`~/.config/ssh-manager`, `%APPDATA%\ssh-manager` on Windows, `~/.config/sshmgr`, `~/.sshmgr`) into the **resolved** home and mark the old one `MIGRATED-TO-AUTHAMA.txt` (`$AUTHAMA_CONFIG_DIR` override-aware; auto-migration handles the first run on any command; this resolves the stranded both-exist case `doctor` warns about - `--force` backs up the current home and replaces it). | U |
| `settings path [--json]` | Print the config home, state home, `.env` and `authama.json` locations and whether each loaded. | U |
| `settings show [--effective] [--json]` | Print `authama.json`, or with `--effective` every setting's value and where it came from (flag, environment, `.env`, `authama.json`, default). Secret values are never printed. | U |
| `settings validate [FILE]` | Check `authama.json` (or FILE) against its schema and `.env`'s syntax and permissions; lists every problem, exit ≠0 on any. | U |
| `settings init [--force]` | Create a starter `authama.json` (only `$schema` and `version`; every setting stays at its default until you add it). With `--force` the file already there is kept beside it as `authama.json.before-reset-<time>`. | U |
| `doctor` | Verify the environment: deps, perms, agent, known_hosts, ≤1-old-key invariant, config drift, orphan/duplicate keys, alias collisions, and the modes of the token credential files (a loose one is a warning; `--strict` fails on it). Prints the **resolved home**, `~/.ssh`, and the active provider-catalog source; warns about a stranded legacy home. | U·E·F |
| `doctor --fix` | Re-assert canonical perms on every tool-managed path (`~/.ssh` tree + home secrets + token credential files), then, after one confirmation, sync VM hosts and remove stale `known_hosts` pins and the inventory records of keys that are gone. `--dry-run` lists it all. | U·F |
| `doctor --json` | Machine-readable report for scripting/monitoring. | U |
| `doctor --strict` | Exit non-zero on any warning, dangling-key states included (for CI); never reports clean when there are warnings. | U |
| `version` / `--version` | Print the version. | F |

Home resolution: `$AUTHAMA_CONFIG_DIR` if
set, else `$XDG_CONFIG_HOME/authama`, else `~/.config/authama` - the same on every
OS, Windows included. State (logs, history, snapshots, bundles) goes to
`$AUTHAMA_STATE_DIR`, else `$XDG_STATE_HOME/authama`, else
`~/.local/state/authama`. A pre-0.1.1 home is copied in on the first run. No
project-local mode. See [installation.md](installation.md) for the full layout.

## Build & verify `~/.ssh`

| Command | What it does | Tests |
|---|---|---|
| `reconcile [--no-pin] [--passphrase] [-y]` | Make `~/.ssh` match the manifest: build the profile tree, **mint missing keys**, render config, set perms, and **auto-pin each profile's `known_hosts`** for reachable hosts (`--no-pin` or `AUTHAMA_AUTO_PIN=0` to skip). Snapshots `~/.ssh` first. | U·E·F |
| `reconcile --dry-run` | Preview the plan; write nothing. | E·F |
| `keygen <profile\|host> [--no-pin] [--no-key-backup]` | Targeted key generation; warns + **skips** keys that already exist; auto-pins the affected profiles' `known_hosts` for reachable hosts. | U·E·F |
| `keygen ... --force [--yes]` | Overwrite existing keys (prompted; `~/.ssh` snapshotted first). | U·E·F |
| `keygen ... --passphrase` | Protect new keys with a passphrase (off by default, so omitting the flag is the "no" answer; prompts without echo on a TTY). | U |
| `config check` | Verify the on-disk config byte-for-byte matches a fresh render, and that no `Host` pattern is defined twice across the managed files (`DUPLICATE`); exit ≠0 on either. | U·E·F |
| `config render [-n\|--dry-run] [-y] [--force]` | Re-render config files from the manifest (one renderer, shared with `check`/`reconcile`). Refuses to overwrite lines typed into a managed file since the last render; `--force` writes over them after a backup. | U·E·F |
| `config keep-edits [-n\|--dry-run] [-y]` | Take hand edits in the managed files into the manifest (a changed host, a new name or option, a `<name>-<alias>` route variant, a new host) and render again. See [host routes](recipes/host-routes.md#hand-edits). | U·F |
| `config show [alias]` | Print resolved config, or `ssh -G` for one alias. | U·F |
| `config tree [--json]` | Show the Include tree of `~/.ssh/config` and the source file of each Host (read-only). Follows quoted paths, globs (including `**`), nested and `Host`/`Match` includes (tagged, never executing `Match exec`); missing files, cycles, overly deep includes, truncated globs and oversized files are warnings. See [SSH configs in any folder layout](reference/ssh-config-includes.md). | U·F |
| `config export --flat [--out PATH\|-]` | Write every host inline in one file, absolute paths, no `Include` (for tools that read one `ssh_config`). Never touches `~/.ssh`; refuses any target inside `~/.ssh`. | U·F |
| `export hosts --format termius [--out PATH] [--include-git] [--exclude TEXT] [--termius-groups SCHEME]` | Write a Termius CSV import (group = profile, or nested `category/profile`, `profile/env`, `category/profile/env`, or `none`; label = alias) through the export pipeline, with its filters. | U·F |
| `termius keys [ALIAS] [--clear-after DUR] [--clear] [--print] [--include-git] [--skip ALIAS]` | The CSV carries no keys: list each host's Termius key label and key path, or copy one host's private key to the clipboard (never printed unless `--print`) with the label to paste into Keychain → New Key. `--include-git` widens the list; a named git host is found without it. | U·F |
| `import [PATH] [--force] [--dry-run] [-y]` | Onboard an existing ssh setup (adopt keys + hosts) into the manifest + inventory. PATH is a config file or any folder, flat or nested: its `config` and what that Includes, a config home's `ssh/config`, or every `config` and `*.conf` up to four levels down. From another machine's copy, `~/.ssh/` identity paths resolve in that copy. Refuses to replace a non-empty manifest without `--force` (which backs it up first). | U·F |
| `diff` | Preview manifest vs. on-disk reality (config + which keys are missing/present); what `reconcile` would change. `config check` is the exit-code-only version. | U·F |

## Keys

| Command | What it does | Tests |
|---|---|---|
| `key list [selector] [--new] [--json\|--csv]` | Every key with its fingerprint, expiry, age, recency status (`new`, `current`, `ageing`, `due soon`, `overdue`, `revoked`, `retired`), the hosts using it, and its state — including keys nothing references. `--new` keeps the keys labelled new; `--json` carries each key's events and ages. See [recency](tools/key-lifecycle.md#recency-new-keys-and-ages). | U |
| `key ack [selectors...] [--category] [--all]` | Clear the new label on keys you have seen, until their next event. | U·E |
| `key regen-pub [selectors...] [--category] [--all] [--dry-run]` | Rebuild `.pub` files from the private key or the 1Password item; reports unchanged / created / rewritten / skipped. Never changes a private key. | U |
| `key add <profile> <name> [--type] [--rotate-after-days] [--host] [--passphrase]` | Declare a key on a profile and mint it. Without `--host` the key is minted **unwired**: it exists and nothing uses it, which `doctor` then reports. | U |
| `key reserve <name\|path\|profile/key> [--for] [--note] [-n] [-y]` | Keep a loose `~/.ssh` key on purpose (for a devbox you have not made yet): `doctor` lists it as reserved instead of loose. Recorded in the manifest's `reserved_keys` with the public key's fingerprint; the key file is never touched. `vm adopt-key` and `vm sync` release the reservation when they adopt it. `<profile>/<key>` keeps a declared key no host uses yet, so `doctor` stops failing on it as unwired; a host taking the key releases it. | U·E |
| `key unreserve <name\|profile/key> [-y]` | Drop a reservation; `doctor` reports the key again. | U·E |
| `key delete <profile/key>... [--category] [--all] [--purge] [--revoke] [--yes] [--no-key-backup]` | Remove the declaration and the inventory record. **Refuses while any host still resolves to the key** — a `Host` block pointing at a missing `IdentityFile` fails as a bare "Permission denied (publickey)" with nothing naming the cause. `--purge` also deletes the files, after an encrypted backup. Several keys, profiles or aliases, a `--category` or `--all` delete each key no host uses, one at a time; one that fails is named and the rest go on. | U |
| `key lifetime <profile/key> <days\|preset> [--clear]`, `key lifetime --default <days\|preset>` | How long a key lives before rotation is due: a number of days (1 to 1825) or a preset (`annual` 365, `semiannual` 180, `quarterly` 90, `monthly` 30). Counts the expiry date again from when the key was made. `--clear` inherits the default; `--default` sets it. See [key lifecycle](tools/key-lifecycle.md). | U |
| `key revoke <profile/key>... [--category] [--all] [--reason] [-y]` | Remove a key from every target it is deployed to, through each host's provider, and record its fingerprint in `revoked.json` so `deploy` and `rollback` refuse it. Names each target it could not be removed from, and exits non-zero then. The declaration, hosts and files stay. Several keys, profiles or aliases, a `--category` or `--all` revoke each minted key among them in turn. | U |
| `checklist [--open] [--json]`, `checklist show <item>` | Every key and token with its checklist: where it is used, and each step left to rotate or revoke it (targets, hosts, the private key, ssh-agent, bundles, snapshots, by-hand copies). See [checklist](tools/checklist.md). | U·E |
| `checklist tick\|untick <item> <step>`, `checklist revoking <token> [--stop]` | Tick a step authama cannot check (an issuer, a CI secret, Termius); switch a token to its revocation steps. | U·E |
| `structure list [--all] [--json]`, `structure classify`, `structure rules`, `structure check [--notify]`, `tool`, `service` | The structure watcher: keys outside the expected layout, purpose keys for `tools/<tool>/`, and leftover-copy removal, each with a suggested move and a stable id. Rules can be remembered; auto-apply is off by default. `serve` polls quickly and does a full scan every 30s. Git signing path updates go through sange. See [tools/structure.md](tools/structure.md), [tools/tools.md](tools/tools.md), [tools/services.md](tools/services.md). | U |
| `structure approve <id>... [--profile] [--name] [--plan F] [--dry-run] [-y]` | Carry out approved moves after a preview (a plan also moves a host or a declared key into another profile: `host P/ALIAS profile Q`, `key P/KEY profile Q`): backs up each moved key to `.state/moved/`, moves the pair (modes `0600`/`0644`, directories `0700`), declares and records it, repoints `IdentityFile` lines in hand-written ssh config, re-renders, and records each move in the history. A whole plan is checked before anything moves. | U |
| `structure dismiss <id>... [--undo]`, `structure install [-y]\|uninstall` | Hide a suggestion; a background check every 15 minutes (launchd / systemd-user-or-cron / schtasks) that notifies about new suggestions. | U |
| `clean [--dry-run] [--adopt] [-y]` | Prune stale `known_hosts` pins, stale inventory records and write residue. Only removes pins tagged `authama` (or `sshmgr`, from releases before 0.1.2); `--adopt` opts an untagged pin that matches a manifest host into management, since an untagged pin is presumed to be yours. | U |

## Inspect

| Command | What it does | Tests |
|---|---|---|
| `show <profile\|alias\|profile/key>` | Everything about one thing at once: the manifest entry, the key files and their modes, the rendered config block, and the pins. An auth failure is usually a disagreement between those four, and this is where you see it. | U |
| `list [--profile/--provider/--type/--tag]` | Filterable tree across profiles. | U·E·F |
| `view <profile\|alias>` | The connect view (compare `show`, the inventory view): resolved host config + key + deployment status; shows a **VPN reminder** for `requires_vpn` hosts. | U·F |
| `validate [key\|profile]` | Check each keypair: both parse, public key is *derived from* the private (`ssh-keygen -y`), perms correct; encrypted keys are noted not failed. Exit ≠0 on failure. | U·E·F |
| `providers [--export [--force]]` | List the active provider catalog (your `<home>/providers.json` if present, else the shipped default) + whether each credential is set. `--export` writes an editable copy into the home. | U·E·F |
| `net [selector]` | Per-host connection status + a VPN/tunnel indicator. Exit ≠0 if a `requires_vpn` host is unreachable. | U·F |
| `expiry` | Per-key rotation-age table (ok / due_soon / overdue), from each key's stored `expires_on`. | U·E·F |
| `audit [--notify\|--csv]` | Where each key is deployed + expiry + hygiene + recent activity (optionally fire a desktop alert); `--csv` prints one row per key and deployment. | U·E·F |
| `serve [--addr/--port/--allow-remote/--allow-host/--read-only/--no-open/--token-file]` (or a bare `authama` on a terminal) | The web UI on `127.0.0.1:7822`: overview, profiles, hosts, the rendered SSH config and its drift check, keys, VMs, auth tokens with their status, snapshots and their diffs, history, doctor, audit, settings. Makes the everyday changes, each previewed on a throwaway copy and made only if nothing moved since: profiles and hosts (one at a time or from specs), categories, deletes with or without key files, reconcile, keygen, key add, render, clean, prune, snapshot restore, bundles, doctor `--fix`, VM sync, key adoption and the daily-sync schedule, Docker contexts, notifications, tokens (add or replace one, apply the config, forget one, a starter `tokens.json`, import an auth-token-manager config), profile key comments, and a starter `authama.json`. Runs deploy, rotate (one key or many), rollback and bundle restore as jobs, with their output streamed. The git identities page (`/git-sign`) sets each profile's git identity and signing, applies it and points checkouts at a profile through the preview, checks a checkout's signatures and works out a clone command. The structure page (`/structure`) shows the SSH folder as a tree and moves stray keys and profiles by menu or drag and drop, through the preview. Downloads the flat `ssh_config`, the Termius CSV and the setup document (Move setup, `/setup`, which also imports one through the preview); the header's Export / Import button (`/transfer`) picks any exports into one zip with a preview, downloads the encrypted full export behind the PIN, and imports an uploaded setup document, export zip or encrypted export through the preview, listing keys and tokens by name only; the Termius import page (`/termius`) previews the CSV with every `export hosts --format termius` option, what it leaves out, and each host's key label and copy command. Signs in with the token in the printed address, which works once within 10 minutes; sessions end after 8 idle hours or 24 hours. | U |
| `events [--since/--area/--kind/--limit/--json/--csv/--no-scan/--verify]` | Every change seen to a tracked file - under `~/.ssh`, the config home, or a tool's credential file - by anyone, newest first: added, changed, removed, mode. Never a file's contents. Each line is chained by SHA-256 to the one before, and `--verify` catches a line edited, removed or inserted, or a log cut short. The web UI scans every 30 seconds and links each event to the operation that made it. | U |
| `man [DIR]` | A troff manual page (section 1) for every command, in the sections every `--help` prints: NAME, SYNOPSIS, DESCRIPTION, ALIASES, COMMANDS, OPTIONS, EXAMPLES, SEE ALSO. | U |
| `history [--host/--profile/--key/--token/--since/--until/--command/--source/--limit/--json/--csv]`, `history show <op>` | Every change authama has made (SSH or token), and every token copied or revealed, newest first, from `log/history.db`: command, result, snapshot, audit events, and the manifest before and after. The first run imports `audit.log`, the inventory's dates and the snapshots. | U |

## Deploy, rotate, network/VPN

| Command | What it does | Tests |
|---|---|---|
| `deploy <key> [target] [-y]` | Install the public key on its target via the host's provider (GitHub/GitLab CLI, cloud-VPS REST, `generic-ssh` `ssh-copy-id`, or web-panel/manual) and record it. **Exits ≠0 if a target is unreachable.** | U·E·F |
| `rotate <key>` (or `recycle`) `[--yes] [--allow-unverified] [--passphrase] [--no-key-backup]` | Zero-downtime staged rotation: stage → deploy → verify → archive (≤1 predecessor). Aborts cleanly (pulling the staged key back) if a target can't be verified or is unreachable. A hosting-panel target (Ploi, Forge, cPanel) waits at a terminal for the pasted key, then logs in with it before committing. | U·E·F |
| `rotate [selectors...] [--category] [--all] [--dry-run]` | Rotate a batch: several keys, profiles or aliases, a category, or every key a host uses. One confirmation, backup and snapshot; each key rotates on its own and a failure leaves only that key untouched. | U |
| `rollback <key> [--yes]` | Restore the single `/old/` predecessor (re-deploy is best-effort; skips unreachable hosts). | U·E·F |
| `load <profile>` | Add the profile's keys to the agent (Keychain on macOS). Names a key whose file is not on disk; fails when `ssh-add` added none of them. | U·F |

**Network/VPN awareness** is woven through every host-touching action. A host can be
marked `requires_vpn` (+ optional `vpn_name`, `vpn_url`). `deploy`/`rotate` run a
bounded SSH-level reachability probe first, so a down or VPN-gated host (including a
`:443` host that accepts TCP but never speaks SSH) **fails fast** with
*"connect the VPN at `<url>` and retry"* instead of hanging - and every `ssh` /
`ssh-copy-id` is hard-timeout-bounded. See [tools/network.md](tools/network.md).

## Backup & recovery

| Command | What it does | Tests |
|---|---|---|
| `bundle [-r recipient] [-o dir] [--keep N]` | `age`-encrypted, off-machine backup of keys + manifest + inventory + providers. **Never** includes `.env`. | U·E·F |
| `restore <bundle> [-i identity] [--yes]` | Decrypt and lay the **same** keys back (true recovery on a new machine). | U·E·F |
| `snapshots list\|restore\|prune [--keep N]` | Local, reversible `~/.ssh` backups (every mutating command snapshots first; last 10 kept). `list --csv` for a spreadsheet; `restore` takes `--yes`. | U·E·F |
| `setup export [--out F]` | The setup document: manifest, providers, settings (without this machine's paths) and token config, with the token variables, profiles and keys named. No secret. See [tools/setup.md](tools/setup.md). | U·E·W |
| `setup export --encrypt --out F [--passphrase-file F]` | A full export: the same plus every private key, the inventory and the token values, in an age file encrypted with a passphrase (`age -d` opens it). Owner PIN when set. | U·E |
| `setup import F [--dry-run] [--on-conflict keep\|replace\|fail] [--allow-risky-options]` | Merge either into this home, or an `export pack` zip's `setup.json`, after showing every item, config diff, key path and token name it would write; replaced key files and `.env` are kept first; recorded in the history. | U·E·W |
| `export pack [--include PART,…\|all] [--termius-groups S] [--include-git] [--out F] [--dry-run]` | Any of the exports in one zip: Termius CSV, the other SSH clients' files, flat ssh config, setup document, `structure.json`, `git-signing.json` + `allowed_signers`, tokens and the lists. No secret. The web UI's Export / Import page downloads the same zip. See [tools/export.md](tools/export.md#export-pack). | U·E·W |
| `recover [key]` | Break-glass: with a key, a tailored shell snippet to paste into a locked-out console; without, the full interactive `fixkeys` tool (reads `/dev/tty`). | U·F |

## Editing, trust, scheduling, UI

| Command | What it does | Tests |
|---|---|---|
| `owner init\|status\|verify\|reseal\|forget`, `owner pin set\|reset\|remove`, `owner fingerprint on\|off` | Bind the home to this account and machine: a sealing key in the OS credential store, a seal over the state files that names any changed outside authama, and a PIN the web UI and destructive or secret-reading commands ask for. See [owner binding](tools/owner.md). | U |
| `profile add <name> [--key-scope\|--shared] [--key-name] [--key-comment] [--category]` | Add a profile, optionally filed under `profiles/<category>/`. `--shared` is shorthand for `--key-scope shared`. A profile keeps its keys on disk, or in 1Password with `key_store: 1password` (see [Key stores](configuration.md#key-stores)). | U·F |
| `profile edit <name> [--key-scope\|--shared] [--key-name] [--key-comment] [--category]` | Change a profile in place. `--key-comment` sets the comment template for keys minted from now on (see [Key comments](configuration.md#key-comments)). `--category` moves its key directory under `profiles/<category>/` (or back, with `""`) and re-points its inventory records. | U |
| `profile delete <name> [--yes] [--revoke] [--purge] [--no-key-backup]` | Remove a profile and its hosts; `--revoke` pulls its keys off their targets. | U·F |
| `host add <profile> <alias> [-H] [-u] [-p] [--provider] [--token-env] [--key-name] [--tag] [--alias]... [--proxy cloudflared\|none] [--proxy-command] [--proxy-jump] [--connect-timeout] [--option K=V]... [--section] [--comment] [--update]` | Add a host to a profile (alias is **positional**). `--proxy cloudflared` reaches it through Cloudflare Access, `--proxy none` writes `ProxyCommand none`; `--update` changes it when it exists. See [host routes](recipes/host-routes.md). | U·F |
| `host edit <profile> <alias> [-H] [-u] [-p] [--provider] [--token-env] [--key-name] [--proxy cloudflared\|none\|off] [--proxy-command] [--proxy-jump] [--connect-timeout] [--option K=V]... [--unset-option K]... [--alias]... [--remove-alias]... [--section] [--comment] [--tag]... [--untag]...` | Change a host in place. `--tag` replaces its tags (`--tag ''` removes them all); `--untag` removes one, after any `--tag`. Without either, tags are left alone. | U·F |
| `host variant set <profile> <alias> <name> [-H] [-p] [--proxy] [--proxy-command] [--proxy-jump] [--connect-timeout] [--option]... [--unset-option]... [--section] [--comment]` / `host variant remove <profile> <alias> <name>` | A second route to a host: `Host <name>-<alias>` with its user and key and its own address, proxy and options (a `warp-` twin). | U·F |
| `host apply <profile> [<alias> <host>[:port] <user> [role]] [--host SPEC]... [-f/--file FILE\|-] [--tag] [--create-profile] [--category] [--reconcile] [--no-pin] [--dry-run] [-y]` | Add-or-update hosts from compact specs: one positional, repeatable `--host`, or a file (one per line, `#` comments, or a JSON array). New aliases are added as `host add`, existing ones edited as `host edit`; role and `--tag` merge into tags. Reports each host added/updated/unchanged; the batch is validated and saved at once. See [Host specs](recipes/host-specs.md). | U·F |
| `host delete <profile> <alias> [--yes] [--revoke] [--purge] [--no-key-backup]` | Remove a host; `--revoke` pulls the key off its targets, `--purge` deletes the key files if nothing else names them. | U·F |
| `knownhosts init [PROFILE] [--all] [--force] [-y]` | Initialize the trust store (create the file + pin reachable hosts, TOFU, fingerprints reported) for one profile or, with `--all`, every host in the manifest. There is one hashed store, so a host used by two profiles is pinned once. | U·F |
| `knownhosts pin [HOST] [-p PORT] [--all] [-y]` | Pin into the one `known_hosts` via `ssh-keyscan`, showing each fingerprint and asking first. A host that returns no SSH key fails the command (named, with the reason) instead of reporting `pinned 0`. | U·F |
| `git status [PATH...]` | Each checkout's GitHub remote mode (profile, ssh, https), owner/repo and profile. | U·F |
| `git use [MODE] [PATH...] [--mode] [--profile] [--dry-run] [--yes]` | Point checkouts' origin at profile SSH, plain SSH or HTTPS; the new URL must pass `git ls-remote` before origin is rewritten. | U·F |
| `git resolve OWNER/REPO [--mode] [--profile] [--json]` | How a repository would be reached: profile, mode, URL, SSH alias and key fingerprint; changes nothing. | U·F |
| `git clone OWNER/REPO [DIR] [--mode] [--profile] [--dry-run]` | Clone through the URL `resolve` gives, and make the checkout commit as the profile when it has a git identity. | U·F |
| `git sign set PROFILE --email E [--name] [--key] [--dir D]... [--no-sign] [--clear]` | Set a profile's git identity and SSH signing in the manifest, then apply it. | U·F |
| `git sign apply [--dry-run] [-y]` | Write each profile's git config fragment, `allowed_signers`, and one managed `includeIf` block in the global git config (copied first; a symlink is kept), each change shown as a diff. | U·F |
| `git sign status [PATH...] [--json]` | Each profile's identity and signing key, whether apply is due, and what git resolves in each checkout. | U·F |
| `git sign use PROFILE [PATH...]` | Make a checkout commit and sign as a profile wherever it is (`include.path`). | U |
| `git sign verify [PATH] [-n N] [--strict] [--json]` | Check recent commits' signatures against `allowed_signers`; non-zero on a bad one. | U |
| `vm list` | Every installed hypervisor's VMs, and which manifest host uses each; missing hypervisors say so. | U·F |
| `vm add PROFILE ALIAS --hypervisor H --vm NAME -u USER [--key-name] [-y]` | Add a local VM as a host; its address is resolved at connect time through `ProxyCommand "<authama>" vm proxy ALIAS`. | U·F |
| `vm docker-context ALIAS` | Create or update a Docker context `ssh://ALIAS` for a VM host. | U·F |
| `vm sync [-n] [-y] [-q] [--no-probe] [--repin] [--install-schedule\|--remove-schedule]` | Keep every VM host matching its VM: pin, re-install a missing guest key, refresh its Docker context; remove the host and context of a VM that is gone (backed up first); leave suspended and stopped VMs alone. | U·F |
| `vm adopt-key [KEY [PROFILE [ALIAS]]] [--hypervisor] [--vm] [-u] [--move] [--docker-context] [-n] [-y]` | Copy a loose `~/.ssh` key into a profile as a new VM host's key; asks for what is missing at a terminal. | U·F |
| `notify install [-y]\|test` | Scheduled desktop expiry reminders (launchd / systemd-user-or-cron / schtasks). | U·F |

Cross-cutting flags: `--yes`/`-y` on destructive verbs (with `--revoke` on deletes);
`--passphrase` on key generation (a plain flag: leaving it off is the "no" answer; the Python version's
`--no-passphrase` is still accepted, hidden, on `keygen`, `reconcile` and `rotate`).

## Auth tokens

`authama token …` builds the credential files Composer, npm, Docker, git and curl
read, from a config that names environment variables and never holds a secret.
Ported from auth-token-manager; see [tools/tokens.md](tools/tokens.md) and the
[migration guide](migration.md).

| Command | What it does | Tests |
|---|---|---|
| `token apply [--target]... [--config] [--project] [--source] [--creds-store-mode] [--no-env-hint]` | Resolve the config from the environment and write each tool's file: `auth.json`, `.npmrc`, `.docker/config.json`, `.git-credentials`, `.netrc`. Atomic, owner-only, merged into what is there (other entries kept), a refused malformed file left untouched. | U·E·F |
| `token apply --dry-run` / `--exports` | The resolved credentials as masked JSON, or `COMPOSER_AUTH` as a shell export; nothing written. | U·F |
| `token set --target\|--service --server [--username] [--scope] [--project]` | Add one token, or replace the one for that host (how a token is rotated or edited), from stdin or a hidden prompt. | U·E·F |
| `token list [--target]... [--project] [--json] [--reveal [-y]]` | What is installed, secrets masked unless revealed. | U·E·F |
| `token show TARGET HOST [--project] [--json] [--reveal [-y]]` | One installed entry in full: tool, host, kind, user, file. | U·E |
| `token status [--config] [--project] [--json]` | Which config is used and why, each file and its mode, entries per tool and how many resolve now, with the variables `apply` would skip. Never fails. | U·E |
| `token copy TARGET HOST [--project]` | Copy one token to the clipboard without printing it. | U·F |
| `token delete TARGET HOST [--project] [-y]` | Delete one token from its file; asks first at a terminal. | U·E·F |
| `token audit [--target]... [--config] [--project]` | Owner-only modes and `.gitignore` coverage; writes nothing; non-zero when something needs fixing. | U·E·F |
| `token examples [--target]... [--project] [--json]` | Each file's shape with placeholder values. | U·F |
| `token init [FILE] [--target]...` | A starter config, never over an existing file. | U·F |
| `token providers` | The Composer services a config can name, and the well-known npm, Docker and git hosts. | U·F |
| `token import [FILE] [--dry-run]` | Copy an auth-token-manager (or any) token config to `tokens.json`, after parsing it. | U·F |
| `token shell-aliases [--install\|--uninstall\|--print] [--file] [--login] [--no-backup] [--quiet]` | The `atm`, `atm-ui`, `atm-doctor`, `atm-init` aliases. | U·F |

Docker registries kept in a credential store are logged in with
`docker login --password-stdin` or refused, never written inline where Docker
would ignore them. Values that could inject a second credential (a newline in a
token, whitespace in a host) are refused before anything is written. Under
`--dev-root` every file lands in the sandbox and `docker login` is refused.

## Providers

Config-driven (`providers.json`) and pluggable: GitHub & GitLab (CLI + token, cloud
and enterprise/self-hosted); Bitbucket, Gitea, Codeberg, Forgejo, Gogs, SourceHut,
Azure DevOps, AWS CodeCommit (web-panel); cloud-VPS account keys for DigitalOcean,
Vultr, Hetzner, Linode, Scaleway (REST); `generic-ssh`; and **any** REST key API with
no code via `kind: rest`. Details in [tools/providers.md](tools/providers.md) and
[tools/vps.md](tools/vps.md).

## Confirmation

Every verb that changes `~/.ssh` confirms first, and `--yes`/`-y` answers in
advance. `reconcile` prints its dry run as the question, so what is approved is
the actual change rather than the name of a command.

The question is only asked when standard input is a terminal. Without one the
command proceeds: there is nobody to ask, and refusing would make every existing
script a silent no-op.

## Safety guarantees (always on)

- **One renderer** drives `render`/`check`/`reconcile`; `check` compares byte-for-byte.
- **Atomic + locked** state writes (temp + `os.replace` under an advisory lock).
- **Load-bearing perms** (dirs 700, private keys + config 600, public + known_hosts 644),
  set on create and re-asserted by `doctor`/`reconcile`; secrets are owner-only the
  moment they appear.
- **Snapshot before mutate** - every mutating command backs up `~/.ssh` first.
- The `.env` is gitignored, 0600, and excluded from the encrypted bundle.
- **Token files are owner-only** (0600) from the moment they are written, secrets are
  never printed unless `--reveal` is confirmed, and history records which file and host
  changed, never the value.

---

[← Docs index](../README.md#documentation)

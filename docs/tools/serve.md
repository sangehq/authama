# `serve`

`authama serve` opens a web UI for one authama home in a browser on this machine. It shows everything,
and makes the everyday manifest and auth-token changes, each previewed before it is made.

## Starting it

```sh
authama                       # on a terminal: the same as `authama serve`
authama serve                 # 127.0.0.1:7822, opens a browser
authama serve --no-open       # print the address only
authama --dev-root ./scratch serve
```

A bare `authama` on a terminal runs `serve` with every flag at its default; the
global `--dev-root` and `--no-dotenv` still apply. With no terminal (a pipe, a
script, CI) a bare run prints help instead, since `serve` runs until Ctrl-C. The
web UI replaced the terminal menu, which was removed ([`tui`](tui.md)).

It prints an address like this:

```text
Authentication Access Manager web UI: http://127.0.0.1:7822/?token=…
home /Users/you/.config/authama (changes are previewed before they are made)
press Ctrl-C to stop
```

The token in the address signs one browser in, once, within 10 minutes. The browser swaps it for a
session cookie and drops it from the address bar; after that the address signs nobody in, so a copy
left in a terminal, a file or a browser's history is of no use. The browser is then remembered (see
[remembered browsers](#remembered-browsers)), so later visits sign in by themselves. A browser that
is not remembered gets a 401 page that says how to get in: open authama (double-click it, or run
`authama`), which opens the browser with a fresh link.

You never need to copy the address. Every launch opens your default browser with a new link (`open`
on macOS, `xdg-open` on Linux, `start` on Windows), whether it starts the server or finds one already
running (see [every launch checks the server](#every-launch-checks-the-server)).

A session ends after 8 hours without a request, or 24 hours after you signed in, whichever comes
first, when the server stops, and when you choose **Sign out** in the user menu, which ends it on the
server as well as in the browser and forgets the browser. A remembered browser starts a new session
by itself on its next page.

### Every launch checks the server

Double-clicking authama, running `authama`, and `authama serve` all do the same checks before they
open the browser:

1. **Is a server running for this home, and is it this server?** The launch reads `serve.json` and
   proves the server holds its control key (below). A record left by a crashed server is removed.
   A process that holds the port but no longer answers `/healthz` is stopped, but only when it is
   an `authama` process serving a web UI; anything else is left alone and named.
2. **Is it up to date?** When the binary on disk was rebuilt since the server started (the same
   file, another version), or the server runs an older release than this one, it is replaced: the
   launch stops it, waits for the port, and starts this build. A server that is *newer* than the
   binary you ran is kept, and the launch says so.
3. **Is it where the settings say?** A server under another base path, or on another port than
   `web.port` names (when that port is free), is replaced too.
4. **Open the browser** with a fresh one-time link. The opener runs in its own session, so closing
   the Terminal window a Finder double-click opened does not kill it before the browser starts.

`--no-open` skips the browser. So does a launch with no desktop: over SSH (`SSH_CONNECTION`,
`SSH_CLIENT` or `SSH_TTY` set), with no `DISPLAY` or `WAYLAND_DISPLAY` on Linux and the BSDs, or with
no terminal; the address is printed instead, and the launch says why.

### Remembered browsers

A browser that signed in with a link gets a second cookie, `authama_browser`, and is remembered for
`web.remember_days` days (30 by default; `0` turns it off). When it has no session (the server
restarted, the session timed out, the browser was closed), its next page signs it in with that
cookie. The PIN still guards every change: a home with an owner PIN asks for it again before any
page opens.

```sh
authama serve browsers                 # the remembered browsers: id, browser, signed in, last used, expiry
authama serve browsers forget <id>     # sign one out; it needs a link again
authama serve browsers forget --all
```

**Settings › Remembered browsers** lists and forgets them too. A forgotten browser's session ends on
its next page.

Why it is safe:

- The cookie is `HttpOnly`, `SameSite=Strict`, scoped to the server's base path and `Secure` behind
  TLS. A page on another site cannot read it, and a browser does not send it with another site's
  request.
- It signs in only on a `GET` or `HEAD`, which change nothing. Every change still needs the session's
  form token and the same origin. A forged form that carried the cookie would gain nothing.
- Its secret changes on every sign-in. authama keeps only its SHA-256 hash, in the owner-only
  `browsers.json` in the state home, so a copy of that file signs nobody in. A cookie used after it
  was replaced (a stolen copy, used after you) forgets the browser at once and is logged as
  `browser.reused`. Two tabs racing within a minute are allowed.
- It belongs to this home, not to one server: a restart, a new build or a reboot keeps it. That is
  why it is bound to the home's own store rather than to the server's control key, which changes on
  every start and would sign every browser out with it.
- The Host check comes first. A rebinding name never reaches it, and the cookie is scoped to the
  host it was set on (`127.0.0.1` or `localhost`).

**What it does not do.** A request from this machine with no cookie is never signed in for being
local. Another user on the same machine, or a web page that rebinds a name to `127.0.0.1`, can
reach the port as easily as you can, so a local address proves nothing. That is why the 401 page has
no "sign me in" button: anything that page could do, an attacker's page could do too. Signing in
needs something only you have: a link from a launch you ran (proved by the control key in your
owner-only state home), or the cookie that link left in your browser.

If port 7822 is taken, `serve` uses a port the OS picks and says what holds 7822. It does not try
7823 and up: the sange-family tools have fixed ports side by side (sange 7821, authama 7822,
imprimatur 7823), and the OS picks from its ephemeral range (49152 and up on macOS and Windows, 32768
and up on Linux), which holds none of them. `--port` pins a port and fails when that port is taken,
naming what holds it.

To name what holds a taken port, `serve` asks its `/healthz` for JSON (`Accept:
application/json`): sange, imprimatur and another authama each answer with their name. A plain
`ok` is what sange builds answered before they named themselves, and what many other programs
answer, so it is reported as "an older sange, or another program answering ok". Anything else is
another program. The message gives the command that shows the process:

```text
port 7822 is in use by imprimatur (see its process with `lsof -nP -iTCP:7822 -sTCP:LISTEN`); listening on 52114 instead
```

`serve --stop-all` still probes 7822 to 7841, where servers from earlier builds may be, and the
port this home's server recorded.

### One server per home

Launching `authama serve` again - or the app, or a bare `authama` - while a server is already
running for the same home opens that server in the browser instead of starting another, so servers
never pile up and fill the ports. It asks the running server for a new sign-in link, since the one
printed at start works once, and prints and opens that:

```sh
authama serve --status   # is one running for this home? where, since when, which pid
authama serve --stop     # stop it
authama serve --new      # start another beside it anyway
```

The running server leaves an owner-only `serve.json` in the state home's `.state/`, with its pid,
address, the sign-in address it printed, and a control key. Only a request from this machine that
presents that key at `/auth/link` gets a new sign-in link. A launch trusts the record only when the server at that address answers
`/healthz` with the same random instance id **and** answers a fresh challenge with an HMAC under
the control key, so a stale record (a server that crashed), or a pid or port reused by something
else, is ignored: the instance id is public, but only the recorded server can prove the key, and
the key is sent, or the recorded pid stopped, only after that proof. `/healthz` is the one page that
answers without signing in. To most callers it says nothing but `{"app":"authama","instance":"…"}`.
It gives the pid, build and start time that `serve --stop-all` uses only to a caller on this machine
that no proxy passed on (no `X-Forwarded-For`, `Forwarded` or `X-Real-Ip`) **and** that proves it
holds the control key: alongside its challenge it sends `caller=`, an HMAC of the instance id and the
challenge under that key. A TCP forwarder such as `ssh -L` or `socat` adds no header, so being on
this machine alone said nothing about who was asking. `--stop-all` therefore stops the servers of
this home (whose key its record holds); any other it finds is listed with the commands that stop it
(`AUTHAMA_CONFIG_DIR=<that home> authama serve --stop`, or `lsof … | xargs kill -INT`), and an older
build is stopped only when this home's record names it. `--stop-all`
stops a server it finds only when that pid is an `authama` process serving a web UI (`authama serve`,
or bare `authama`), so a listener naming some other process of yours, including another authama
command such as a rotation half-way through, is refused, and nothing is signalled. On Windows, where
the command line cannot be read, the process name is all it checks. A pinned `--port`, `--read-only`
when the running server is not, or `--allow-remote` starts a new server rather than reusing one.

**Why not a named address like `http://127.0.0.1/authama`?** A path does not free a port: two
programs still cannot listen on the same one, so a path only helps behind a reverse proxy that
owns the port, which a single-user tool should not need. A name like `http://authama.localhost/`
resolves in Chrome and Firefox but not through the macOS system resolver (Safari, `curl`, scripts),
so it is not used as the default.

### <a name="address"></a>Choosing the address

The default address is `http://127.0.0.1:7822/`. Three settings in `authama.json` change it, each
also an environment variable; `--addr` and `--port` on the command line win over them:

```json
{ "web": { "addr": "127.0.0.1", "port": 7900, "base_path": "/authama" } }
```

| Setting | Variable | What it does |
|---|---|---|
| `web.addr` | `AUTHAMA_WEB_ADDR` | The address to listen on. A non-loopback one still needs `--allow-remote`. |
| `web.port` | `AUTHAMA_WEB_PORT` | The port to try first. When it is taken a port the OS picks is used, as with the default; only `--port` turns a taken port into an error. |
| `web.base_path` | `AUTHAMA_WEB_BASE_PATH` | A path to serve the UI under, such as `/authama`, so it can sit behind a reverse proxy beside other sites: `http://127.0.0.1:7900/authama/`. |

With a base path every link, form, asset, redirect and the session cookie carry it; `/` sends you to
it, and any other path outside it is not found. Letters, digits and `. _ ~ -` between slashes are
accepted. A running server is reused only when its base path is the one asked for.

## Pages

The layout is Tabler's, in two bars. The top bar holds the name (with a *read-only* badge when the
server only reads), a search box that opens the command palette, a theme toggle (light or dark), a
bell listing the newest [file events](events.md), a **New** button for the common creates, an **Export / Import**
button (every export in one zip, the encrypted full export, and importing a setup file; a read-only server offers
the export only), and the user menu, named for the system user the server runs as. The user menu is personal: it opens with
the user's name and *Running as this user on <host>*, then **Take the tour**, **About authama** and
**Sign out**; the light and dark theme switch is the moon or sun button beside the bell. Under the top bar, the main
menu holds every page, one kind of thing to a menu. A menu with groups opens as one wide panel, a
column per group, and SSH's Tasks sit in a tinted panel beside its pages; below 992px the columns
stack, and on a phone the main menu is a vertical list:

| Menu | Holds |
|---|---|
| Overview | What needs attention, counts, and Get started for a new home |
| **SSH** | *Inventory:* Profiles, Hosts, Keys, VMs, Tools, Services, Git identities. *Configuration:* Naming, SSH config, Termius import, Structure. *Tasks:* Add a host, Pin host keys, Mint missing keys, Rotate keys, Revoke keys, Delete keys |
| **Tokens** | Tokens, Token checklists (the Checklists page filtered to tokens). *Tasks:* Add a token |
| **Security** | Audit, Checklists, Owner & PIN |
| **History** | *Record:* Changes (the history page), File events. *Backups:* Snapshots, Export, Move setup |
| **System** | *Health:* Doctor, Validate, Repair, Logs. *Configure:* Settings, API tokens, Webhooks. Then Reset…, set apart in red |
| **Help** | *Use your hosts:* [Tool integrations](#tool-integrations). *Your SSH folder:* [SSH folder diagram](#ssh-folder) |
| **New** | Add a host, Add a token, Mint missing keys |

Each entry has its own icon and a line under its name saying what the page shows or does; no two
entries share an icon or open the same page, except that New repeats three entries from the Tasks.
The icons are Tabler's own menu icons: thin and grey beside the name, red for a destructive entry
(Delete keys, Reset…) and the theme's blue for the current page, at 3:1 or more against the menu
in both themes. The main menu's own icons are Tabler's grey too, the same for every menu. The current
page's entry also has a bar at its start edge, and the keyboard's focus is a ring around the entry.
The header and its menus are set in Inter, the typeface Tabler's own documentation uses, served from
the binary (the page loads no font from anywhere else), with Tabler's weights: medium for a menu or
an entry's name, and Tabler's small uppercase headers over each group.
A job's entry opens its page with the form's panel already open, and nothing runs until it is
reviewed. A read-only server shows no Tasks and no New button, and a dev sandbox leaves out Rotate
and Revoke, which reach real servers. When export is turned off, the History menu has no Export. On
a narrow screen the main menu folds behind a button. About shows the build (and whether it is
current), this computer, and the third-party licences; following the system's light or dark theme is
chosen on the Settings page. The footer carries the copyright, the version, and links to About, the
documentation, the source and the licences.

- **Every control explains itself.** Hovering or focusing any button, menu entry or link styled as a
  button shows what it does and what to expect, for instance that a form only previews and nothing
  is written until you confirm. The text is also the control's accessible description, so a screen
  reader reads it. Menu entries describe their page, and the palette describes the highlighted entry.

- **Page headers** name the section, summarise the page, and hold its actions: the first two as
  buttons, any more (other forms, downloads) in one **More** menu.
- **Every form opens in a panel** that slides in from the right, from the page header or from a
  row's menu, which fills it in for that row: adding a profile, host, VM host, key or token, editing
  a profile's key scope, key comment or category, editing a host, adding hosts in bulk, minting
  keys, adopting a loose key, making a bundle and pruning snapshots. The token form starts with the
  tool and shows only the fields it uses.
- **Changes happen in a side panel.** Previewing a change, confirming it, a job's review and its
  live output, an operation in the history and a snapshot's diff all open in one panel that slides
  in over the page, so the page you came from stays where it was. Pages stack in the panel: **Back**
  returns to the previous one, and *Open as a page* opens the current one on its own. When a change
  was made in the panel, the page under it reloads as the panel closes. Without JavaScript each of
  these is its own page, as before.
- **A change says what it runs.** The review starts with the command it is the same as,
  highlighted, with a copy button and **Run**, which confirms the change (the same as *Make this
  change* at the foot of the review).
- **Diffs are numbered and highlighted.** Every file a change would write is a table of numbered
  old and new lines, coloured in the file's own syntax (JSON, INI, TOML, YAML, properties,
  ssh_config, netrc, shell), with its added and removed counts, a copy button for its path and, for
  JSON, whether the new content is valid; if it is not, the line and column of the problem.
- **Each row's actions are one menu** (the ⋮ button at the row's end): open it, copy what it names,
  see its history, and the row's destructive action last, set apart. A token's menu also opens the
  add-a-token panel filled in for it, which is how a token is replaced or rotated.
- **Connection status is checked on request.** *Check connections* on the Overview and Hosts pages
  (and *Check connection* on a host's page) runs `ssh net` and shows the result in the side panel.
  No page probes the network as it loads. See [network](network.md#in-the-web-ui).
- **Break-glass snippet.** A key with a public half has **Break-glass** on its page: the
  `authama ssh recover <key>` snippet to paste into a locked-out server's console. It holds only the
  public key.
- **Copying** puts public values on the clipboard: a public key, a fingerprint, a path, a hostname,
  `ssh <alias>`. A toast says it worked. Nothing secret can be copied from a page: a private key
  is copied only from the terminal (`authama ssh termius keys`), and a token's secret only with
  `authama token copy`.
- **`tokens.json` is editable** in a dialog on the Auth tokens page, previewed as a diff like any
  change. The editor checks the JSON as you type, names the line and column of a mistake, will not
  send the form while it is invalid, and re-indents valid JSON with *Format JSON*. The editor opens only a file that holds variable names, and refuses an edit that adds a
  value: every `env`, `user_env`, `pass_env`, `key_env` and `secret_env` must be an upper-case
  variable name of at most 48 characters that does not start like a known token (`ghp_`, `glpat-`,
  `npm_`, …), and a header that carries a credential must take it from `${VAR}`.
- **A page's actions:** the first two are buttons, and the rest sit in a **More** menu where each
  entry says what it does under its name, as the main menu's entries do. Keys leads with Add a key
  and Rotate keys; Hosts with Add a host and Pin host keys.
- **Every action says what it does** before you use it: hover or focus a page's actions, a form's
  Preview, a quick action or a destructive menu item, and a tip explains it, and that nothing is
  written before the preview is confirmed. Screen readers announce the same text.
- **Help** sits where it is needed: a hint under each form field, a ? beside a term that needs
  explaining (it opens a popover), and a tooltip on every icon button. **Take the tour**, in the
  user menu, walks the header (search, SSH, Tokens, Security, History, New, the bell and the user
  menu) and the overview one step at a time; it offers
  itself once, on a browser's first visit to the overview, and Escape ends it.
- **Get started.** Until a home has a profile, a host, a minted key and a token, and nothing needs
  attention, the Overview opens with a **Get started** card: each step with why it matters and a
  **Start** button that opens its form, ticked off by itself as the home fills in, with a bar for
  how many are done. **Hide** puts it away in that browser until another step is done; the card
  also starts the tour.
- **Reset** (System → Reset, or Actions → Reset…) gathers every way to start something again, one
  row each in four groups: *Keys* (rotate every key, revoke keys), *Configuration* (settings to their
  defaults, initialise the home again, old snapshots), *History* (start the history again) and
  *Everything* (unbind this home, factory reset). Each row says in a line what it does and whether
  authama can undo it; **Details** opens what it resets, what it keeps, how to undo it and the command
  it is the same as. *Rotate every key* opens Rotate keys with every key already chosen; revoke is
  never preset. *Settings to their defaults* previews straight from its row and keeps the old
  `authama.json` beside the new one. *Initialise the home again* and *Start the history again* open
  a panel that lists what changes and asks for `init` or `history` to be typed. With
  `history.permanent` on, the history row says it is kept for good and offers no reset.
- **Slow actions say so.** A preview, a change or a page in the side panel that has taken more than
  two seconds shows a card at the foot of the screen with a spinner and the time so far. Once the
  same action has been timed in that browser, the card adds a percentage and the time left,
  estimated from the last runs and never past 95% until the answer arrives; an action never timed
  shows a moving bar instead of a number.
- **Dialogs are always in front.** A confirm dialog or any other modal opens above every slide-in
  panel, wherever the page that holds it was loaded.
- **Every destructive action** (deleting a profile, host, key or token, pruning snapshots, restoring
  one, cleaning stale pins) is asked for first, in a dialog or in the panel it sits in, then
  previewed, then confirmed again on the preview.
- **Tables** sort by any column, and a list longer than ten rows gains a search box, a page size and
  pages. Hosts, keys, profiles, auth tokens, snapshots, key deployments (on the Audit page), history
  and events each download as CSV, with the same columns as `--csv` on their command. The History and
  Events downloads keep the page's filters, so the file holds what the page shows.
- **A page says whether its build is current.** About (in the user menu, or the footer) shows
  the running build's version, marked *current* or *older build*, with when it was built and when
  the server started. The user menu also says which user and host the server runs as.
  When the `authama` binary is rebuilt, reinstalled or removed after `authama serve` started, every page shows a yellow banner naming the file, with **Restart
  now**: the server relaunches from the binary now installed, on the same address, with the
  same sessions and every sign-in link not yet used (a link already used stays used: the new server
  prints a fresh one rather than re-arming the old), stops, and the page reloads, still signed in, then says in a green banner
  that it runs the current build. With `web.auto_restart` (the default) this happens by itself
  when the binary is rebuilt: open pages reload into the new build, or offer **Reload** when
  they hold unsaved input. `serve --restart` and `serve --stop-all` do the same from a
  terminal for every authama web UI on the machine. A server whose binary moved (its checkout was
  renamed or relocated) restarts from the `authama` on `PATH` instead, and watches that one for the
  next rebuild; with none on `PATH`, **Restart now** says so rather than waiting for a server that
  never starts
  ([Restart the web UI after updating](../installation.md#updating)).
- **Any list in any format.** `/exports/run` writes a selection of a home's records as a file.
  A built-in preset is a list as its page shows it (`?preset=hosts`, `keys`, `profiles`, `tokens`,
  `history`, `events`, `snapshots`, `deployments`); a selection (`?s=`, the JSON below as
  base64url) chooses the rows, filters, columns, sort and limit. `?format=` is `csv` (the default),
  `tsv`, `json`, `jsonl`, `yaml`, `php`, `js`, `markdown` or `html`; `?header=0`, `?compact=1` and
  `?shape=table` (`{columns, rows}` instead of one object per row) tune it. `?preview=1` answers with
  JSON: the first 25 rows, the rows left after each step, every field, and every value each filter
  can take, with its count.

  ```json
  {"version": 1, "grain": "host",
   "where": {"profile": ["simtabi"], "env": ["prd"], "exclude": "staging"},
   "columns": [{"field": "alias"}, {"field": "key.fingerprint", "as": "fingerprint"}],
   "sort": [{"field": "alias"}], "limit": 0}
  ```

  `grain` is `profile`, `key`, `host`, `token`, `op`, `event`, `snapshot` or `deployment`. `where`
  takes `profile`, `key` (a key's name or `profile/name`), `env`, `role`, `tag`, `status`, `target`,
  `kind`, `area`, `source`, `command` (a command or its subcommands), `since` and `until` (a time or
  a prefix such as `2026-11`), and `include`/`exclude` text. `narrow: true` cuts a profile's key
  list and counts down to the keys chosen. A selection of another `version` is refused.
- **The records as JSON.** `/api/dataset` serves the home's profiles, keys, hosts (every SSH setting,
  and the env, role, code and number their alias carries) and tokens (never a value);
  `?parts=tokens,ops,events,snapshots,deployments` chooses the slower parts, and `?parts=core` reads
  none of them.
- **A CSV is previewed before it downloads.** Its button opens a dialog with a tab per list on the left,
  each a table with a tick box per row:
  - **Profiles**, for a list with a profile column (hosts, keys, profiles, the Termius CSV).
  - **Keys**, for a list with a key column (hosts, keys): the keys of the profiles ticked, grouped under
    their profile when several are shown. Ticking a profile brings its keys in; unticking it takes them
    out.
  - **Keys in the profiles CSV.** It has one row per profile, with a `key_names` column listing the
    profile's keys, so it has a Keys tab too, counting the hosts each key is used by. Ticking keys
    keeps the profiles holding one. *Count only the ticked keys* (on by default) then cuts each
    profile's `keys`, `hosts` and `key_names` down to the ticked keys; off, a profile is kept with its
    whole counts. The query is `?key=…&narrow=1`.
  - A list with a profile column but no key column (the Termius CSV) has no Keys tab, and says so,
    pointing at the lists that do.
  - **Columns**, each with its value in the first row, so a cryptic name says what it holds.

  Everything is ticked to start with, which means everything, including profiles and keys added later.
  The box in a table's header ticks all, none or (half-ticked) some of the rows the search shows; each
  tab counts what is ticked (`1/4`). Ticking nothing in a list disables *Download* and says why. A
  row count shows only when some row has more than one, and a list longer than eight gets a search box.

  On the right, a box leaves out rows containing some text, and the first 25 rows show as the file will
  hold them. The summary counts rows and columns (`1 of 9 rows · 7 of 7 columns`), with a badge per
  reason rows are left out (`4 in other profiles`, `4 for other keys`, `2 containing "staging"`), whose
  × undoes that choice. The choice is remembered for that list in the browser, and *Reset* forgets it.
  The server does the shaping, so a script can too: `?profile=simtabi,adelsaiq` and
  `?key=simtabi_simbi-prd-web-00-ed25519` keep those rows (even with that column dropped),
  `?drop=user,port` leaves columns out, `?exclude=staging` leaves out rows containing that text, and
  `?preview=1` answers with the preview as JSON, including every profile and key with its row count and
  the rows left after each filter.
- **The command palette**, Ctrl+K (⌘K on a Mac), `/`, or the search box in the header, jumps to
  any page, opens the add-a-profile, host or token panel, or starts a download, as you type. It
  groups what matches under Pages, Actions and Downloads, shows each entry's shortcut, and says so
  when nothing matches.
- **Keyboard shortcuts.** `?` lists them all. `g` then a letter goes to a page (`g h` Hosts, `g k`
  Keys, `g t` Auth tokens, `g ,` Settings, …) and `n` then a letter opens a form (`n p` profile,
  `n h` host, `n t` token). They never fire while you type in a field or while a dialog or panel is
  open, and the switch in the `?` sheet turns the single-key ones off for that browser; Ctrl+K
  always works.

| Page | Shows |
|---|---|
| Overview | the state rows (`overview.Rows`), each problem with the command that fixes it and a button that previews the fix or opens the page that makes it (`init` and `migrate` stay CLI-only); counts; key health, auth tokens and snapshots; quick actions; hosts by profile; the newest file events; keys due for rotation; recent changes |
| Profiles | each profile's category, key scope, key store, and host and key counts. **Add** takes a code (`--code`); **Delete, revoking or purging…** runs `ssh profile delete --revoke/--purge` as a job |
| Hosts | every host by profile, with its extra names, how ssh reaches it (`vm`, `cloudflared`, `direct`, `jump <host>`) and each of its other routes (a variant such as `warp-<alias>`) as a row under it. **Add a host** generates the alias from an environment and role when it is left empty (`--env`, `--role`); **Add a VM host** takes a key name (`--key-name`); **Add hosts in bulk** takes tags and can reconcile after (`--tag`, `--reconcile`, always `--no-pin`). A host's page shows its manifest entry, its deployments, the block rendered into `~/.ssh/config`, and the host keys pinned for it; its Delete links to `ssh host delete --revoke/--purge` as a job |
| Keys | every key with its fingerprint and expiry, and the reserved keys (keys no host uses, kept on purpose). A key's page shows its public key and fingerprint, each with a copy button, where the key is deployed and every operation that touched it. A `.pub` that is not a single public key line is not shown |
| Snapshots | every snapshot. A snapshot's page diffs it against `~/.ssh` now or against another snapshot |
| History | the [`history`](history.md), filtered the same way. An operation's page shows its events and the manifest before and after |
| VMs | the VM hosts and their VMs' state, their Docker contexts (with an on-demand engine check), the pending `ssh vm sync` plan, the enabled hypervisors and their VMs, the declared devboxes (planned ones without a VM yet), the reserved keys, the loose keys that could be adopted, and whether the daily sync is scheduled |
| Auth tokens | the installed auth tokens (tool, host, user, whether a secret is set, file - never the secret), each tool's file with its mode and how many entries are installed, configured and resolvable, what `token apply` would skip, and the token audit, as `authama token list`, `token status` and `token audit` print. The audit card counts what to fix, what is owner-only and what is not set up; a file others can read has a *Make it owner-only* button (a preview of `doctor --fix`), a `.gitignore` that misses secret files offers the lines to add, and the tools with no file fold into a list, each opening *Add a token* for that tool. The scope bar reads a project (`--project`) or another token config (`--config`), and set, delete and apply then write the project's files; apply also takes `--source` and `--target` |
| SSH config | every file the manifest renders into `~/.ssh` and whether the files on disk match it, as `authama ssh config show` and `ssh config check` print |
| SSH folder (`/ssh-folder`, Help → SSH folder diagram) | `~/.ssh` drawn as a tree, each key and file labelled from the manifest, with a copy button and the counts: [below](#ssh-folder) |
| Tool integrations (`/integrations`, Help → Tool integrations) | each tool authama can hand its hosts to - OpenSSH, Termius and every `export hosts --format` client - with the hosts and routes its export writes, the ones it leaves out and why, its import notes, a download and the command: [below](#tool-integrations) |
| Termius import (`/termius`) | the Termius CSV of the hosts chosen, previewed as Termius reads it, with what was left out and the key to attach to each host: [below](#termius-import) |
| Git identities (`/git-sign`) | each profile's git identity - email, name, signing key, directories - and whether it is applied; set, change or remove one, apply, and point other checkouts at a profile, each through the preview (the manifest diff and every line of the git files). **Check a checkout** reads how it commits and its commits' signatures; **Clone through a profile** gives the URL and the `ssh git clone` command. `allowed_signers` is shown (public keys only). See [git](git.md#in-the-web-ui). **Remote mode** shows checkouts' origin modes and switches them through the preview, as `ssh git status` and `ssh git use` do |
| Structure (`/structure`) | the SSH folder as a tree - categories, profiles, their keys (including `tools/<tool>/` folders) and hosts - and the keys found outside it, each with a move menu and evidence; drag a key onto a profile or onto `tools/<tool>/` to choose the same move. **Preview the moves**, **Dismiss**, and a purpose-rules editor (remember a rule, enable auto-apply). See [ssh structure](structure.md#in-the-web-ui) |
| Tools (`/tools`) | declared tool keys under `tools/<tool>/` (git signing, docker, …) and whether each file is present. Moves are approved on Structure. See [ssh tool](tools.md) |
| Services (`/services`) | reachability services (Cloudflare Access, WARP, Tailscale, …), catalog entries, host attachments, and read-only health checks. Health never starts a tunnel or changes WARP. See [ssh service](services.md) |
| Move setup (`/setup`) | what the setup document holds (profiles, providers, settings, token config, the token variables by name), **Download the setup document** (`/setup/export.json`; no key and no token value), and an import form that takes a pasted document through the preview with a keep / replace / stop choice for what differs: see [setup](setup.md#in-the-web-ui) |
| Export / Import (`/transfer`, the header button) | **Export**: tick any of the exports (Termius CSV and its groups, flat ssh config, setup document, structure, git identities and `allowed_signers`, tokens and the lists), **Preview** each file's size and first lines, **Download zip** (`/transfer/pack.zip`; no key and no token value; `export pack` at a terminal). **Encrypted export**: the full export under a passphrase and the owner PIN, sent straight to the download. **Import**: upload a setup document, export zip or encrypted export; it is told apart, listed by name only, and imported through the preview. See [export](export.md#export-pack) and [setup](setup.md#in-the-web-ui) |
| Doctor, Audit | the reports `authama doctor` and `authama ssh audit` print |
| Validate | every validate check on one page, run when you open it: the manifest loads and passes its rules, `authama settings validate`, `authama ssh validate` (each keypair parses, matches and has safe permissions) and `authama ssh config check`. A manifest that does not load fails the two checks that need it rather than reporting them clean. Reads only |
| Events | every change seen to a tracked file, with the authama operation that made it, as [`authama events`](events.md) lists them; filtered by area |
| About | this build (version, commit, Go, platform), the user and machine it runs as, this computer (OS and version, build, kernel, architecture, model, processor, cores, memory, uptime, read from the OS without running a command), where it keeps things, links to the documentation and the source, and the third-party licences of the bundled front-end assets |
| Owner & PIN | whether the home is [bound to its owner](owner.md), where the sealing key is kept, whether a PIN and fingerprint unlock are on, and whether the sealed files match, naming each one changed outside authama. Changing any of it is done at a terminal, which proves the OS account; the page shows the commands |
| Repair | what is wrong with the home, `~/.ssh` and the token files, the fixes made as one previewed change (tick areas for `--area`; none fixes every area), and a factory reset; see [repair](repair.md) |
| Settings | the colour theme (light, dark, or following the system); where the config home, state home, `.env` and `authama.json` are, and what `authama settings validate` reports; every setting in a card for its section, with its description, value and where it came from. **Edit** opens a form whose input fits the setting and saves it into `authama.json`, previewed (the server uses it at once unless the environment or `.env` sets it); **Go back to the default** removes it; *Create a backup key* shows while no backup recipient is set. The same as `authama settings path`, `show --effective`, `validate`, `set`, `unset` and `backup-key` |
| API tokens | the read API's tokens: name, scope, dates, last use. **Make token** (name, days until it expires) and **Revoke**, each behind the PIN; a new token is shown once, in the answer to its form, with a copy button, and never again. The same as `authama api token create`, `list` and `revoke` |
| Webhooks | the endpoints, their events and how delivery stands, never a secret. **Add endpoint**, **Test**, **Turn off**/**Turn on**, **Remove** and **Deliver now**, each behind the PIN; a new endpoint's signing secret is shown once. The same as `authama webhook add`, `list`, `test`, `disable`, `enable`, `remove` and `deliver` |
| Third-party licences | the licences of the web UI's bundled front-end assets (Tabler, Tabler Icons, Bootstrap, Popper), at `/about/licenses` |

### <a name="tables"></a>Tables

Every data table fits its card at any width:

- **Long values wrap.** Commands, paths and hostnames break where they must; short names such as an alias
  stay on one line.
- **Below 1200px a table is one card per row**, each value under its column's name, so a laptop, tablet or
  phone never scrolls a table sideways. Without JavaScript the table keeps its normal layout.
- **Copy from any table.** Right-click a cell, or focus it and press the context-menu key or Shift+F10, for
  **Copy this cell**, **Copy this row**, **Copy the <column> column** and **Copy the table**. Rows and the
  table are tab-separated, so they paste into a spreadsheet as cells; only rows a search or page shows are
  copied, an Actions column is left out, and a placeholder such as the Termius CSV's *never written*
  password copies as empty. Selecting text first keeps the browser's own menu.

`TestEveryDataTableCopiesAndStacks` fails on a template table without `data-copy-cells` and `data-stack`,
and `e2e/web/tests/tables.spec.ts` checks every page at 1440, 1200, 1024, 768 and 375px and the copy menu.

## Changes

These changes can be made from the pages:

| Change | Where | The same as |
|---|---|---|
| Add a profile, optionally in a category and with a key comment | Profiles | `authama ssh profile add [--category] [--key-comment]` |
| Change a profile's key comment | Profiles | `authama ssh profile edit --key-comment` |
| Change a profile's key scope | Profiles | `authama ssh profile edit --key-scope --key-name` |
| Delete a profile | Profiles | `authama ssh profile delete --yes` |
| Delete a profile and its key files | Profiles, ticking *and its key files* | `authama ssh profile delete --purge --yes` |
| Move a profile to a category | Profiles | `authama ssh profile edit --category` |
| Change the naming rules, for every profile or one | Naming | `authama ssh naming set [--profile] …` (only the fields changed) |
| Change how new keys are named | Naming | `authama ssh naming key-template <template> --yes` |
| Set or clear a profile's code | Naming (a profile's menu) | `authama ssh profile edit <name> --code` |
| Add a host, or a VM host; a host's key name, provider, token variable and proxy are under *More options* | Hosts | `authama ssh host add [--key-name] [--provider] [--token-env] [--proxy]`, `authama ssh vm add` |
| Add or update hosts from specs | Hosts | `authama ssh host apply --host … --yes` |
| Create a VM host's Docker context | the host's page | `authama ssh vm docker-context` |
| Sync the VM hosts with their VMs (optionally replacing changed pins) | VMs | `authama ssh vm sync --yes` (`--repin`) |
| Adopt a loose key as a VM host's key | VMs | `authama ssh vm adopt-key <key> <profile> <alias> --hypervisor … --vm … --user … --yes` |
| Install or remove the daily VM sync | VMs | `authama ssh vm sync --install-schedule` / `--remove-schedule` |
| Edit a host's hostname, user, port or tags, and under *More options* its key name, provider, token variable or proxy (*None* clears it) | the host's page | `authama ssh host edit [--key-name] [--provider] [--token-env] [--proxy]` |
| Delete a host and its pins | the host's page | `authama ssh host delete --yes` |
| Delete a declared key that no host uses | Keys | `authama ssh key delete --yes` |
| Reserve a loose key, or a profile's key no host uses (keep it on purpose) | Keys | `authama ssh key reserve <key> --for … --note … --yes` |
| Drop a key's reservation | Keys | `authama ssh key unreserve <key> --yes` |
| Re-render `~/.ssh/config` | Overview, SSH config | `authama ssh config render --yes` |
| Take out hand-written `Host` blocks the managed block already reproduces (the config is copied first; a block that differs stays and is listed) | SSH config | `authama ssh config adopt --yes` |
| Reconcile: mint missing keys, record keys on disk, render | Overview | `authama ssh reconcile --yes --no-pin` |
| Mint a profile's or host's missing keys | Keys | `authama ssh keygen <target> --no-pin --yes` |
| Rebuild one key's `.pub`, a profile's, or every key's | Keys (row menu, or *Rebuild public keys*), a key's page | `authama ssh key regen-pub <profile/key \| profile \| --all> --yes` |
| Import this machine's ssh config, or the config home's | Profiles → *Import an ssh config* | `authama ssh import <config> [--force] --yes` |
| Move the key root | Keys → *Move the key root* (the new name typed twice) | `authama ssh key root <dir> --yes` |
| Add a key, optionally wired to a host | Keys | `authama ssh key add` |
| Prune old snapshots | Snapshots | `authama ssh snapshots prune --keep` |
| Restore a snapshot | the snapshot's page | `authama ssh snapshots restore <id> --yes` |
| Fix file modes, token files included, and drop the records of keys that are gone | Doctor, Auth tokens | `authama doctor --fix` |
| Write an editable `providers.json` | Doctor | `authama ssh providers --export` |
| Create a starter `authama.json` | Settings, when there is none | `authama settings init` |
| Make or revoke an API token | API tokens | `authama api token create <name>`, `revoke <name>` |
| Add, test, pause or remove a webhook; deliver now | Webhooks | `authama webhook add`, `test`, `disable`, `enable`, `remove`, `deliver` |
| Remove stale pins and records, optionally adopting pins first | Doctor | `authama ssh clean --yes [--adopt]` |
| Write an encrypted bundle | Snapshots | `authama ssh bundle [--keep]` |
| Send the desktop alert, if one is due | Audit | `authama ssh audit --notify` |
| Send a test notification | Audit | `authama ssh notify test` |
| Remove an installed token | Tokens | `authama token delete <target> <host>` |
| Write the token config's credential files | Auth tokens | `authama token apply` (a Docker registry in a credential store follows `_settings.docker_creds_store`, and is refused when it is unset, since a page cannot prompt) |
| Add or replace one token | Auth tokens | `authama token set --service\|--target --server [--username] [--scope] [--creds-store-mode]` |
| Write a starter `tokens.json` | Auth tokens, when there is none | `authama token init [--target …]` |
| Import an auth-token-manager config | Auth tokens, when the config in use is at its location | `authama token import` |

The token apply resolves secrets from the environment `authama serve` was started
in, so a variable set in another terminal is not seen.

**Adding a token is the one form that takes a secret.** The secret goes to the server with the
preview, and straight into memory: the preview page and its confirmation carry a random reference
in its place, never the secret. The reference works once, for the browser session that made it, for
15 minutes, and is forgotten when the change is made; nothing writes it to disk but the tool's own
credential file. The preview names the file and host it writes, and says the secret is not shown. A
secret posted with any other form is refused. Revealing a stored token and copying one stay in the
terminal (`token list --reveal`, `token copy`): a page never shows a secret.

Each change takes two steps:

1. **Preview.** The change runs for real against a private, throwaway copy of the home. The copy
   holds the config files (`manifest.json`, `inventory.json`, `providers.json` and `authama.json`; never
   `.env` or the age identity), plus the files from `~/.ssh` that a snapshot may hold: config,
   `known_hosts` and public keys. No private key is copied. The page shows the command line it
   stands for, what authama would say, and a diff of every file the change would write.
2. **Confirm.** authama takes the lock, then previews the change again. If the new preview differs
   from the one you saw, the change isn't made: someone else may have changed the home since
   (a CLI command, the menu, another tab). The page shows the new preview to confirm instead.
   Otherwise authama ssh snapshots `~/.ssh`, makes the change, releases the lock, and links to the
   change in the [`history`](history.md), where it shows with source `web`.

The lock is held only while a change is checked and made, never while you read a preview.

**Where the copy has no file, a placeholder stands in.** A private key's place in the copy holds an
empty placeholder file. It tells a command the key exists, so the key is never minted again, but it
holds nothing of the key. Copied files keep their modification times.

**Changes that mint a key.** A preview of `reconcile`, `keygen` or `key add` mints throwaway keys in
the copy, and the page says so. Confirming mints new keys, so their fingerprints differ from the
preview's; everything else comes out as shown. These changes never overwrite a key that exists,
never take a passphrase, and never pin hosts, which needs the network. They're refused for a profile
kept in 1Password: a preview mints for real, and in a vault that would leave an item behind.

**Files the copy cannot show.** A purge deletes private keys, and a category move carries them to a
new directory. The copy holds them only as placeholders, so the preview lists each one the change
would remove or create, by path, without its contents. That list is bound to the confirmation too.

**Deleting a profile's key files** always writes an encrypted backup of `~/.ssh` and the config
first, as the CLI does, so it needs `AUTHAMA_AGE_RECIPIENT` set where `authama serve` runs, and
`age` installed. There is no `--no-key-backup` on the web.

**Changes with effects outside the copy.** Prune and fix list what they would do outside the copied
files: the snapshots they would remove, the paths whose modes they would fix. A bundle, a Docker
context and the notifications act outside the home altogether, so a preview never runs that part;
it lists what confirming will do, and only confirming does it. The confirmation is bound to those
lists too. Prune, bundle, the Docker context and the notifications take no snapshot first, as their
commands take none.

**Restoring a snapshot** previews exactly what it puts back: the copy is restored from the
snapshot, and the page shows the diff against `~/.ssh` now. The confirmation names the snapshot
file. Confirming snapshots `~/.ssh` first, then restores. A snapshot that still holds private keys
is refused here, as its page refuses to open it.

**Exports download.** The hosts page offers the flat `ssh_config` (`authama ssh config export --flat`)
and the Termius CSV grouped by profile (`authama export hosts --format termius`) as downloads, and leads to the
[Termius import](#termius-import) for everything else. `/exports/termius-hosts.csv` also takes `?include_git=1` and
`?termius_groups=` (any `--termius-groups` value). Nothing is written to the home, so `--read-only` keeps them.

### <a name="tool-integrations"></a>Tool integrations

**Help → Tool integrations** (`/integrations`, `h i`) opens one card per tool: OpenSSH (and anything that
runs `ssh`, such as git, scp, rsync, VS Code Remote and JetBrains Gateway), Termius, and each client
`authama export hosts --format` writes. Each card reads that tool's export from the manifest, so its
lists match the file its **Download** writes:

- the hosts and routes it gets, variants such as `warp-<alias>` included;
- the ones it leaves out, with the reason the export gives (a host reached through Cloudflare Access or
  a VM is left out of a tool that connects by itself, and its direct routes go in instead);
- the notes on finishing the import, and the same export at a terminal.

**View details** on each card opens that tool's page (`/integrations/<tool>`, for example
`/integrations/iterm2`): every host and route it gets with its hostname, port, user and route, what it
leaves out and why, the import notes, and a preview of each file the download writes. OpenSSH's leads
to [SSH config](#pages) and Termius's to [Termius import](#termius-import), which already show that.

A tool marked *runs ssh* reads `~/.ssh/config`, so every route works there as written. The page only
reads; no export carries a private key.

### <a name="ssh-folder"></a>SSH folder

**Help → SSH folder diagram** (`/ssh-folder`, `h f`) draws `~/.ssh` as it is on disk, as
`authama ssh structure diagram` prints it: the files OpenSSH reads, each category's `config`, every profile's
keys (both halves on one line as `name{,.pub}`) and the shared `tools/` folder last. Each line says what it is:
which hosts use a key, and which profile owns a tool key (`git-signing, owned by personal/imanimanyara`). The
counts close it (profile groups, owners, key pairs and key files, config and host files), and **Copy** takes the
whole text. Dot-files, sockets and the `old/` rotation archives are left out. The page only reads.

### <a name="termius-import"></a>Termius import

**SSH → Termius import** (`/termius`, `g u`, or **Termius import** on the hosts page) does on one page what
`authama export hosts --format termius` and `authama ssh termius keys` do at a terminal. It only reads, so
`--read-only` keeps it.

- **Choose** (left): the **Groups in Termius** scheme, one radio each for `profile`, `category/profile`,
  `profile/env`, `category/profile/env` and `none`, each with the group one of your hosts would get, so the
  choice shows what it does; **Include git hosts**; a tick box per profile, environment, role, tag and status,
  with how many hosts each has; and **Only hosts containing** / **Leave out hosts containing** text. Ticking a box
  or a scheme shows the new CSV at once; the text fields apply on Enter or **Show the CSV**. Every choice is in
  the address, so a link keeps them.
- **The CSV**: how many of the chosen hosts go into the file, the rows as Termius's template lays them out
  (`Groups` first; `Password` is never written), the file as text, **Copy CSV**, and **Download**, which is the
  same selection through `/exports/run`. Under it, what was left out and why (a ProxyCommand host, a git host),
  and the same export as one command line with a copy button.
- **Jump hosts**: a host behind a `ProxyJump` raw option is named with its jump host, to set as its **Host
  Chain** in Termius.
- **Import into Termius**: the steps, from **Hosts → New Host → Import → CSV**.
- **Attach the keys**: each host in the file with the label to give its key in Termius's Keychain and the key
  file's path, each with a copy button, and the command that copies the private key:
  `authama ssh termius keys <host> --clear-after 60s`, then `authama ssh termius keys --clear`. A key kept in
  1Password says to add it from 1Password.

The page does not copy a private key itself. Nothing secret is copied from a page (see *Copying* above): a
private key would have to reach the browser to land on its clipboard, where any page script, extension or
clipboard history could read it, and with `--allow-remote` the browser is not even on the machine that holds
the key. The terminal command reads the key on this machine, asks for the owner PIN when one is set, and
empties the clipboard after 60 seconds.

**A preview or a review answers its form, and has no address of its own.** Reloading one, going Back
to it, or a server restart reloading open pages into a new build used to ask for its address and show
*Not found*. The restart's reload now goes back to the page the form was on, and the address itself
says that the page answered a form and that nothing was changed, with links to the Overview and the
History.

## Jobs

Deploying, rotating and rolling back reach the hosts that use a key, and pinning host keys asks
hosts for theirs, so no copy can preview them. Each runs as a **job**:

1. **Review.** The review is a page of its own, never a slide-in panel. For rotating,
   revoking or deleting chosen keys it is also where the keys are chosen: the picker sits
   at its top, ticked as chosen, and opens with nothing chosen from Keys, Profiles, SSH ›
   Tasks or the palette. It is titled for the job
   (*Rotate 10 keys*), with a trail back to where the job was chosen; Cancel goes back there.
   The checks, steps and keys are on the left, and a column on the right stays in view as you
   scroll: what the job reaches, whether it writes a backup, how to undo it, its options, and
   its Start button. A rotation's options (*Skip the encrypted backup*, *Go on when a login
   cannot be verified*, *Force: replace what cannot rotate in place*, *Take the previous key off
   servers*) review it again as soon as one is turned. *Take the previous key off servers* is off
   by default and on by default under Force, where it says why; the column's **Previous key** line
   says whether the key in `old/` is kept or taken off servers, then dropped (see
   [rotate](rotate.md#the-previous-key-keep-or-evict)). A forced rotation is titled *(forced)*, warns that it can lock you out of a host
   until the replaced key is deployed, starts from a red button and asks in a red dialog;
   see [rotate](rotate.md#forcing-a-rotation). **Before it starts** lists the
   checks it must pass: no other job running, and, for one that writes an encrypted backup first, a
   backup recipient set and `age` installed; a check that fails is marked, offers its fix (*Create a
   backup key*, or *Use a key you have*, which opens that setting in Settings), and the job cannot
   start until it passes.
   **What it does, in order** numbers its steps, **One at a time** lists the keys it works through,
   and the command it is the same as is shown for reference, with a copy button. **Start: Rotate 10
   keys…** opens a dialog that asks once more; **Dry run: test every key**, beside it, tests the
   rotation and changes nothing (each server answers and the current key logs in; a target that
   takes keys by hand is named; with Force on, it tests the forced rotation, and passes when every
   key would be rotated or replaced here), and the *Skip the encrypted backup* option makes a clean rotation with no
   bundle, also when the backup check fails for want of a recipient. After a fix started from a review, the done page
   offers **Review the job again**; a job that cannot be undone (revoke, delete) asks in
   red.
2. **Run.** The job starts, and its page (a page of its own too, as is an operation in the
   history), titled for the job with every option it was started with as badges beneath the title
   (*Dry run (check)*, *Force: replace what cannot rotate in place* in red, *Go on when a login
   cannot be verified*, *Skip the encrypted backup*, and the scope), and its full command, every
   flag included, beneath that, shows
   the output as it comes in a console: each line's status word (ok, FAIL, paste, skip, WARNING)
   in a fixed column as a coloured badge, the host or key in its own colour, nested lines indented,
   and failures tinted; it follows the newest line unless you scroll up. Above it is a progress card: a
   spinner, the time so far, and for a job that works through several keys or hosts (rotate,
   revoke or delete keys, pin host keys) a bar with *3 of 10 · 30% · about 1m 20s left* and the key or host under way. The time
   left is the pace of the ones already done applied to the rest, so it shows once the first has
   finished. A job that works through keys lists each one below the bar, in order: waiting,
   running (with a spinner), done or failed, updated as it goes. When the job needs you (pasting a
   key where a target takes it by hand), a card says it is waiting, which step it is on, and what to
   do, with the text to copy. Only the sign-in that started a job can answer or cancel it, after the
   same PIN step-up as any change; any other sign-in sees the page read-only, with a note saying so
   (see [Security](#security)). A job that is one step shows a moving bar and says it gives no percentage.
   Every job shows its output as a **summary**, drawn as it goes: a rotation (of one key or
   many) and its dry run, revoking or deleting chosen keys, a deploy and a rollback (a row per
   host), restoring a bundle (a row per key it laid back, with its fingerprint), and pinning
   host keys (a row per host: pinned, already trusted, or not pinned and why). It reads: each key waiting (·), under way (›), then
   with its result, grouped by owner and project in columns (key, via, result, reason), each
   explanation once as a numbered note, **Needs you**, and the command for the failed keys;
   every line the job printed is folded beneath under **Full log**. A slim progress bar sits
   above it while it runs. When keys did not go through, a **Next** card offers **Review the
   failed keys again** and, for a rotation, **Review again with Force**; see
   [rotate](rotate.md#rotating-a-batch).

| Job | Where | The same as |
|---|---|---|
| Deploy a key to every host that uses it | the key's page | `authama ssh deploy <profile/key> --yes` |
| Rotate a key | the key's page | `authama ssh rotate <profile/key> --yes` |
| Roll a key back to its predecessor | the key's page | `authama ssh rollback <profile/key> --yes` |
| Rotate a profile's keys, or every key | Profiles | `authama ssh rotate <profile> --yes`, `authama ssh rotate --all --yes` |
| Restore an encrypted bundle from `dist/` | Snapshots | `authama ssh restore <bundle> --yes` |
| Pin one host's keys, after you have seen their fingerprints | the host's page | `authama ssh knownhosts pin <alias>`, answered yes |
| Rotate, revoke or delete chosen keys | Keys, or Actions | `authama ssh rotate <keys…> --yes`, `authama ssh key revoke <keys…> --yes`, `authama ssh key delete <keys…> --yes` |
| Pin a profile's hosts, or every host (trust on first use) | Hosts → Pin host keys | `authama ssh knownhosts init <profile> --yes`, `authama ssh knownhosts init --all --yes` |

- **Not in dev mode.** Deploy, rotate and rollback reach real servers, so under `--dev-root` the key
  and profile pages say so instead of offering them, as the CLI refuses them. A bundle restore is
  local, and pinning host keys only reads them and writes the sandbox's own `known_hosts`, so both
  are offered.
- **One job at a time.** Starting a second while one runs takes you to the one running. No change
  is previewed or made while a job runs.
- **Nothing a job runs can prompt.** `ssh` and `ssh-copy-id` run with stdin closed and
  `BatchMode=yes`, so a target that needs a password fails at once, with a note to deploy it from a
  terminal. A terminal is where the CLI still asks.
- **Rotate asks you to paste a key.** A target that takes the key by hand, such as a panel, pauses
  the job with the new public key shown for copying. Confirm once it is pasted; authama then logs in
  with it to prove it. Rotate writes an encrypted backup first, so it needs
  `AUTHAMA_AGE_RECIPIENT`.
- **Rotating many keys** reviews the keys it will rotate, then rotates each a host uses in turn. A
  key that fails is left as it was, and the rest go on. Cancel stops before the next key.
- **Restoring a bundle** decrypts with the identity file in `AUTHAMA_AGE_IDENTITY_FILE`, as set
  where `authama serve` runs; the web takes no identity and no passphrase. Only a bundle in the state
  home's `dist/`, named as `authama ssh bundle` names them, can be restored here.
- **Rebuilding a `.pub` reads the private key where it is.** A preview's copy holds no private
  key, so the rebuild derives each public key from the real one, as `ssh-keygen -y` does for the
  command: it reads the key and copies nothing of it. The preview shows the `.pub` it would really
  write. A key with a passphrase is skipped with the command to derive it by hand, as in the
  terminal; nothing asks for a passphrase.
- **Import** reads only the configs this machine has: the managed `~/.ssh/config`, and a config
  home's `ssh/config`. The form names one; it never takes a path, so another machine's copy is
  imported from the terminal. A manifest with profiles is replaced only when you tick *Replace*,
  as the terminal needs `--force`, and it is backed up first. A key the import would copy in from
  outside the managed tree is listed in the preview, which copies none.
- **Cancel** stops a job at its next step, never inside one. A rotate waiting on you is answered no.
  Like an answer, it is open only to the sign-in that started the job, and asks for the PIN once
  five minutes have passed.

Some changes are terminal-only:

- overwriting a single key (`keygen --force`) outside a forced rotation, and passphrases;
- revoking a key from its targets (`--revoke`), and restoring a bundle from anywhere but `dist/`, or
  with an identity that has a passphrase;
- `--no-key-backup` for anything but a rotation;
- importing from any folder but `~/.ssh` and the config home.

`--read-only` serves none of the changes in the table above, and the pages show no forms.

## What it will not do

- **Hold the lock while you read.** It holds the lock only while it checks and makes a change you
  confirmed.
- **Open a snapshot that holds private keys.** A snapshot written before private keys were left out
  is listed but never opened. `authama ssh snapshots prune --keep 0` removes it.
- **Show private keys.** Pages read public keys, `known_hosts` and config only.
- **Print a token or reveal a secret.** `token show`, `token list --reveal` and `token copy` stay in
  the terminal. So do a key passphrase, `keygen --force` and the other commands
  [CLI and web parity](../reference/cli-web-parity.md) lists as CLI-only by design.
- **Create the history from a page view.** A page reads `log/history.db` if it exists. Only a change
  creates the database or imports into it, and only while it holds the lock.

## Security

- **PIN.** When the home has an owner PIN (see [owner binding](owner.md)), the sign-in link opens an
  unlock page first, and no other page opens until the PIN is given. Every change and job confirmation
  asks for it again once five minutes have passed, and so do answering a job's question and
  cancelling a job (`POST /jobs/{id}/answer` and `/cancel`, review R-GAP-06). Wrong PINs share the
  command line's lockout. Without a PIN set there is no step-up anywhere.
- **Jobs belong to the sign-in that started them.** A job records the session that started it, by a
  random id of its own (never the session cookie). Only that session answers or cancels it; every
  other signed-in session watches it read-only: its page shows no answer or cancel controls and says
  why, and a post answers 403. Signing out and in again is a new session, and not the owner. A job
  with no web session behind it (none is started that way today) is read-only to every session.
- **What the PIN does not guard, by decision.** Ticking a checklist item and saving an export
  selection (`/checklist/*`, `/api/export/selections*`) change only authama's own notes and saved
  views, never a key, a host or a server, so they take no PIN step-up: the owner's decision on
  R-GAP-06 (2026-11-16). They still need the session and its CSRF token.
- **Export / Import never shows a secret.** The export zip holds no private key and no token value.
  The encrypted full export is a POST that needs the form token, the owner PIN (within the step-up
  window) and a passphrase typed twice. It is written to a private temporary folder in the state home,
  sent as the download and removed, and nothing of it is rendered. An uploaded encrypted export is
  opened only to list its key files and token variables by name. The file and its passphrase then
  wait in the session's secret stash (15 minutes, used once), and the page carries only random
  references to them. A read-only server offers neither the encrypted export nor an import.
- **Linking to a running server proves the control key without sending it.** `serve`, finding a
  server already running, asks for a challenge and answers it with an HMAC proof. The server proves
  itself back the same way, each proof is single-use and time-limited, and only a loopback request that
  was not forwarded is answered (audit P-02). A server from an older build is replaced by the launch
  (see [every launch checks the server](#every-launch-checks-the-server)).
- **Bounded requests.** A request body over 1 MiB is refused with 413 before it is parsed; headers
  are held to 64 KiB, a body must arrive within 30 seconds, and `Permissions-Policy` turns off every
  device API (camera, microphone, location, USB and the rest).
- **CSV downloads** never hold a secret, and a cell that a spreadsheet would read as a formula (one
  starting `=`, `+`, `-` or `@`) is written with a leading apostrophe.
- **Loopback by default.** A non-loopback `--addr` is refused unless you pass `--allow-remote`, and
  even then it serves plain HTTP. An SSH tunnel is better:
  `ssh -L 7822:127.0.0.1:7822 <host>`.
- **Host check.** The server answers only to `127.0.0.1`, `localhost` and `::1` at its port, plus
  any `--allow-host`. That stops a page on another site from rebinding its name to this machine.
- **Sign-in links work once.** A link signs one browser in, within 10 minutes; a used or old one is
  refused. A link preview (`HEAD`) does not use it up.
- **The link stays off every command line.** Any local user can read another's process arguments
  (`ps -eo args`), and could use a link seen there before your browser does. So `authama serve`
  never hands the link to `open`, `xdg-open` or the browser: it writes an owner-only (0600) page,
  `serve-open-*.html` in the home's state directory, that redirects to the link, and opens that page.
  The page is removed a minute after the launch or when the server stops; one left by a launch that
  reused a running server is removed by the next launch once its link has expired. The printed
  address and `--token-file` are unchanged.
- **Sessions end.** After 8 hours without a request, or 24 hours after signing in, or on **Sign out**
  (`POST /signout`, held to the same origin and form token as any change).
- **A restart's handoff stays off the environment.** The sessions, form tokens and control key a
  restarting server passes on go in an owner-only temporary file, which the new server reads once and
  removes; the environment carries only its name.
- **Session cookie.** `HttpOnly` and `SameSite=Strict`. Every change is also held to the page's own
  origin and a per-session form token.
- **Remembered browsers.** See [remembered browsers](#remembered-browsers): a rotating, hashed,
  `HttpOnly`, `SameSite=Strict` cookie that signs in on `GET` only, and is forgotten on sign-out, on
  reuse, from Settings or with `serve browsers forget`. Nothing signs a browser in for being local.
- **Logged.** Sign-ins (by link or remembered browser), refusals, reuse and sign-outs go to
  [authama.log](logs.md), with the browser's id but never a cookie, token or link.
- **Forms take names, never paths.** Profile, host and key names must be letters, digits, `.`, `_`
  and `-`. A hostname or user with a control character in it is refused, so a form cannot smuggle a
  line into `~/.ssh/config`.
- **Headers.** Every response sends a strict Content-Security-Policy with no inline script or style,
  plus `nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: same-origin` (no referrer leaves for another
  site) and same-origin COOP and CORP.
- **No network from the page.** The page loads nothing from the network: Tabler, its icons and the
  page's own script are embedded in the binary. The server itself reaches out only when you turn
  [webhooks](webhooks.md) on, and then only to https endpoints on public addresses unless
  `webhooks.allow_private` is on.
- **The read API is separate.** With `api.enabled` on, `/api/v1/` answers API tokens only, never the
  browser's session, and the pages never answer an API token; see [read API](api.md).

`--token-file <path>` also writes the sign-in address to a file with mode 0600, for scripts. Like
the printed address it works once, within 10 minutes.

## Flags

| Flag | Meaning |
|---|---|
| `--addr` | host, or host:port, to listen on (a port here pins it) |
| `--port` | port; pinned when given |
| `--allow-remote` | permit a non-loopback `--addr` |
| `--allow-host` | an extra Host header to accept, such as the name a proxy forwards as; it needs no `--allow-remote` while the server listens on loopback, and it widens the rebinding check, so name only hosts you control (repeatable) |
| `--read-only` | serve no route that changes anything, and show no form |
| `--no-open` | do not open a browser |
| `--token-file` | also write the sign-in address to this file |

## Updating Tabler

The embedded Tabler version is pinned in `src/internal/web/assets/vendor/TABLER_VERSION`. Three
targets manage it:

- `make tabler-check` reports a newer release.
- `make tabler-update` moves to the newest release.
- `make tabler-vendor` re-vendors the pinned version.

Each target checks every download against npm's integrity hash, then rewrites the files, the
licences, `MANIFEST.sha256` and `third-party-notices.md` together.

The set is shared with sange and imprimatur, which vendor the same Tabler, Tabler Icons, Popper
and Inter versions. sange's `src/internal/web/vendor.md` sets them, and authama and imprimatur
follow it. Bootstrap is the one difference: sange builds 5.3.9 from source, while `tabler.min.js`
bundles 5.3.8, which authama and imprimatur pin. So a bump starts in sange. Then edit
`TABLER_VERSION` here and in imprimatur to match and run `make tabler-vendor` in each. Moving
authama alone with `make tabler-update` puts it out of step.

The test suite checks this. When the sange and imprimatur checkouts sit beside this one,
`TestTablerPinsMatchSange` and `TestTablerPinsMatchImprimatur` read their pins from each one's
`origin/main` and fail on any difference. sange and imprimatur run the same comparison against the
other two. A missing checkout, as in CI, skips with the reason.

---

[← Docs index](../../README.md#documentation)

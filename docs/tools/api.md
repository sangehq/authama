# Read API

`authama serve` answers programs at `/api/v1/` with JSON when `api.enabled` is on: profiles, keys,
hosts, which tokens are set, the history, the event feed and doctor. It reads only, and it is off by
default.

## Turn it on

```sh
authama settings set api.enabled true
authama api token create ci          # prints the token once
authama serve
```

`serve` prints the API's address when it is on. Call it with the token as a bearer token:

```sh
curl -H "Authorization: Bearer $AUTHAMA_TOKEN" http://127.0.0.1:7822/api/v1/keys
```

## API tokens

| Command | What it does |
|---|---|
| `authama api token create <name> [--expires <days>]` | makes a token and prints it once; 90 days by default, `--expires 0` for never |
| `authama api token list [--json]` | the tokens' names, scopes, dates and last use; never a token |
| `authama api token revoke <name>` | the token stops working at once |

A token is `ama_` and 32 random bytes. authama keeps only its SHA-256, in `api-tokens.json` in the
state home (mode 0600), so the file holds nothing a caller could use. Every token has the `read` scope,
the only one there is. Making and revoking a token are recorded in the [history](history.md).

**System → API tokens** (`/api-tokens`, `g j` in the palette) lists the tokens, makes one (a name and the days
until it expires, 90 to start with, 0 for never) and revokes one, each behind the owner PIN when one is set and
the last was given more than five minutes ago. The new token is in the answer to the form that made it, once,
under a warning, with a **Copy** button and `Cache-Control: no-store`. It is never kept in the session or a URL,
and the page cannot show it again, since authama keeps only its hash. A read-only server lists the tokens and
shows the command instead of the form.

## Routes

Every route is `GET` (or `HEAD`) and answers JSON.

| Route | What it returns |
|---|---|
| `/api/v1` | the app, its version and these routes |
| `/api/v1/profiles` | every profile, as the [export](export.md) dataset has it |
| `/api/v1/keys` | every key: type, fingerprint, created, expiry, store, whether it is on disk, and its [recency](#key-recency) |
| `/api/v1/keys/{profile}/{key}` | one key with its recency, and the hosts that use it |
| `/api/v1/hosts` | every host with its SSH settings and status |
| `/api/v1/tokens` | which auth tokens are set and where; never a secret |
| `/api/v1/history` | operations, newest first; filters `since`, `until`, `command`, `source`, `host`, `profile`, `key`, `limit` (up to 500) |
| `/api/v1/history/{op}` | one operation by its id or its first 8 characters |
| `/api/v1/events` | a page of the [event feed](#the-event-feed) after `after`; `limit` (up to 500) and `type` (comma-separated prefixes) |
| `/api/v1/events/stream` | the feed as server-sent events, from `after`, `Last-Event-ID` or now; it ends with a `token_invalid` event once its token is revoked or expires |
| `/api/v1/doctor` | doctor's report: `ok`, the text, and the details |

An error is `{"error": {"code": "...", "message": "..."}}` with a matching status.

### Key recency

Each key carries a `recency` object, the same one `authama ssh key list --json` prints (see
[key lifecycle](key-lifecycle.md#recency-new-keys-and-ages)): `age` (since it was created, added or
rotated in), `events` (each with `kind`, `at` in RFC 3339 or a date, `ago`, its constraint `label`
and `tone`), `is_new`, `new_because` and `pill` (`label` and `tone`). The key-recency settings
(`keys.new_window_days`, `keys.new_events`, `keys.new_until`, `keys.age_pills`) apply as they do on
the command line. A key never minted has no events and an empty pill.

```json
"recency": {
  "age": "2 days ago",
  "events": [{"kind": "created", "at": "2026-11-14T09:30:00Z", "ago": "2 days ago", "label": "fresh", "tone": "info"}],
  "is_new": true,
  "new_because": "created",
  "pill": {"label": "new", "tone": "info"}
}
```

## The event feed

One ordered stream of what happened, read from the history database and the [file events](events.md)
log, so it holds changes made from the command line as well as the web. Each event is a
[CloudEvents 1.0](https://github.com/cloudevents/spec) event in structured JSON, in the same envelope
sange uses, so one receiver reads both:

```json
{
  "specversion": "1.0",
  "id": "op_0f9c2e1a7b3d4c5e",
  "source": "https://sange.sh/authama/install/7f3c2a9e5b1d4c60",
  "type": "com.simtabi.sange.authama.operation.finished",
  "subject": "operation/0f9c2e1a7b3d4c5e",
  "time": "2026-11-12T10:00:05Z",
  "datacontenttype": "application/json",
  "data": { "op_id": "0f9c2e1a7b3d4c5e", "command": "ssh rotate", "args": ["--all"], "made_from": "web", "result": "ok" }
}
```

| Type | When | Subject | Data |
|---|---|---|---|
| `com.simtabi.sange.authama.operation.finished` | a change finished, from the command line or the web | `operation/<op_id>` | `op_id`, `command`, `args`, `made_from`, `result`, `error`, `subjects`, `snapshot` |
| `com.simtabi.sange.authama.file.added`, `.file.changed`, `.file.removed`, `.file.mode-changed` | a watched file changed | `file/<path>` | `kind`, `area`, `path`, `changed_at`, `size`, `mode` |
| `com.simtabi.sange.authama.file.watch.started` | watching began | | `detail` |
| `com.simtabi.sange.authama.webhook.tested` | `authama webhook test` | `webhook/<name>` | `message` |

- **`source`** names this install by a random id, made once and kept in the state home. It never
  names the host or the user. Its base is the `events.source` setting: `https://sange.sh/authama/install/<id>`
  by default, or `https://simtabi.com/sange/authama/install/<id>` (see [the event identity](#event-identity)).
- **A path in your home** is written from `~` (`~/.ssh/config`), so no event names your account.
- **`time`** is when it happened: when a change finished, or when authama noticed a file change (the
  file's own time is `changed_at`).
- A `type` filter takes a type whole or without `com.simtabi.sange.authama.`: `file.` matches every
  file event. A filter written with either earlier prefix, `com.simtabi.authama.` or
  `sh.sange.authama.`, is read as the same filter on `com.simtabi.sange.authama.` (deprecated; see
  [the event identity](#event-identity)). `/events` returns `next`: pass it as
`after` to read on, and each event is read once. A file event is ordered by when authama noticed it, so
a change made while nothing was watching still comes after your cursor. The stream's SSE `id` is the
same cursor, so a client that reconnects with `Last-Event-ID` resumes where it stopped.
One token holds at most four streams open at once; a fifth is answered `429 too_many_streams`. A
stream's place is given back when it closes.


### <a name="event-identity"></a>The event identity is under com.simtabi

Simtabi LLC owns sange, so authama's reverse-DNS names sit under `com.simtabi`, as sange's do
(owner, 2026-11-17). The identity has had three generations; the second, under `sange.sh`, was
released on 2026-11-16 and replaced the next day:

| | Until 2026-11-16 | 2026-11-16 | Now (2026-11-17) |
|---|---|---|---|
| `type` | `com.simtabi.authama.*` | `sh.sange.authama.*` | `com.simtabi.sange.authama.*` |
| `source` | `https://opensource.simtabi.com/products/sangehq/authama/install/<id>` | `https://sange.sh/authama/install/<id>` | `https://sange.sh/authama/install/<id>` (default) or `https://simtabi.com/sange/authama/install/<id>` |
| desktop notifier app id | `com.simtabi.authama` | `sh.sange.authama` | `com.simtabi.sange.authama` |
| macOS `Authama.app` bundle id | `com.simtabi.authama` | `sh.sange.authama` | `com.simtabi.sange.authama` |

**The source has two forms, and a setting picks one.** `events.source` in `authama.json`
(`AUTHAMA_EVENTS_SOURCE`) takes `sange.sh`, the default, or `simtabi.com`:

| `events.source` | `source` |
|---|---|
| `sange.sh` (default) | `https://sange.sh/authama/install/7f3c2a9e5b1d4c60` |
| `simtabi.com` | `https://simtabi.com/sange/authama/install/7f3c2a9e5b1d4c60` |

```sh
authama settings set events.source simtabi.com   # or: AUTHAMA_EVENTS_SOURCE=simtabi.com in .env
```

Any other value is refused by `authama settings set` and reported by `authama settings validate`
([configuration](../configuration.md#settings-env-and-authamajson)). The install id after `install/`
is the same under both forms and in every generation, so a receiver can key on it alone.

**A receiver that matches on `source` or `type` must accept the new values.** authama's own filters
(`webhook add --event`, a saved webhook's `events`, `/api/v1/events?type=`, MCP's `list_events`)
still read a filter written with `com.simtabi.authama.` or `sh.sange.authama.` as the same filter on
`com.simtabi.sange.authama.`, so a webhook saved under either earlier prefix keeps receiving what it
asked for. That reading is deprecated and goes no earlier than v1.0.0; write filters without the
prefix (`file.`) and they never need changing. On macOS, the first notification after updating may
ask for permission again ([expiry](expiry.md#how-a-notification-is-shown)).

## Security

- **Off by default**, and `/api/v1/` answers 404 until `api.enabled` is on.
- **Reads only.** Any method but `GET` and `HEAD` is refused with 405.
- **API tokens only.** The browser's session cookie is never read on `/api/v1/`, so a page in a browser
  cannot use your signed-in session to call it, and the web UI's pages never accept an API token. The
  sign-in link's token is not an API token either.
- **Bad tokens are throttled.** After 10 requests with a bad token from one address within a minute,
  that address's bad tokens are answered `429 too_many_failures` with `Retry-After` until the minute
  passes. A valid token from the same address still gets in, so behind a proxy, where every caller
  shares one address, one caller's bad tokens do not lock out the rest.
  Every token is still checked, so the throttle changes the answer to a bad token from 401 to 429;
  it does not slow guessing on the server. The defence against guessing is the token itself: 256
  random bits.
- **Programs, not pages.** A request carrying an `Origin` header (which browsers send) is refused, even
  with a good token.
- **The same host check** as the web UI: only `127.0.0.1`, `localhost`, `::1` and any `--allow-host`,
  which stops DNS rebinding.
- **No secret leaves.** The tokens route says only whether a token is set; key routes carry
  fingerprints and paths, never key material.
- Remote callers go through `--allow-remote` and a TLS proxy, as the web UI does; the API serves plain
  HTTP on loopback.

---

[← Docs index](../../README.md#documentation)

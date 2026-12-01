# Composer target

Writes Composer's `auth.json`, or the `COMPOSER_AUTH` export with `token apply --exports`.

## The two Composer facts that bite

1. **Composer cannot read environment variables inside `auth.json`** - there is
   no `${VAR}` interpolation, so authama writes the resolved values.
2. **A present `auth.json` overrides `COMPOSER_AUTH`.** A stale file silently
   shadows the token you set in CI. `authama token audit` and `authama doctor`
   point it out.

Composer reads auth from four places, later wins: `COMPOSER_AUTH` → global
`auth.json` → project `auth.json` → inline in `composer.json`.

## Mechanisms

| Mechanism | Shape |
|---|---|
| `github-oauth` | `{"github.com": "TOKEN"}` |
| `gitlab-oauth` | `{"host": "TOKEN"}` |
| `gitlab-token` | `{"host": "TOKEN"}` |
| `bitbucket-oauth` | `{"host": {"consumer-key": "…", "consumer-secret": "…"}}` |
| `http-basic` | `{"host": {"username": "…", "password": "…"}}` |
| `bearer` | `{"host": "TOKEN"}` |
| `custom-headers` | `{"host": ["API-TOKEN: …"]}` |
| `forgejo-token` | `{"host": "TOKEN"}` |

Name a `service` instead of a mechanism; `authama token providers` lists them
(GitHub, GitHub Enterprise, GitLab, Bitbucket, Gitea, Forgejo, Codeberg, Azure
DevOps, sourcehut, Private Packagist, Satis, Repman, Packeton, Artifactory,
Cloudsmith, Nexus, Gemfury, unlock.sh, Magento, Laravel Nova and Spark, and two
generic ones). An explicit `type` still wins.

## Vendor repositories with a license key

Commercial packages such as Scramble PRO, Laravel Nova and Spark, Magento and
unlock.sh come from the vendor's own Composer repository, which takes an
account name and a license key over `http-basic`. Each is a service that knows
its host, so `--server` can be left out, and `token set` asks for the values by
the vendor's names:

```sh
authama token set --service scramble-pro --username you@example.com   # asks for the license key
authama token set --service laravel-nova                                # asks for the account email too
```

| Service | Host | Asks for |
|---|---|---|
| `scramble-pro` | `satis.dedoc.co` | account email, license key |
| `laravel-nova` | `nova.laravel.com` | account email, license key |
| `laravel-spark` | `spark.laravel.com` | account email, API token |
| `magento` | `repo.magento.com` | public key, private key |
| `unlock-sh` | `composer.unlock.sh` | user name, token |

After it saves, it prints the `repositories` entry the vendor's packages also
need in your project's `composer.json`. `token composer-repo` adds it there,
through `composer config`, so Composer edits its own file:

```sh
authama token composer-repo --service scramble-pro                # this directory's composer.json
authama token composer-repo --url https://satis.example.org --name acme --project ../shop
```

A vendor's install page often shows an `auth.json` block to copy. `token paste`
reads that block, or the whole page, from standard input or `--file`, takes the
host and user name from it, and asks only for what it leaves out; the password
is asked for without echo:

```sh
pbpaste | authama token paste            # when the paste holds the password too
authama token paste                      # paste, Ctrl-D, then type the license key
```

A host the catalog does not know is saved under `--service` (`satis` by
default). Three settings turn the parts off: `tokens.vendor_presets` (the host
and value names), `tokens.composer_repository` (`print` or `off`, the
repositories hint) and `tokens.paste` ([configuration](../../configuration.md)).
A vendor not listed here is a catalog entry under `composer.vendors`, with an
`http-basic` service of the same name ([custom catalog](../tokens.md#a-custom-catalog)).

## Self-hosted GitLab / GitHub Enterprise

Add the host to `gitlab-domains` / `github-domains` in your `composer.json`
`config`, or Composer will not apply the token.

## Two identities on one host

`github-oauth` is one token per host. Keep the default account global and give
the second a project-scoped file:

```sh
GH_TOKEN="$(op read op://Acme/GitHub/token)" \
  authama token apply --target composer --project ~/code/acme-app
```

## CI

```sh
eval "$(GH_TOKEN=$TOKEN authama token apply --target composer --exports)"
composer install --no-interaction
```

Do not also leave an `auth.json` in CI: it overrides `COMPOSER_AUTH`.
Unlike auth-token-manager, a write never echoes `COMPOSER_AUTH` with the
secret in it; the hint after a write names the variable only (`--no-env-hint`
drops it).

## Merge

Writes merge into an existing `auth.json`: hosts and sections authama does not
manage are kept; only the configured hosts are added or replaced. A file that is
not a JSON object is refused, not replaced - it may be a half-finished edit that
still holds credentials. (auth-token-manager replaced it with a warning.)

<!-- nav-footer -->

---

[← Docs index](../../../README.md#documentation) · [`token`](../tokens.md) · [Composer](composer.md) · [npm](npm.md) · [Docker](docker.md) · [git](git.md) · [netrc](netrc.md) · [PyPI](pypi.md) · [Cargo](cargo.md) · [RubyGems](gem.md) · [Gradle](gradle.md) · [Maven](maven.md) · [Yarn Berry](yarn.md) · [Helm](helm.md) · [GitHub CLI](gh.md)

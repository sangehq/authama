#!/usr/bin/env bash
#
# Authentication Access Manager installer for macOS and Linux.
#
# Installs authama. The sshmgr alias that older releases installed beside it is
# no longer installed; one already there is left alone, and named, so it can be
# removed by hand.
#
#   curl -fsSL https://raw.githubusercontent.com/sangehq/authama/main/src/scripts/install.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/sangehq/authama/main/src/scripts/install.sh | bash -s v0.1.0
#
# Windows users: use src/scripts/install.ps1 (irm ... | iex) or download the bare
# authama_windows_<arch>.exe from the releases page.
#
set -euo pipefail

# The whole script is one function, called on the last line: `curl … | bash`
# runs lines as they arrive, so a connection cut mid-download would otherwise
# run a truncated script. bash reads the function to its closing brace before
# running any of it, so a cut file is a syntax error that runs nothing (audit
# P-03).
main() {

OWNER="sangehq"
REPO="authama"
BINARY="authama"
# The name releases before 0.1.0 shipped as; only ever reported, never installed.
LEGACY="sshmgr"

# AUTHAMA_INSTALL_DIR, else the deprecated SSHMGR_INSTALL_DIR, else /usr/local/bin.
INSTALL_DIR="${AUTHAMA_INSTALL_DIR:-${SSHMGR_INSTALL_DIR:-/usr/local/bin}}"

# AUTHAMA_RELEASE_BASE is where the binaries and checksums.txt are read from
# instead of the GitHub release: a URL, or file:///path to a directory. CI
# points it at a binary it just built, so the installer is tested before a
# release exists to download from.
RELEASE_BASE="${AUTHAMA_RELEASE_BASE:-}"

err()  { printf 'error: %s\n' "$*" >&2; exit 1; }
info() { printf '%s\n' "$*" >&2; }

[ "$(id -u)" = "0" ] && err "do not run this installer as root; it requests sudo only when needed."

# --- detect os (artifact token: darwin → macos) -----------------------------
case "$(uname -s)" in
  Darwin) os="macos" ;;
  Linux)  os="linux" ;;
  FreeBSD) os="freebsd" ;;
  OpenBSD) os="openbsd" ;;
  NetBSD)  os="netbsd" ;;
  *) err "unsupported OS $(uname -s). On Windows, use the PowerShell installer or the .zip from the releases page." ;;
esac

# --- detect arch (Go-style GOARCH, matching the release artifact names) ------
case "$(uname -m)" in
  x86_64|amd64)   arch="amd64" ;;
  arm64|aarch64)  arch="arm64" ;;
  armv7l)         arch="armv7" ;;
  armv6l)         arch="armv6" ;;
  i386|i686)      arch="386" ;;
  *) err "unsupported architecture $(uname -m)." ;;
esac

if [ "$os" = "macos" ] && [ "$arch" != "amd64" ] && [ "$arch" != "arm64" ]; then
  err "unsupported macOS architecture $(uname -m)."
fi
case "$os/$arch" in
  freebsd/amd64|freebsd/arm64|openbsd/amd64|openbsd/arm64|netbsd/amd64|linux/*|macos/*) ;;
  *) err "no release binary for $os on $(uname -m)." ;;
esac

workdir="$(mktemp -d "${TMPDIR:-/tmp}/authama-install.XXXXXX")"
trap 'rm -rf "$workdir"' EXIT

# get <url> <file> [curl options]: every request goes through here. It leaves
# the answer in <file> and the address it ended at in $final_url, or returns
# non-zero and leaves no file.
#
# A transient answer (408, 429, 5xx, a timeout) is retried with backoff:
# GitHub's release CDN answers 504 for minutes at a time, and on 2026-11-08
# that failed both the version lookup and the download in CI. A 404 is not
# retried, so the API's "no release" still falls through at once.
#
# The loop is ours because curl's --retry cannot be trusted to report a
# failure: with it, the curl 8.14.1 macOS ships exits 0 (and reports 0 in
# %{exitcode}) on a 404, a refused connection and a transfer cut short.
final_url=""
get() {
  local url="$1" file="$2" out rc code wait=1 started=$SECONDS
  shift 2
  while :; do
    rc=0
    out="$(curl -fsSL --connect-timeout 20 "$@" -o "$file" -w '%{http_code} %{url_effective}' "$url")" || rc=$?
    code="${out%% *}"
    final_url="${out#* }"
    if [ "$rc" = 0 ]; then return 0; fi
    rm -f "$file"
    case "$rc/$code" in
      28/*|*/408|*/429|*/5??) ;;
      *) return "$rc" ;;
    esac
    if [ "$wait" -gt 16 ] || [ $((SECONDS - started + wait)) -gt 90 ]; then return "$rc"; fi
    sleep "$wait"
    wait=$((wait * 2))
  done
}

# --- version resolution -----------------------------------------------------
VERSION="${1:-}"
if [ -z "$VERSION" ]; then
  api="https://api.github.com/repos/${OWNER}/${REPO}/releases/latest"
  auth=()
  [ -n "${GITHUB_TOKEN:-}" ] && auth=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
  # ${auth[@]+"${auth[@]}"}, not "${auth[@]}": under `set -u`, bash 3.2 treats an
  # EMPTY array expansion as an unbound variable and exits. macOS still ships
  # 3.2.57 as /bin/bash, which is what `#!/usr/bin/env bash` finds there unless
  # the user has installed a newer one - so the documented `curl ... | bash`
  # failed on a stock Mac with "auth[@]: unbound variable", before downloading
  # anything, for everyone who did not happen to have GITHUB_TOKEN set (which
  # made the array non-empty and hid it). Fixed in bash 4.4; this idiom works in
  # both.
  # Fetch first, parse second, rather than piping curl into `grep -m1`. grep -m1
  # closes the pipe as soon as it matches, curl gets EPIPE and exits 56
  # ("Failure writing output to destination"), and `set -o pipefail` turns that
  # into a failed install - intermittently, depending on whether curl had
  # finished writing. awk reads a here-string, so there is no pipeline left for
  # an early exit to break.
  body=""
  if get "$api" "${workdir}/answer" ${auth[@]+"${auth[@]}"} -H 'Accept: application/vnd.github+json'; then
    body="$(cat "${workdir}/answer")"
  fi
  VERSION="$(awk -F'"' '/"tag_name"/{print $4; exit}' <<<"$body")"
  # The API allows 60 unauthenticated requests an hour per IP, and anyone behind
  # a shared NAT - or on a CI runner - can find that spent and get a 403. The
  # releases/latest web redirect is not counted against it and names the same
  # tag, so fall back to it rather than failing the install.
  if [ -z "$VERSION" ]; then
    if get "https://github.com/${OWNER}/${REPO}/releases/latest" "${workdir}/answer" -I; then
      case "$final_url" in */tag/*) VERSION="${final_url##*/tag/}" ;; esac
    fi
  fi
  # No published release yet (a tag whose release run has not finished, say)
  # leaves the highest version tag: vX.Y.Z only, so neither the
  # Go module's src/vX.Y.Z alias nor a pre-release is picked.
  if [ -z "$VERSION" ]; then
    tags="https://api.github.com/repos/${OWNER}/${REPO}/git/matching-refs/tags/v"
    refs=""
    if get "$tags" "${workdir}/answer" ${auth[@]+"${auth[@]}"} -H 'Accept: application/vnd.github+json'; then
      refs="$(cat "${workdir}/answer")"
    fi
    # One object per line whatever the JSON's layout, then each "ref": "...".
    VERSION="$(tr ',{}' '\n\n\n' <<<"$refs" \
      | awk -F'"' '$2 == "ref" && $4 ~ /^refs\/tags\/v[0-9]+\.[0-9]+\.[0-9]+$/ {sub("refs/tags/v", "", $4); print $4}' \
      | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)"
    if [ -n "$VERSION" ]; then VERSION="v$VERSION"; fi
  fi
fi
[ -n "$VERSION" ] || err "could not determine the version to install."
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
# The version becomes part of the download URL, so it is a release version
# or nothing: never a path or a query, wherever it came from.
release_version='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'
[[ "$VERSION" =~ $release_version ]] || err "${VERSION} is not a release version (vX.Y.Z); nothing was installed."

# Bare, ready-to-run binaries (the release tag carries the version).
base="${RELEASE_BASE:-https://github.com/${OWNER}/${REPO}/releases/download/${VERSION}}"

sha_check() { # <checksums file> <asset>
  if command -v sha256sum >/dev/null 2>&1; then
    grep " ${2}\$" "$1" | sha256sum -c -
  else
    grep " ${2}\$" "$1" | shasum -a 256 -c -
  fi
}

# No checksums.txt is no proof the download is the release's, so it stops the
# install. AUTHAMA_INSTALL_NO_VERIFY=1 is the explicit way past that, for a
# local or mirrored "release" that carries none.
have_sums=0
if get "${base}/checksums.txt" "${workdir}/checksums.txt" 2>/dev/null; then
  have_sums=1
elif [ "${AUTHAMA_INSTALL_NO_VERIFY:-}" = 1 ]; then
  info "warning: checksums.txt not found; installing WITHOUT verification (AUTHAMA_INSTALL_NO_VERIFY=1)."
else
  err "checksums.txt not found at ${base}, so the download cannot be verified; nothing was installed. Set AUTHAMA_INSTALL_NO_VERIFY=1 to install unverified."
fi

# fetch <binary>: download and verify ${binary}_${os}_${arch}; non-zero if the
# release does not carry it.
fetch() {
  asset="${1}_${os}_${arch}"
  info "Downloading ${asset} (${VERSION}) ..."
  get "${base}/${asset}" "${workdir}/${asset}" 2>/dev/null || return 1
  if [ "$have_sums" = 1 ]; then
    ( cd "$workdir" && sha_check checksums.txt "$asset" ) || err "checksum verification failed for ${asset}"
  fi
}

fetch "$BINARY" || err "${VERSION} has no ${BINARY}_${os}_${arch} (releases before 0.1.0 shipped as ${LEGACY})."
installed="$BINARY"

# The checksum proves the download is the file the release lists; it does not
# prove who built it, because checksums.txt comes from the same place. Each
# release binary carries a build-provenance attestation signed by the shared
# release workflow, and `gh attestation verify` checks it (audit A-SEC-14).
# With gh installed and signed in, a binary whose attestation does not verify
# is not installed. Without gh the install goes on and says what was not
# checked; AUTHAMA_INSTALL_REQUIRE_ATTESTATION=1 makes the check required. A
# local AUTHAMA_RELEASE_BASE has no attestation, so it is checked only when
# required.
SIGNER="simtabi/.github/.github/workflows/go-release.yml"
attest_cmd="gh attestation verify ${BINARY}_${os}_${arch} --repo ${OWNER}/${REPO} --signer-workflow ${SIGNER}"
require_attest="${AUTHAMA_INSTALL_REQUIRE_ATTESTATION:-0}"
if [ -n "$RELEASE_BASE" ] && [ "$require_attest" != 1 ]; then
  :
elif command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
  info "Verifying the build provenance with gh ..."
  ( cd "$workdir" && gh attestation verify "${BINARY}_${os}_${arch}" --repo "${OWNER}/${REPO}" --signer-workflow "$SIGNER" >/dev/null ) ||
    err "the build-provenance attestation of ${BINARY}_${os}_${arch} did not verify; nothing was installed."
  info "Build provenance verified: built by ${SIGNER} from ${OWNER}/${REPO}."
elif [ "$require_attest" = 1 ]; then
  err "AUTHAMA_INSTALL_REQUIRE_ATTESTATION=1, but gh is not installed or not signed in, so the build provenance cannot be checked; nothing was installed."
else
  info "note: checked the checksum only. To check who built it, install gh (https://cli.github.com), sign in, and run:"
  info "  ${attest_cmd}"
fi

sudo=""
if [ ! -d "$INSTALL_DIR" ]; then
  mkdir -p "$INSTALL_DIR" 2>/dev/null || { sudo="sudo"; $sudo mkdir -p "$INSTALL_DIR"; }
fi
if [ -z "$sudo" ] && [ ! -w "$INSTALL_DIR" ]; then
  sudo="sudo"
  info "Requesting sudo to write to ${INSTALL_DIR} ..."
fi
for b in $installed; do
  $sudo install -m 0755 "${workdir}/${b}_${os}_${arch}" "${INSTALL_DIR}/${b}"
done

# Shell completions (best effort), one set per installed name.
for b in $installed; do
  if command -v brew >/dev/null 2>&1; then
    prefix="$(brew --prefix)"
    "${INSTALL_DIR}/${b}" completion bash > "${prefix}/etc/bash_completion.d/${b}" 2>/dev/null || true
    "${INSTALL_DIR}/${b}" completion zsh  > "${prefix}/share/zsh/site-functions/_${b}" 2>/dev/null || true
  elif [ -d /etc/bash_completion.d ] && [ -w /etc/bash_completion.d ]; then
    "${INSTALL_DIR}/${b}" completion bash > "/etc/bash_completion.d/${b}" 2>/dev/null || true
  fi
done

first="${installed%% *}"
info ""
"${INSTALL_DIR}/${first}" version || true
info ""
for b in $installed; do
  info "Installed ${b} to ${INSTALL_DIR}/${b}"
done
if [ -e "${INSTALL_DIR}/${LEGACY}" ]; then
  info "An older ${LEGACY} is still at ${INSTALL_DIR}/${LEGACY}; ${BINARY} replaces it."
  info "Remove it with: ${sudo:+sudo }rm ${INSTALL_DIR}/${LEGACY}  (then: ${BINARY} ssh config render)"
fi
info ""
info "Settings live in ${XDG_CONFIG_HOME:-$HOME/.config}/authama (.env and authama.json, loaded at startup)."
info "A 0.1.0 home in ~/.config/ssh-manager is copied there on the first run and kept."
}

main "$@"

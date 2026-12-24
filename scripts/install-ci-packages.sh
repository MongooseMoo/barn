#!/usr/bin/env bash
set -euo pipefail

if (( $# == 0 )); then
  printf 'usage: %s PACKAGE...\n' "$0" >&2
  exit 2
fi
if (( EUID != 0 )); then
  exec sudo -n bash "$0" "$@"
fi

. /etc/os-release
case "$ID" in
  ubuntu|debian) ;;
  *) printf 'Unsupported apt runner distribution: %s\n' "$ID" >&2; exit 1 ;;
esac

# Preserve the runner's distribution mirrors, components and signing keys.
# Current images use a distribution-named deb822 file; older images install
# their distribution sources in the main sources.list.
sources="/etc/apt/sources.list.d/$ID.sources"
if [[ ! -s "$sources" ]]; then
  sources=/etc/apt/sources.list
fi
if [[ ! -s "$sources" ]]; then
  printf 'Missing apt sources for %s\n' "$ID" >&2
  exit 1
fi

# Existing vendor indexes must not become install candidates either. Use a
# private index directory for both operations, without altering runner sources.
lists=$(mktemp -d)
trap 'rm -rf -- "$lists"' EXIT
chmod 0755 "$lists"
apt_options=(
  -o "Dir::Etc::sourcelist=$sources"
  -o Dir::Etc::sourceparts=/dev/null
  -o "Dir::State::lists=$lists"
  -o Dir::Cache::pkgcache=
  -o Dir::Cache::srcpkgcache=
  -o Acquire::Languages=none
  -o Acquire::Retries=2
  -o Acquire::http::Timeout=30
  -o Acquire::https::Timeout=30
)
apt-get "${apt_options[@]}" --error-on=any update
DEBIAN_FRONTEND=noninteractive apt-get "${apt_options[@]}" install -y --no-install-recommends "$@"

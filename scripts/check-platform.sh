#!/bin/sh
# Strict integration entry: missing prerequisites are failures, never skipped gates.
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"
lane=${1:-shared}
case "$lane" in
  shared|macos) [ "$#" -le 1 ] || exit 2 ;;
  *) printf '%s\n' 'Usage: scripts/check-platform.sh [shared|macos]' >&2; exit 2 ;;
esac

for program in go python3 bun; do
  command -v "$program" >/dev/null 2>&1 || { printf 'Required tool missing: %s\n' "$program" >&2; exit 2; }
done

if [ "$lane" = macos ]; then
  [ "$(uname -s)" = Darwin ] && [ "$(uname -m)" = arm64 ] || { printf '%s\n' 'macOS integration requires Apple Silicon.' >&2; exit 2; }
fi

./scripts/check-fast.sh

if [ "$lane" = macos ]; then
  python3 scripts/macos/builtin-assets.py
  python3 scripts/macos/dashboard-assets.py
  python3 scripts/macos/build-app.py
  scripts/macos/verify-sparkle-contract.sh '.build/macos/OPL NetFleet.app'
  '.build/macos/OPL NetFleet.app/Contents/Resources/runtime/bin/netfleet-network-helper' --self-test
fi
printf 'Strict %s integration passed. OpenWrt deployment still requires exact-source QEMU qualification.\n' "$lane"

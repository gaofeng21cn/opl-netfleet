#!/bin/sh
set -eu

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
node "$root/scripts/sync-builtin-contracts.mjs" --check
cd "$root/cloud"

bun install --frozen-lockfile
bun run build
bun run test

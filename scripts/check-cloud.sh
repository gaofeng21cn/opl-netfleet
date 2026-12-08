#!/bin/sh
set -eu

root="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$root/cloud"

bun install --frozen-lockfile
bun run build
bun run test

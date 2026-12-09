#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

git diff --check
python3 scripts/prepare-product-release.py --check

has_go=0
if command -v go >/dev/null 2>&1; then
	has_go=1
else
	printf '%s\n' 'go unavailable; Go netfleetd core gates are deferred.' >&2
fi

has_bun=0
if command -v bun >/dev/null 2>&1; then
	has_bun=1
else
	printf '%s\n' 'bun unavailable; shared React UI and Cloud gates are deferred.' >&2
fi

python3 - "$root" "$has_go" "$has_bun" <<'PY'
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
import os
import subprocess
import sys
import time
import unittest

root, has_go, has_bun = sys.argv[1:]
test_modules = sorted(
    f"tests.{path.stem}"
    for path in (Path(root) / "tests").glob("test_*.py")
)
heavy = [name for name in ("tests.test_release_tools", "tests.test_deploy_openwrt") if name in test_modules]
rest = [name for name in test_modules if name not in heavy]
lanes: list[tuple[str, list[str], str]] = []
if "tests.test_release_tools" in heavy:
    lanes.append(("test_release_tools", [sys.executable, "-m", "unittest", "tests.test_release_tools"], root))
if "tests.test_deploy_openwrt" in heavy:
    def iter_test_ids(suite):
        for item in suite:
            if isinstance(item, unittest.TestSuite):
                yield from iter_test_ids(item)
            else:
                yield item.id()

    deploy_ids = list(iter_test_ids(unittest.defaultTestLoader.loadTestsFromName("tests.test_deploy_openwrt")))
    shard_count = max(2, min(4, os.cpu_count() or 2))
    for idx in range(shard_count):
        chunk = deploy_ids[idx::shard_count]
        if chunk:
            lanes.append((f"test_deploy_openwrt-{idx + 1}", [sys.executable, "-m", "unittest", *chunk], root))
if rest:
    lanes.append(("python-other", [sys.executable, "-m", "unittest", *rest], root))
if has_go == "1":
    lanes.append(("go", ["sh", "-eu", "-c", "go vet ./... && go test -race -count=1 ./..."], os.path.join(root, "core")))
if has_bun == "1":
    lanes.append(("ui", [os.path.join(root, "scripts", "check-ui.sh")], root))
    lanes.append(("cloud", [os.path.join(root, "scripts", "check-cloud.sh")], root))

def run_lane(item: tuple[str, list[str], str]) -> tuple[str, int, str, float]:
    name, cmd, cwd = item
    started = time.monotonic()
    res = subprocess.run(cmd, cwd=cwd, text=True, capture_output=True)
    return name, res.returncode, (res.stdout or "") + (res.stderr or ""), time.monotonic() - started

with ThreadPoolExecutor(max_workers=len(lanes)) as pool:
    results = list(pool.map(run_lane, lanes))

failed = False
for name, code, out, elapsed in results:
    if code != 0:
        failed = True
        print(f"=== FAILED [{name}] ({elapsed:.1f}s) ===", file=sys.stderr)
        print(out, file=sys.stderr)
    else:
        lines = [line for line in out.strip().splitlines() if line]
        summary = lines[-1] if lines else "ok"
        print(f"[ok] {name} ({elapsed:.1f}s): {summary}")

if failed:
    sys.exit(1)
PY

#!/bin/sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

git diff --check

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

root, has_go, has_bun = sys.argv[1:]
test_modules = sorted(
    f"tests.{path.stem}"
    for path in (Path(root) / "tests").glob("test_*.py")
)
heavy = [name for name in ("tests.test_release_tools", "tests.test_deploy_openwrt") if name in test_modules]
rest = [name for name in test_modules if name not in heavy]
lanes: list[tuple[str, list[str], str]] = [
    (name.removeprefix("tests."), [sys.executable, "-m", "unittest", name], root)
    for name in heavy
]
if rest:
    lanes.append(("python-other", [sys.executable, "-m", "unittest", *rest], root))
if has_go == "1":
    lanes.append(("go", ["sh", "-eu", "-c", "go vet ./... && go test -race -count=1 ./..."], os.path.join(root, "core")))
if has_bun == "1":
    lanes.append(("ui", [os.path.join(root, "scripts", "check-ui.sh")], root))
    lanes.append(("cloud", [os.path.join(root, "scripts", "check-cloud.sh")], root))

def run_lane(item: tuple[str, list[str], str]) -> tuple[str, int, str]:
    name, cmd, cwd = item
    res = subprocess.run(cmd, cwd=cwd, text=True, capture_output=True)
    return name, res.returncode, (res.stdout or "") + (res.stderr or "")

with ThreadPoolExecutor(max_workers=len(lanes)) as pool:
    results = list(pool.map(run_lane, lanes))

failed = False
for name, code, out in results:
    if code != 0:
        failed = True
        print(f"=== FAILED [{name}] ===", file=sys.stderr)
        print(out, file=sys.stderr)
    else:
        lines = [line for line in out.strip().splitlines() if line]
        summary = lines[-1] if lines else "ok"
        print(f"[ok] {name}: {summary}")

if failed:
    sys.exit(1)
PY

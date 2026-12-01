#!/usr/bin/env python3
"""Build a pinned, relocatable macOS runtime without sudo or package-manager writes."""
import argparse
import fcntl
import gzip
import hashlib
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile

HERE = Path(__file__).resolve().parent
LOCK = json.loads((HERE / "dependencies.json").read_text())


def run(*args, env=None):
    subprocess.run([str(a) for a in args], check=True, env=env, stdout=sys.stderr)


def sha256(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def download(entry, sources):
    target = sources / entry["filename"]
    if target.exists() and sha256(target) != entry["sha256"]:
        raise RuntimeError(f"Cached dependency checksum mismatch: {target}")
    if not target.exists():
        temporary = target.with_name(target.name + ".download")
        run("curl", "--fail", "--location", "--retry", "2", "--silent", "--show-error",
            entry["url"], "--output", temporary)
        if sha256(temporary) != entry["sha256"]:
            temporary.unlink()
            raise RuntimeError(f"Downloaded dependency checksum mismatch: {entry['filename']}")
        temporary.replace(target)
    return target


def extract(archive, destination):
    # Dependencies are pinned trusted upstream archives; still reject path escapes.
    with tarfile.open(archive) as bundle:
        for member in bundle.getmembers():
            resolved = (destination / member.name).resolve()
            if not resolved.is_relative_to(destination.resolve()):
                raise RuntimeError(f"Unsafe archive path: {member.name}")
            if member.issym() or member.islnk():
                if not (resolved.parent / member.linkname).resolve().is_relative_to(destination.resolve()):
                    raise RuntimeError(f"Unsafe archive link: {member.name}")
        bundle.extractall(destination, filter="data") if hasattr(tarfile, "data_filter") else bundle.extractall(destination)


def prepare(cache):
    if platform.system() != "Darwin" or platform.machine() not in ("arm64", "x86_64"):
        raise RuntimeError("Build on native arm64 or x86_64 macOS")
    arch = platform.machine()
    sources = cache / "sources"
    sources.mkdir(parents=True, exist_ok=True)
    identity = sha256(HERE / "dependencies.json")[:16] + "-macos13-" + arch
    root = cache / "builds" / identity
    runtime = root / "runtime"
    with (sources / ".bootstrap.lock").open("w") as gate:
        fcntl.flock(gate, fcntl.LOCK_EX)
        if (runtime / "dependency-receipt.json").exists():
            return runtime
        root.mkdir(parents=True, exist_ok=True)
        if not shutil.which("curl"):
            raise RuntimeError("Required build tool missing: curl")
        binaries = runtime / "bin"
        binaries.mkdir(parents=True, exist_ok=True)
        with gzip.open(download(LOCK["mihomo"][arch], sources), "rb") as zipped:
            (binaries / "mihomo").write_bytes(zipped.read())
        (binaries / "mihomo").chmod(0o755)
        licenses = runtime / "licenses"
        licenses.mkdir(exist_ok=True)
        shutil.copy2(download(LOCK["mihomo-license"], sources), licenses / "mihomo-LICENSE")
        shutil.copy2(HERE / "dependencies.json", runtime / "dependencies.json")
        verify(runtime)
        receipt = {"architecture": arch, "dependency_lock_sha256": sha256(HERE / "dependencies.json"),
                   "versions": {"mihomo": LOCK["mihomo"]["version"]},
                   "network_settings_changed": False}
        (runtime / "dependency-receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
    return runtime


def verify(runtime):
    for file in sorted(runtime.rglob("*")):
        if not file.is_file() or file.is_symlink():
            continue
        kind = subprocess.check_output(["file", "-b", str(file)], text=True)
        if "Mach-O" not in kind:
            continue
        linked = subprocess.check_output(["otool", "-L", str(file)], text=True)
        for line in linked.splitlines()[1:]:
            dependency = line.strip().split(" (", 1)[0]
            if not dependency.startswith(("@rpath/", "@loader_path/", "@executable_path/", "/usr/lib/", "/System/Library/")):
                raise RuntimeError(f"Non-portable dynamic dependency in {file}: {dependency}")
    run(runtime / "bin/mihomo", "-v")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--cache", type=Path, default=Path.home() / ".cache/opl-netfleet/macos")
    args = parser.parse_args()
    print(prepare(args.cache.resolve()))

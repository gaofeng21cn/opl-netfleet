#!/usr/bin/env python3
"""Build deterministic OpenWrt IPK companion packages from staged build inputs.

Used during APK releases so opkg-based devices (OpenWrt 24.10 / iStoreOS)
receive matching verified .ipk artifacts without requiring a second SDK build.
"""

from __future__ import annotations

import argparse
import hashlib
import io
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile


def extract_makefile_var(makefile_text: str, name: str) -> str:
    """Extract a simple `KEY:=value` assignment from an OpenWrt package Makefile."""
    match = re.search(rf"^{re.escape(name)}[ \t]*:=[ \t]*(.*)$", makefile_text, re.MULTILINE)
    return match.group(1).strip() if match else ""


def extract_package_script(makefile_text: str, pkg_name: str, hook: str) -> str:
    """Extract a `define Package/<pkg>/<hook> ... endef` shell script and unescape `$$`."""
    pattern = re.compile(
        rf"^define[ \t]+Package/{re.escape(pkg_name)}/{re.escape(hook)}[ \t]*\n(.*?)^endef[ \t]*$",
        re.MULTILINE | re.DOTALL,
    )
    match = pattern.search(makefile_text)
    if not match:
        return ""
    script = match.group(1).replace("$$", "$")
    if not script.endswith("\n"):
        script += "\n"
    res = subprocess.run(["sh", "-n"], input=script, text=True, capture_output=True, check=False)
    if res.returncode != 0:
        raise ValueError(f"invalid shell syntax in {pkg_name}/{hook}: {res.stderr.strip()}")
    return script


def _add_dir(tf: tarfile.TarFile, arcname: str) -> None:
    info = tarfile.TarInfo(name=arcname)
    info.type = tarfile.DIRTYPE
    info.mode = 0o755
    info.uid = 0
    info.gid = 0
    info.uname = "root"
    info.gname = "root"
    info.mtime = 0
    tf.addfile(info)


def _add_bytes(tf: tarfile.TarFile, arcname: str, data: bytes, mode: int) -> None:
    info = tarfile.TarInfo(name=arcname)
    info.type = tarfile.REGTYPE
    info.mode = mode
    info.size = len(data)
    info.uid = 0
    info.gid = 0
    info.uname = "root"
    info.gname = "root"
    info.mtime = 0
    tf.addfile(info, io.BytesIO(data))


def _tar_gz_bytes(entries: list[tuple[str, bytes | None, int]]) -> bytes:
    """Create a deterministic gzip-compressed tar archive with GNU format."""
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode="w:gz", format=tarfile.GNU_FORMAT, compresslevel=6) as tf:
        for arcname, payload, mode in entries:
            if payload is None:
                _add_dir(tf, arcname)
            else:
                _add_bytes(tf, arcname, payload, mode)
    return buf.getvalue()


def _collect_tree_entries(root: Path, extra_dirs: tuple[str, ...] = ()) -> tuple[list[tuple[str, bytes | None, int]], int]:
    """Collect sorted `./...` tar entries from a root directory and compute total KiB."""
    seen_dirs: set[str] = {"."}
    entries: list[tuple[str, bytes | None, int]] = [(".", None, 0o755)]
    total_bytes = 0

    def ensure_dir(rel_posix: str) -> None:
        parts = rel_posix.split("/")
        for idx in range(1, len(parts) + 1):
            cur = "./" + "/".join(parts[:idx])
            if cur not in seen_dirs:
                seen_dirs.add(cur)
                entries.append((cur, None, 0o755))

    for d in sorted(extra_dirs):
        if d:
            ensure_dir(d.strip("/"))

    all_paths = sorted(root.rglob("*"), key=lambda p: p.relative_to(root).as_posix())
    for path in all_paths:
        rel = path.relative_to(root).as_posix()
        if path.is_symlink():
            raise ValueError(f"unexpected symlink in IPK payload: {rel}")
        if path.is_dir():
            ensure_dir(rel)
            continue
        if "/" in rel:
            ensure_dir(rel.rsplit("/", 1)[0])
        data = path.read_bytes()
        total_bytes += len(data)
        st_mode = stat.S_IMODE(path.stat().st_mode)
        mode = 0o755 if (st_mode & 0o111) or rel.startswith(("etc/init.d/", "usr/bin/", "usr/libexec/")) else 0o644
        entries.append((f"./{rel}", data, mode))

    installed_kib = max(1, (total_bytes + 1023) // 1024)
    return entries, installed_kib


def write_ipk(
    out_path: Path,
    control_fields: dict[str, str],
    scripts: dict[str, str],
    data_entries: list[tuple[str, bytes | None, int]],
    installed_size_kib: int,
) -> dict[str, object]:
    """Assemble `<name>_<ver>_<arch>.ipk` and return its metadata summary."""
    control_lines = [f"{k}: {v}" for k, v in control_fields.items() if v != ""]
    control_lines.append(f"Installed-Size: {installed_size_kib}")
    control_bytes = ("\n".join(control_lines) + "\n").encode("utf-8")

    ctrl_entries: list[tuple[str, bytes | None, int]] = [
        (".", None, 0o755),
        ("./control", control_bytes, 0o644),
    ]
    for hook in ("preinst", "postinst", "prerm", "postrm", "conffiles"):
        body = scripts.get(hook, "")
        if body:
            mode = 0o644 if hook == "conffiles" else 0o755
            ctrl_entries.append((f"./{hook}", body.encode("utf-8"), mode))

    control_tgz = _tar_gz_bytes(ctrl_entries)
    data_tgz = _tar_gz_bytes(data_entries)
    ipk_bytes = _tar_gz_bytes([
        (".", None, 0o755),
        ("./debian-binary", b"2.0\n", 0o644),
        ("./control.tar.gz", control_tgz, 0o644),
        ("./data.tar.gz", data_tgz, 0o644),
    ])

    out_path.parent.mkdir(parents=True, exist_ok=True)
    tmp = out_path.with_name(f"{out_path.name}.tmp.{os.getpid()}")
    tmp.write_bytes(ipk_bytes)
    tmp.chmod(0o644)
    tmp.replace(out_path)

    return {
        "name": out_path.name,
        "sha256": hashlib.sha256(ipk_bytes).hexdigest(),
        "size": len(ipk_bytes),
    }


def _full_ver(version: str, release: str) -> str:
    return f"{version}-r{release}" if release else version


def build_opl_netfleet_ipk(
    output_dir: Path,
    payload_dir: Path,
    makefile_path: Path,
    version: str,
    release: str,
    arch: str,
) -> dict[str, object]:
    mf_text = makefile_path.read_text(encoding="utf-8")
    pkg_title = extract_makefile_var(mf_text, "TITLE") or "OPL NetFleet control daemon and OpenWrt runtime"
    pkg_license = extract_makefile_var(mf_text, "PKG_LICENSE") or "GPL-3.0-only"
    pkg_maintainer = extract_makefile_var(mf_text, "PKG_MAINTAINER") or "OPL NetFleet"
    replaces = extract_makefile_var(mf_text, "REPLACES")

    scripts = {
        hook: extract_package_script(mf_text, "opl-netfleet", hook)
        for hook in ("preinst", "postinst", "prerm", "postrm")
    }
    data_entries, installed_kib = _collect_tree_entries(
        payload_dir, extra_dirs=("etc/opl-netfleet/extensions",)
    )
    full_ver = _full_ver(version, release)
    filename = f"opl-netfleet_{full_ver}_{arch}.ipk"
    control = {
        "Package": "opl-netfleet",
        "Version": full_ver,
        "Depends": "libc, ucode, curl, ca-bundle, ip-full",
        "Replaces": replaces,
        "Section": "net",
        "Architecture": arch,
        "License": pkg_license,
        "Maintainer": pkg_maintainer,
        "Description": pkg_title,
    }
    meta = write_ipk(output_dir / filename, control, scripts, data_entries, installed_kib)
    meta.update({"package": "opl-netfleet", "package_arch": arch, "version": version})
    if release:
        meta["release"] = release
    return meta


def build_luci_app_ipk(
    output_dir: Path,
    luci_dir: Path,
    version: str,
    release: str,
) -> dict[str, object]:
    mf_text = (luci_dir / "Makefile").read_text(encoding="utf-8")
    pkg_license = extract_makefile_var(mf_text, "PKG_LICENSE") or "MIT"
    pkg_maintainer = extract_makefile_var(mf_text, "PKG_MAINTAINER") or "OPL NetFleet"
    scripts = {"postinst": extract_package_script(mf_text, "luci-app-netfleet", "postinst")}

    view_version = "v" + version.replace(".", "_")
    with tempfile.TemporaryDirectory(prefix="netfleet-luci-ipk-") as tmp_str:
        stage = Path(tmp_str)
        resources = stage / "www/luci-static/resources"
        (resources / "netfleet/app").mkdir(parents=True, exist_ok=True)
        (resources / "view/netfleet").mkdir(parents=True, exist_ok=True)
        (stage / "usr/share/luci/menu.d").mkdir(parents=True, exist_ok=True)
        (stage / "usr/share/rpcd/acl.d").mkdir(parents=True, exist_ok=True)

        htdocs = luci_dir / "htdocs/luci-static/resources"
        shutil.copy2(htdocs / "netfleet/api.js", resources / "netfleet/api.js")
        shutil.copytree(htdocs / "netfleet/app", resources / "netfleet/app", dirs_exist_ok=True)
        shutil.copy2(htdocs / "view/netfleet/overview.js", resources / "view/netfleet/overview.js")
        subprocess.run(
            ["sh", str(luci_dir / "stage-assets.sh"), str(resources), view_version],
            check=True,
        )
        root_dir = luci_dir / "root"
        shutil.copy2(
            root_dir / "usr/share/luci/menu.d/luci-app-netfleet.json",
            stage / "usr/share/luci/menu.d/luci-app-netfleet.json",
        )
        shutil.copy2(
            root_dir / "usr/share/rpcd/acl.d/luci-app-netfleet.json",
            stage / "usr/share/rpcd/acl.d/luci-app-netfleet.json",
        )
        data_entries, installed_kib = _collect_tree_entries(stage)

    full_ver = _full_ver(version, release)
    filename = f"luci-app-netfleet_{full_ver}_all.ipk"
    control = {
        "Package": "luci-app-netfleet",
        "Version": full_ver,
        "Depends": "libc, luci-base, opl-netfleet",
        "Section": "luci",
        "Architecture": "all",
        "License": pkg_license,
        "Maintainer": pkg_maintainer,
        "Description": "OPL NetFleet status and recovery interface",
    }
    meta = write_ipk(output_dir / filename, control, scripts, data_entries, installed_kib)
    meta.update({"package": "luci-app-netfleet", "package_arch": "all", "version": version})
    if release:
        meta["release"] = release
    return meta


def build_mihomo_meta_ipk(
    output_dir: Path,
    mihomo_bin: Path,
    source_json_path: Path,
    license_path: Path,
    arch: str,
) -> dict[str, object]:
    upstream = json.loads(source_json_path.read_text(encoding="utf-8"))
    core_ver = upstream["version"]
    full_ver = f"{core_ver}-r1"
    with tempfile.TemporaryDirectory(prefix="netfleet-mihomo-ipk-") as tmp_str:
        stage = Path(tmp_str)
        (stage / "usr/libexec").mkdir(parents=True, exist_ok=True)
        (stage / "usr/share/mihomo-meta").mkdir(parents=True, exist_ok=True)
        dst_bin = stage / "usr/libexec/mihomo"
        shutil.copy2(mihomo_bin, dst_bin)
        dst_bin.chmod(0o755)
        shutil.copy2(source_json_path, stage / "usr/share/mihomo-meta/source.json")
        shutil.copy2(license_path, stage / "usr/share/mihomo-meta/LICENSE")
        data_entries, installed_kib = _collect_tree_entries(stage)

    filename = f"mihomo-meta_{full_ver}_{arch}.ipk"
    control = {
        "Package": "mihomo-meta",
        "Version": full_ver,
        "Depends": "libc, ca-bundle, ip-full",
        "Provides": "mihomo",
        "Conflicts": "mihomo-alpha",
        "Alternatives": "300:/usr/bin/mihomo:/usr/libexec/mihomo",
        "Section": "net",
        "Architecture": arch,
        "License": "GPL-3.0-or-later",
        "Maintainer": "OPL NetFleet",
        "Description": "Mihomo proxy core (official prebuilt)",
    }
    meta = write_ipk(output_dir / filename, control, {}, data_entries, installed_kib)
    meta.update({
        "package": "mihomo-meta",
        "package_arch": arch,
        "version": core_ver,
        "upstream": upstream,
    })
    return meta


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-dir", required=True, type=Path)
    parser.add_argument("--payload-dir", required=True, type=Path)
    parser.add_argument("--makefile", required=True, type=Path)
    parser.add_argument("--luci-dir", type=Path)
    parser.add_argument("--version", required=True)
    parser.add_argument("--release", default="")
    parser.add_argument("--luci-version", default="")
    parser.add_argument("--luci-release", default="")
    parser.add_argument("--arch", required=True)
    parser.add_argument("--mihomo-bin", type=Path)
    parser.add_argument("--mihomo-source", type=Path)
    parser.add_argument("--mihomo-license", type=Path)
    parser.add_argument("--skip-luci", action="store_true")
    args = parser.parse_args()

    artifacts = [
        build_opl_netfleet_ipk(
            args.output_dir, args.payload_dir, args.makefile,
            args.version, args.release, args.arch,
        )
    ]
    if not args.skip_luci:
        if args.luci_dir is None:
            raise ValueError("--luci-dir is required unless --skip-luci is passed")
        artifacts.append(
            build_luci_app_ipk(
                args.output_dir,
                args.luci_dir,
                args.luci_version or args.version,
                args.luci_release,
            )
        )

    dependencies = []
    if args.mihomo_bin:
        if args.mihomo_source is None or args.mihomo_license is None:
            raise ValueError("--mihomo-source and --mihomo-license are required with --mihomo-bin")
        dependencies.append(
            build_mihomo_meta_ipk(
                args.output_dir, args.mihomo_bin, args.mihomo_source, args.mihomo_license, args.arch,
            )
        )

    print(json.dumps({"artifacts": artifacts, "dependency_artifacts": dependencies}, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

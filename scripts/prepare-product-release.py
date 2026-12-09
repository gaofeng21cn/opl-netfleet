#!/usr/bin/env python3
"""Synchronize or verify (--check) unified NetFleet product version & family contracts across all surfaces."""
from __future__ import annotations

import argparse
import base64
import hashlib
import importlib.util
import json
from pathlib import Path
import plistlib
import re
import sys

SEMVER_RE = re.compile(r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$")
MIN_MENUBAR_KIT_VERSION = (0, 10, 1)
EXPECTED_FEED_URL = "/".join([
    "https:",
    "",
    "github.com",
    "gaofeng21cn",
    "opl-netfleet",
    "releases",
    "download",
    "macos-stable",
    "appcast.xml",
])


def parse_semver(raw: str) -> tuple[int, int, int]:
    match = SEMVER_RE.fullmatch(raw.strip())
    if not match:
        raise ValueError(f"Invalid SemVer: {raw!r}")
    return (int(match.group(1)), int(match.group(2)), int(match.group(3)))


def compute_content_lock_digest(pkg_dir: Path, paths: list[str]) -> str:
    h = hashlib.sha256()
    for rel in paths:
        label = rel.encode("utf-8")
        body = (pkg_dir / rel).read_bytes()
        h.update(len(label).to_bytes(8, "big"))
        h.update(label)
        h.update(len(body).to_bytes(8, "big"))
        h.update(body)
    return "sha256:" + h.hexdigest()


def load_generate_xcodeproj(root: Path):
    gen_xcode = root / "scripts/apple/generate-xcodeproj.py"
    if not gen_xcode.is_file():
        return None
    spec = importlib.util.spec_from_file_location("generate_xcodeproj", gen_xcode)
    if not spec or not spec.loader:
        return None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def sync_or_check(root: Path, check_only: bool = False) -> list[str]:
    drifts: list[str] = []

    product_meta_path = root / "product-version.json"
    product_meta = json.loads(product_meta_path.read_text(encoding="utf-8"))
    version = str(product_meta.get("version", "")).strip()
    ver_tuple = parse_semver(version)

    if "min_shell_version" in product_meta:
        min_shell = str(product_meta["min_shell_version"]).strip()
        if parse_semver(min_shell) > ver_tuple:
            drifts.append(f"product-version.json: min_shell_version {min_shell} > version {version}")

    # 1. OpenWrt Makefiles
    for rel_makefile in ("openwrt/Makefile", "openwrt/luci-app-netfleet/Makefile"):
        makefile_path = root / rel_makefile
        original = makefile_path.read_text(encoding="utf-8")
        updated, count = re.subn(r"(?m)^PKG_VERSION:=.*$", f"PKG_VERSION:={version}", original)
        if count != 1:
            drifts.append(f"{rel_makefile}: missing unique PKG_VERSION:= line")
        elif updated != original:
            if check_only:
                drifts.append(f"{rel_makefile}: PKG_VERSION drifted from {version}")
            else:
                makefile_path.write_text(updated, encoding="utf-8")

    # 2. OpenWrt LuCI menu versioned route
    menu_rel = "openwrt/luci-app-netfleet/root/usr/share/luci/menu.d/luci-app-netfleet.json"
    menu_path = root / menu_rel
    view_version = "netfleet/overview-v" + version.replace(".", "_")
    menu_orig = menu_path.read_text(encoding="utf-8")
    menu_updated, menu_count = re.subn(r"netfleet/overview-v[0-9_]+", view_version, menu_orig)
    if menu_count != 2:
        drifts.append(f"{menu_rel}: expected 2 netfleet/overview-v* routes, found {menu_count}")
    elif menu_updated != menu_orig:
        if check_only:
            drifts.append(f"{menu_rel}: view route drifted from {view_version}")
        else:
            menu_path.write_text(menu_updated, encoding="utf-8")

    # 3. macOS desktop/app/Info.plist + Sparkle contract
    plist_rel = "desktop/app/Info.plist"
    plist_path = root / plist_rel
    plist_data = plistlib.loads(plist_path.read_bytes())
    short_ver = str(plist_data.get("CFBundleShortVersionString", "")).strip()
    build_raw = str(plist_data.get("CFBundleVersion", "0")).strip()
    if not re.fullmatch(r"[1-9][0-9]*", build_raw):
        drifts.append(f"{plist_rel}: CFBundleVersion must be a positive integer, got {build_raw!r}")
    if short_ver != version:
        if check_only:
            drifts.append(f"{plist_rel}: CFBundleShortVersionString={short_ver!r} != {version!r}")
        else:
            plist_data["CFBundleShortVersionString"] = version
            current_build = int(build_raw) if build_raw.isdigit() else 0
            build_raw = str(current_build + 1)
            plist_data["CFBundleVersion"] = build_raw
            with plist_path.open("wb") as handle:
                plistlib.dump(plist_data, handle, sort_keys=False)

    if plist_data.get("SUFeedURL") != EXPECTED_FEED_URL:
        drifts.append(f"{plist_rel}: SUFeedURL={plist_data.get('SUFeedURL')!r} != {EXPECTED_FEED_URL!r}")
    if plist_data.get("SUEnableAutomaticChecks") is not True:
        drifts.append(f"{plist_rel}: SUEnableAutomaticChecks must be true")
    if plist_data.get("SUAutomaticallyUpdate") is not False:
        drifts.append(f"{plist_rel}: SUAutomaticallyUpdate must be false")
    if plist_data.get("SUAllowsAutomaticUpdates") is not False:
        drifts.append(f"{plist_rel}: SUAllowsAutomaticUpdates must be false")
    pub_key = plist_data.get("SUPublicEDKey")
    if not isinstance(pub_key, str) or len(base64.b64decode(pub_key, validate=True)) != 32:
        drifts.append(f"{plist_rel}: SUPublicEDKey must be a valid 32-byte Ed25519 public key")

    # 4. desktop/app/Package.swift & Package.resolved opl-menubar-kit >= 0.10.1 contract
    pkg_swift = (root / "desktop/app/Package.swift").read_text(encoding="utf-8")
    if "gaofeng21cn/opl-menubar-kit" not in pkg_swift:
        drifts.append("desktop/app/Package.swift: must depend on gaofeng21cn/opl-menubar-kit")
    resolved_path = root / "desktop/app/Package.resolved"
    if resolved_path.is_file():
        resolved = json.loads(resolved_path.read_text(encoding="utf-8"))
        pins = {p.get("identity"): p.get("state", {}) for p in resolved.get("pins", [])}
        mb_state = pins.get("opl-menubar-kit")
        if not mb_state:
            drifts.append("desktop/app/Package.resolved: missing opl-menubar-kit pin")
        else:
            mb_ver = str(mb_state.get("version", "0.0.0"))
            if parse_semver(mb_ver) < MIN_MENUBAR_KIT_VERSION:
                drifts.append(
                    f"desktop/app/Package.resolved: opl-menubar-kit {mb_ver} < "
                    f"{'.'.join(map(str, MIN_MENUBAR_KIT_VERSION))}"
                )
    else:
        drifts.append("desktop/app/Package.resolved: missing file")

    # 5. pyproject.toml & uv.lock
    pyproject_path = root / "pyproject.toml"
    if pyproject_path.is_file():
        py_orig = pyproject_path.read_text(encoding="utf-8")
        py_updated, py_count = re.subn(
            r'(?m)^(version\s*=\s*")([^"]+)(")\s*$',
            rf"\g<1>{version}\3",
            py_orig,
            count=1,
        )
        if py_count != 1:
            drifts.append("pyproject.toml: missing version = \"...\" line")
        elif py_updated != py_orig:
            if check_only:
                drifts.append(f"pyproject.toml: version drifted from {version}")
            else:
                pyproject_path.write_text(py_updated, encoding="utf-8")

    uv_lock_path = root / "uv.lock"
    if uv_lock_path.is_file():
        uv_orig = uv_lock_path.read_text(encoding="utf-8")
        uv_updated, uv_count = re.subn(
            r'(name\s*=\s*"opl-netfleet-host"\r?\nversion\s*=\s*")([^"]+)(")',
            rf"\g<1>{version}\3",
            uv_orig,
            count=1,
        )
        if uv_count == 1 and uv_updated != uv_orig:
            if check_only:
                drifts.append(f"uv.lock: opl-netfleet-host version drifted from {version}")
            else:
                uv_lock_path.write_text(uv_updated, encoding="utf-8")

    # 6. Go & Swift fallback version literals across core/ and apple/
    regex_targets = [
        ("core/cmd/netfleetd/main.go", r'(\bvar\s+version\s*=\s*")([^"]+)(")'),
        ("core/internal/platform/macos/desktop.go", r'(\bopts\.Version\s*=\s*")([^"]+)(")'),
        ("core/internal/platform/openwrt/daemon.go", r'(\bopts\.Version\s*=\s*")([^"]+)(")'),
        ("core/appletunnel/engine.go", r'(\bcfg\.Version\s*=\s*")([^"]+)(")'),
        ("apple/corebind/capi.go", r'(\bbuildVersion\s*=\s*")([^"]+)(")'),
        (
            "apple/App/AppleDesktopAPIBridge.swift",
            r'(CFBundleShortVersionString"\]\s*as\?\s*String\)\s*\?\?\s*")([0-9]+\.[0-9]+\.[0-9]+)(")',
        ),
    ]
    for rel_path, pattern in regex_targets:
        fpath = root / rel_path
        if not fpath.is_file():
            continue
        orig = fpath.read_text(encoding="utf-8")
        updated, count = re.subn(pattern, rf"\g<1>{version}\3", orig, count=1)
        if count != 1:
            drifts.append(f"{rel_path}: missing version pattern {pattern}")
        elif updated != orig:
            if check_only:
                drifts.append(f"{rel_path}: embedded version literal drifted from {version}")
            else:
                fpath.write_text(updated, encoding="utf-8")

    # 7. JSON package manifests (ui, cloud, integrations/opl-netfleet-connector)
    for rel_json in (
        "ui/package.json",
        "cloud/package.json",
        "integrations/opl-netfleet-connector/plugin.json",
    ):
        jpath = root / rel_json
        if not jpath.is_file():
            continue
        jdata = json.loads(jpath.read_text(encoding="utf-8"))
        if jdata.get("version") != version:
            if check_only:
                drifts.append(f"{rel_json}: version={jdata.get('version')!r} != {version!r}")
            else:
                ordered: dict[str, object] = {}
                inserted = False
                for k, v in jdata.items():
                    ordered[k] = version if k == "version" else v
                    if k == "version":
                        inserted = True
                    elif k == "name" and "version" not in jdata:
                        ordered["version"] = version
                        inserted = True
                if not inserted:
                    ordered["version"] = version
                jpath.write_text(json.dumps(ordered, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

    # 8. integrations/opl-netfleet-connector/opl-package.json (version + u64be content_lock.digest)
    conn_dir = root / "integrations/opl-netfleet-connector"
    conn_pkg_path = conn_dir / "opl-package.json"
    if conn_pkg_path.is_file():
        conn_pkg = json.loads(conn_pkg_path.read_text(encoding="utf-8"))
        lock = conn_pkg.get("content_lock", {})
        lock_paths = list(lock.get("paths", []))
        expected_digest = compute_content_lock_digest(conn_dir, lock_paths)
        pkg_ver_drifted = conn_pkg.get("version") != version
        digest_drifted = lock.get("digest") != expected_digest
        if pkg_ver_drifted or digest_drifted:
            if check_only:
                if pkg_ver_drifted:
                    drifts.append(
                        f"integrations/opl-netfleet-connector/opl-package.json: "
                        f"version={conn_pkg.get('version')!r} != {version!r}"
                    )
                if digest_drifted:
                    drifts.append(
                        f"integrations/opl-netfleet-connector/opl-package.json: "
                        f"content_lock.digest={lock.get('digest')!r} != {expected_digest!r}"
                    )
            else:
                conn_pkg["version"] = version
                conn_pkg["content_lock"]["digest"] = expected_digest
                conn_pkg_path.write_text(
                    json.dumps(conn_pkg, indent=2, ensure_ascii=False) + "\n",
                    encoding="utf-8",
                )

    # 9. Apple Xcode project deterministic sync & C-ABI parity
    pbx_rel = "apple/OPLNetFleetApple.xcodeproj/project.pbxproj"
    pbx_path = root / pbx_rel
    gen_mod = load_generate_xcodeproj(root)
    if gen_mod and pbx_path.is_file():
        try:
            gen_mod.verify_cabi_alignment(root)
        except Exception as exc:
            drifts.append(f"apple/corebind C-ABI drift: {exc}")
        expected_pbx = gen_mod.render_pbxproj(version=version, build_number=build_raw)
        actual_pbx = pbx_path.read_text(encoding="utf-8")
        if actual_pbx != expected_pbx:
            if check_only:
                drifts.append(
                    f"{pbx_rel}: out of sync with generate-xcodeproj.py "
                    f"(expected MARKETING_VERSION={version}, CURRENT_PROJECT_VERSION={build_raw})"
                )
            else:
                gen_mod.generate_project(root)

    return drifts


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify all product version and contract surfaces without modifying files",
    )
    parser.add_argument(
        "--root",
        type=Path,
        default=Path(__file__).resolve().parents[1],
        help="Repository root directory",
    )
    args = parser.parse_args(argv)
    drifts = sync_or_check(args.root.resolve(), check_only=args.check)
    if drifts:
        for item in drifts:
            print(f"[version-drift] {item}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

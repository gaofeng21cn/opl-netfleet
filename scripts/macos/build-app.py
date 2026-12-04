#!/usr/bin/env python3
"""Build the local macOS MVP app. No privileged installation or network takeover."""
import argparse
import base64
import json
import importlib.util
import os
import platform
import plistlib
from pathlib import Path
import re
import shutil
import sys
import subprocess
import tempfile

from bootstrap import HERE, prepare, run, sha256, verify

REPO = HERE.parents[1]
EXPECTED_FEED_URL = "https://github.com/gaofeng21cn/opl-netfleet/releases/download/macos-stable/appcast.xml"
spec = importlib.util.spec_from_file_location("builtin_assets", HERE / "builtin-assets.py")
builtin_assets = importlib.util.module_from_spec(spec)
spec.loader.exec_module(builtin_assets)
dashboard_spec = importlib.util.spec_from_file_location("dashboard_assets", HERE / "dashboard-assets.py")
dashboard_assets = importlib.util.module_from_spec(dashboard_spec)
dashboard_spec.loader.exec_module(dashboard_assets)


def build_icon(staging, resources):
    """Convert the canonical logo to macOS representations without redrawing it."""
    logo = REPO / "assets/branding/opl-netfleet-logo.png"
    branding = resources / "assets/branding"
    branding.mkdir(parents=True)
    shutil.copy2(logo, branding / logo.name)
    iconset = staging / "NetFleet.iconset"
    iconset.mkdir()
    renderer = staging / "render-icon"
    run("swiftc", "-O", "-framework", "AppKit", HERE / "render-icon.swift", "-o", renderer)
    for size in (16, 32, 128, 256, 512):
        for scale in (1, 2):
            suffix = "@2x" if scale == 2 else ""
            run(renderer, logo, iconset / f"icon_{size}x{size}{suffix}.png", str(size * scale))
    out_icns = resources / "NetFleet.icns"
    if subprocess.run(["iconutil", "-c", "icns", str(iconset), "-o", str(out_icns)], capture_output=True).returncode != 0:
        import struct
        entries = [(b"icp4", "icon_16x16.png"), (b"ic11", "icon_16x16@2x.png"),
                   (b"icp5", "icon_32x32.png"), (b"ic12", "icon_32x32@2x.png"),
                   (b"ic07", "icon_128x128.png"), (b"ic13", "icon_128x128@2x.png"),
                   (b"ic08", "icon_256x256.png"), (b"ic14", "icon_256x256@2x.png"),
                   (b"ic09", "icon_512x512.png"), (b"ic10", "icon_512x512@2x.png")]
        chunks = [tag + struct.pack(">I", 8 + len(data)) + data
                  for tag, fname in entries for data in [(iconset / fname).read_bytes()]]
        body = b"".join(chunks)
        out_icns.write_bytes(b"icns" + struct.pack(">I", 8 + len(body)) + body)


def build_desktop_ui():
    """Build the shared React UI with the dedicated production desktop entry."""
    bun = shutil.which("bun")
    if not bun:
        raise RuntimeError("Required build tool missing: bun")
    ui = REPO / "ui"
    for args in (("install", "--frozen-lockfile"), ("run", "typecheck"), ("run", "build:desktop")):
        subprocess.run([bun, *args], cwd=ui, check=True, stdout=sys.stderr)
    output = ui / "dist-desktop"
    if not (output / "desktop.html").is_file():
        raise RuntimeError("Desktop production build did not produce desktop.html")
    return output


def validate_sparkle_plist(info):
    """Ensure Info.plist declares valid Sparkle 2 feed, Ed25519 key, and defaults."""
    if info.get("SUFeedURL") != EXPECTED_FEED_URL:
        raise RuntimeError(f"Unexpected SUFeedURL in Info.plist: {info.get('SUFeedURL')!r}")
    if info.get("SUEnableAutomaticChecks") is not True:
        raise RuntimeError("Info.plist must enable SUEnableAutomaticChecks")
    if info.get("SUAutomaticallyUpdate") is not False:
        raise RuntimeError("Info.plist must set SUAutomaticallyUpdate=false")
    if info.get("SUAllowsAutomaticUpdates") is not False:
        raise RuntimeError("Info.plist must set SUAllowsAutomaticUpdates=false")
    if info.get("CFBundleAllowMixedLocalizations") is not True:
        raise RuntimeError("Info.plist must set CFBundleAllowMixedLocalizations=true")
    region = info.get("CFBundleDevelopmentRegion")
    if not isinstance(region, str) or not region.strip():
        raise RuntimeError("Info.plist must declare a non-empty CFBundleDevelopmentRegion")
    localizations = info.get("CFBundleLocalizations")
    if not isinstance(localizations, list) or not {"zh-Hans", "zh_CN", "en"}.issubset(localizations):
        raise RuntimeError("Info.plist CFBundleLocalizations must include zh-Hans, zh_CN, and en")
    if not re.fullmatch(r"[1-9][0-9]*", str(info.get("CFBundleVersion", ""))):
        raise RuntimeError(f"CFBundleVersion must be a positive integer, got {info.get('CFBundleVersion')!r}")
    pub_key = info.get("SUPublicEDKey")
    if not isinstance(pub_key, str) or len(base64.b64decode(pub_key, validate=True)) != 32:
        raise RuntimeError("Info.plist must declare a valid 32-byte base64 SUPublicEDKey")


def build_swift_host(package_dir):
    """Build the SwiftPM desktop host linking Sparkle 2 and locate Sparkle.framework."""
    run("swift", "build", "--package-path", package_dir, "-c", "release")
    bin_dir = Path(
        subprocess.check_output(
            ["swift", "build", "--package-path", str(package_dir), "-c", "release", "--show-bin-path"],
            text=True,
        ).strip()
    )
    binary = bin_dir / "OPLNetFleet"
    if not binary.is_file():
        raise RuntimeError(f"SwiftPM build did not produce OPLNetFleet binary at {binary}")
    artifacts = package_dir / ".build/artifacts"
    sparkle_fw = artifacts / "sparkle/Sparkle/Sparkle.xcframework/macos-arm64_x86_64/Sparkle.framework"
    if not sparkle_fw.is_dir():
        matches = list(artifacts.glob("**/Sparkle.xcframework/macos-arm64_x86_64/Sparkle.framework"))
        sparkle_fw = matches[0] if matches else None
    if not sparkle_fw or not sparkle_fw.is_dir():
        raise RuntimeError(f"Sparkle.framework not found under {artifacts}")
    return binary, sparkle_fw


def sign_sparkle_framework(sparkle_dest, signing):
    """Sign Sparkle.framework components strictly inside-out, preserving Downloader.xpc entitlements."""
    version_dir = sparkle_dest / "Versions/B"
    run("codesign", *signing, version_dir / "XPCServices/Installer.xpc")
    run("codesign", *signing, "--preserve-metadata=entitlements", version_dir / "XPCServices/Downloader.xpc")
    run("codesign", *signing, version_dir / "Autoupdate")
    run("codesign", *signing, version_dir / "Updater.app")
    run("codesign", *signing, sparkle_dest)


def source_identity(repo):
    def git(*args):
        return subprocess.check_output(["git", "-C", str(repo), *args], text=True).strip()
    return {"source_commit": git("rev-parse", "HEAD^{commit}"),
            "source_tree": git("rev-parse", "HEAD^{tree}"),
            "working_tree_dirty": bool(git("status", "--porcelain", "--untracked-files=all"))}


def build_identity(repo, require_clean=False, signing_identity=None):
    if signing_identity and not require_clean:
        raise RuntimeError("Developer ID distribution requires --require-clean-source")
    identity = source_identity(repo)
    if require_clean and identity["working_tree_dirty"]:
        raise RuntimeError("Local delivery requires committed, clean source; use a development build for uncommitted changes")
    info = plistlib.loads((repo / "desktop/app/Info.plist").read_bytes())
    return {"schema": "opl-netfleet-macos-build.v1", "platform": "macos",
            "package_version": info["CFBundleShortVersionString"],
            "package_release": info["CFBundleVersion"], "build_target_arch": platform.machine(),
            "channel": "distribution" if signing_identity else ("local" if require_clean else "development"), **identity}


def verify_source_unchanged(repo, identity):
    current = source_identity(repo)
    if current != {key: identity[key] for key in current}:
        raise RuntimeError("Source identity changed during build; previous app preserved")


def build_netfleetd(dest_bin, version):
    """Build the single static Go control-plane daemon for macOS."""
    go = shutil.which("go")
    if not go:
        raise RuntimeError("Required build tool missing: go")
    go_arch = "arm64" if platform.machine() == "arm64" else "amd64"
    env = dict(os.environ, CGO_ENABLED="0", GOOS="darwin", GOARCH=go_arch)
    subprocess.run(
        [go, "build", "-C", str(REPO / "core"), "-trimpath",
         f"-ldflags=-s -w -X main.version={version}", "-o", str(dest_bin), "./cmd/netfleetd"],
        check=True, env=env, stdout=sys.stderr,
    )
    dest_bin.chmod(0o755)
    run(dest_bin, "--version")


def build(output, cache, require_clean=False, signing_identity=None):
    if output.suffix != ".app":
        raise RuntimeError("Output must have an .app extension")
    for relative in ("desktop/app/Package.swift", "desktop/app/AppUpdater.swift",
                     "desktop/app/NativeSplitChrome.swift", "desktop/app/main.swift",
                     "desktop/app/Info.plist", "desktop/helper/NetworkHelper.swift",
                     "core/cmd/netfleetd/main.go", "ui/desktop.html", "ui/vite.desktop.config.ts",
                     "assets/branding/opl-netfleet-logo.png"):
        if not (REPO / relative).is_file():
            raise RuntimeError(f"Required desktop source missing: {relative}")
    info = plistlib.loads((REPO / "desktop/app/Info.plist").read_bytes())
    validate_sparkle_plist(info)
    identity = build_identity(REPO, require_clean, signing_identity)
    web = build_desktop_ui()
    runtime = prepare(cache)
    host_binary, sparkle_fw_src = build_swift_host(REPO / "desktop/app")
    # A sibling staging directory preserves a previously built app on failure.
    output.parent.mkdir(parents=True, exist_ok=True)
    staging = Path(tempfile.mkdtemp(prefix=".netfleet-app-", dir=output.parent))
    app = staging / output.name
    contents = app / "Contents"
    frameworks = contents / "Frameworks"
    resources = contents / "Resources"
    (contents / "MacOS").mkdir(parents=True)
    frameworks.mkdir()
    resources.mkdir()
    try:
        build_icon(staging, resources)
        shutil.copytree(REPO / "desktop/helper", resources / "desktop/helper",
                        ignore=shutil.ignore_patterns("__pycache__", "*.pyc"))
        shutil.copytree(web, resources / "desktop/web")
        builtin_assets.prepare_builtin(resources / "builtin", cache / "rulesets")
        (resources / "runtime/bin").mkdir(parents=True)
        shutil.copy2(runtime / "bin/mihomo", resources / "runtime/bin/mihomo")
        build_netfleetd(resources / "runtime/bin/netfleetd", info["CFBundleShortVersionString"])
        shutil.copytree(runtime / "licenses", resources / "licenses")
        dashboard_assets.prepare_dashboard(resources / "dashboard", cache / "dashboard", resources / "licenses")
        shutil.copy2(REPO / "LICENSE", resources / "licenses/OPL-NetFleet-LICENSE")
        upstream = json.loads((resources / "builtin/rulesets.lock.json").read_text())["upstream"]
        (resources / "licenses/meta-rules-dat-NOTICE").write_text(
            f"MetaCubeX/meta-rules-dat rulesets ({upstream['license']})\n"
            f"Source: https://github.com/{upstream['repository']}/tree/{upstream['commit']}\n"
            "GPL-3.0 license text is included in mihomo-LICENSE.\n")
        for name in ("dependencies.json", "dependency-receipt.json"):
            shutil.copy2(runtime / name, resources / name)
        shutil.copy2(REPO / "desktop/app/Info.plist", contents / "Info.plist")
        (resources / "build.json").write_text(json.dumps(identity, indent=2) + "\n")
        run("ditto", host_binary, contents / "MacOS/OPL NetFleet")
        sparkle_dest = frameworks / "Sparkle.framework"
        run("ditto", sparkle_fw_src, sparkle_dest)
        run("swiftc", "-O", "-target", platform.machine() + "-apple-macosx13.0", "-framework", "SystemConfiguration",
            REPO / "desktop/helper/NetworkHelper.swift", "-o",
            resources / "runtime/bin/netfleet-network-helper")
        verify(resources / "runtime")
        signing = ["--force", "--sign", signing_identity or "-"]
        if signing_identity:
            signing += ["--options", "runtime", "--timestamp"]
        sign_sparkle_framework(sparkle_dest, signing)
        for path in sorted(app.rglob("*")):
            if sparkle_dest in path.parents or path == sparkle_dest:
                continue
            if path.is_file() and not path.is_symlink():
                kind = subprocess.check_output(["file", "-b", str(path)], text=True)
                if "Mach-O" in kind:
                    run("codesign", *signing, path)
        run("codesign", *signing, app)
        if signing_identity:
            details = subprocess.run(["codesign", "-dv", "--verbose=4", str(app)], capture_output=True, text=True, check=True).stderr
            if "Authority=Developer ID Application:" not in details or "runtime" not in details:
                raise RuntimeError("Distribution requires Developer ID Application and hardened runtime")
        run("codesign", "--verify", "--deep", "--strict", app)
        verify_source_unchanged(REPO, identity)
        receipt = {"app": str(output), **identity,
                   "dependency_lock_sha256": sha256(HERE / "dependencies.json"),
                   "brand_logo_sha256": sha256(REPO / "assets/branding/opl-netfleet-logo.png"),
                   "signing": "developer-id" if signing_identity else "ad-hoc", "notarized": False,
                   "network_settings_changed": False,
                   "checks": ["react_typecheck", "desktop_production_build", "netfleetd_version", "mihomo_version",
                              "dashboard_assets_pinned", "portable_dynamic_libraries", "sparkle_embedded_and_signed", "codesign_strict"]}
        previous = output.with_name(output.name + ".previous")
        if previous.exists():
            shutil.rmtree(previous)
        if output.exists():
            output.rename(previous)
        app.rename(output)
        if previous.exists():
            shutil.rmtree(previous)
        (output.parent / "build-receipt.json").write_text(json.dumps(receipt, indent=2) + "\n")
        print(json.dumps(receipt, indent=2))
    finally:
        shutil.rmtree(staging)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, default=REPO / ".build/macos/OPL NetFleet.app")
    parser.add_argument("--cache", type=Path, default=Path.home() / ".cache/opl-netfleet/macos")
    parser.add_argument("--require-clean-source", action="store_true",
                        help="Build for local delivery; reject uncommitted source before building")
    parser.add_argument("--signing-identity", help="Developer ID Application identity for distribution (requires clean source)")
    args = parser.parse_args()
    build(args.output.resolve(), args.cache.resolve(), args.require_clean_source, args.signing_identity)

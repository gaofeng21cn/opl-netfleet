#!/usr/bin/env python3
"""Stage builtin resources, generate OPLNetFleetApple.xcodeproj, and build iOS + macOS host & PacketTunnel targets."""
from __future__ import annotations

import argparse
import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_OUTPUT_ROOT = ROOT / ".build" / "apple"


def load_generator():
    spec = importlib.util.spec_from_file_location("generate_xcodeproj", ROOT / "scripts" / "apple" / "generate-xcodeproj.py")
    mod = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    spec.loader.exec_module(mod)
    return mod


def resolve_developer_dir(env: dict[str, str] | None = None) -> str:
    cur = dict(os.environ if env is None else env)
    if cur.get("DEVELOPER_DIR", "").strip():
        return cur["DEVELOPER_DIR"].strip()
    xcode_dev = Path("/Applications/Xcode.app/Contents/Developer")
    if xcode_dev.is_dir():
        probe = subprocess.run(["xcodebuild", "-version"], env=cur, capture_output=True, text=True, check=False)
        if probe.returncode != 0:
            return str(xcode_dev)
    return ""


def stage_builtin_resources(repo_root: Path = ROOT, offline_json_only: bool = False) -> Path:
    dest = repo_root / "apple" / "Resources" / "builtin"
    dest.mkdir(parents=True, exist_ok=True)
    if not offline_json_only:
        builtin_script = repo_root / "scripts" / "macos" / "builtin-assets.py"
        if builtin_script.is_file():
            subprocess.run([sys.executable, str(builtin_script), "--output", str(dest)], cwd=repo_root, check=True)
            return dest
    src_etc = repo_root / "openwrt" / "files" / "etc" / "opl-netfleet"
    for rel in ("rulesets.lock.json", "probes.v1.json", "direct-cdn.v1.json"):
        if (src_etc / rel).is_file():
            shutil.copy2(src_etc / rel, dest / rel)
    if (src_etc / "policy-sources").is_dir():
        if (dest / "policy-sources").exists():
            shutil.rmtree(dest / "policy-sources")
        shutil.copytree(src_etc / "policy-sources", dest / "policy-sources")
    (dest / "rulesets").mkdir(exist_ok=True)
    return dest


def stage_web_resources(repo_root: Path = ROOT, rebuild_ui: bool = False) -> Path:
    dest = repo_root / "apple" / "Resources" / "web"
    dist_dir = repo_root / "ui" / "dist-desktop"
    if rebuild_ui or not (dist_dir / "desktop.html").is_file():
        subprocess.run(["npm", "--prefix", "ui", "run", "build:desktop"], cwd=repo_root, check=True)
    if dest.exists():
        shutil.rmtree(dest)
    shutil.copytree(dist_dir, dest)
    return dest


def sdk_destination_and_arch(sdk: str) -> tuple[str, str]:
    if sdk == "iphonesimulator":
        return "generic/platform=iOS Simulator", "arm64"
    if sdk == "iphoneos":
        return "generic/platform=iOS", "arm64"
    if sdk == "macosx":
        return "generic/platform=macOS", "arm64"
    raise ValueError(f"Unsupported sdk: {sdk}")


def build_host_targets(
    sdks: list[str],
    configuration: str = "Release",
    bundle_prefix: str = "com.onepersonlab.netfleet.apple",
    development_team: str = "",
    offline_builtin: bool = False,
    output_root: Path = DEFAULT_OUTPUT_ROOT,
) -> dict:
    gen = load_generator()
    stage_builtin_resources(ROOT, offline_json_only=offline_builtin)
    stage_web_resources(ROOT, rebuild_ui=not offline_builtin)
    xcodeproj = gen.generate_project(ROOT, bundle_prefix=bundle_prefix)

    base_env = dict(os.environ)
    dev_dir = resolve_developer_dir(base_env)
    if dev_dir:
        base_env["DEVELOPER_DIR"] = dev_dir

    xcfw = output_root / "NetFleetCore.xcframework"
    if not xcfw.is_dir():
        subprocess.run(
            [sys.executable, str(ROOT / "scripts" / "apple" / "build-xcframework.py"), "--output-dir", str(output_root)],
            cwd=ROOT,
            env=base_env,
            check=True,
        )

    derived_root = output_root / "DerivedData"
    records = []
    for sdk in sdks:
        destination, arch = sdk_destination_and_arch(sdk)
        sdk_derived = derived_root / sdk
        cmd = [
            "xcodebuild",
            "-project", str(xcodeproj),
            "-scheme", "OPLNetFleetHost",
            "-configuration", configuration,
            "-sdk", sdk,
            "-destination", destination,
            "-derivedDataPath", str(sdk_derived),
            f"ARCHS={arch}",
            "ONLY_ACTIVE_ARCH=YES",
            f"NETFLEET_BUNDLE_ID_PREFIX={bundle_prefix}",
        ]
        if development_team:
            cmd.extend([f"DEVELOPMENT_TEAM={development_team}", "CODE_SIGN_STYLE=Automatic"])
        else:
            cmd.extend(["CODE_SIGNING_ALLOWED=NO", "CODE_SIGNING_REQUIRED=NO", "CODE_SIGN_IDENTITY="])

        print(f"[OPLNetFleetApple] building OPLNetFleetHost for sdk={sdk} ({configuration}) ...", flush=True)
        subprocess.run(cmd, cwd=ROOT, env=base_env, check=True)

        products_dir = sdk_derived / "Build" / "Products"
        app_matches = list(products_dir.glob("**/OPLNetFleetHost.app"))
        appex_matches = list(products_dir.glob("**/OPLNetFleetTunnel.appex"))
        if not app_matches or not appex_matches:
            raise RuntimeError(f"Expected OPLNetFleetHost.app and OPLNetFleetTunnel.appex under {products_dir}")
        records.append({
            "sdk": sdk,
            "configuration": configuration,
            "arch": arch,
            "host_app": str(app_matches[0].relative_to(ROOT)),
            "embedded_tunnel_appex": str(appex_matches[0].relative_to(ROOT)),
        })

    receipt = {
        "schema": "opl-netfleet-apple-host-build.v1",
        "package_version": gen.read_product_version(ROOT),
        "bundle_id_prefix": bundle_prefix,
        "signed": bool(development_team),
        "targets": records,
    }
    output_root.mkdir(parents=True, exist_ok=True)
    (output_root / "host-build.json").write_text(json.dumps(receipt, indent=2) + "\n", encoding="utf-8")
    return receipt


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sdks", default="iphonesimulator,iphoneos,macosx")
    parser.add_argument("--configuration", default="Release", choices=("Debug", "Release"))
    parser.add_argument("--bundle-id-prefix", default="com.onepersonlab.netfleet.apple")
    parser.add_argument("--development-team", default="")
    parser.add_argument("--offline-builtin", action="store_true")
    parser.add_argument("--generate-only", action="store_true")
    args = parser.parse_args()
    if args.generate_only:
        stage_builtin_resources(ROOT, offline_json_only=True)
        stage_web_resources(ROOT, rebuild_ui=False)
        load_generator().generate_project(ROOT, bundle_prefix=args.bundle_id_prefix)
        sys.exit(0)
    sdks = [s.strip() for s in args.sdks.split(",") if s.strip()]
    print(json.dumps(build_host_targets(sdks, args.configuration, args.bundle_id_prefix, args.development_team, args.offline_builtin), indent=2))

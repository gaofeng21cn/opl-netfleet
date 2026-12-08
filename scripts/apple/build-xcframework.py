#!/usr/bin/env python3
"""Build NetFleetCore.xcframework (iOS + iOS Simulator + macOS) from apple/corebind."""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[2]
COREBIND_DIR = ROOT / "apple" / "corebind"
HEADERS_SRC = COREBIND_DIR / "include"
MACOS_DEPS_JSON = ROOT / "scripts" / "macos" / "dependencies.json"
PRODUCT_VERSION_JSON = ROOT / "product-version.json"
DEFAULT_OUTPUT_ROOT = ROOT / ".build" / "apple"
FRAMEWORK_NAME = "NetFleetCore"
ARCHIVE_FILENAME = f"lib{FRAMEWORK_NAME}.a"

PLATFORM_CHOICES = ("ios", "ios-simulator", "macos")


def read_product_version(repo_root: Path = ROOT) -> str:
    data = json.loads((repo_root / "product-version.json").read_text())
    version = str(data.get("version", "")).strip()
    if not version:
        raise RuntimeError("product-version.json is missing version")
    return version


def read_pinned_mihomo_version(repo_root: Path = ROOT) -> str:
    deps = json.loads((repo_root / "scripts" / "macos" / "dependencies.json").read_text())
    ver = str(deps.get("mihomo", {}).get("version", "")).strip()
    if not ver:
        raise RuntimeError("scripts/macos/dependencies.json is missing mihomo.version")
    return ver.removeprefix("v")


def read_corebind_mihomo_version(repo_root: Path = ROOT) -> str:
    gomod = (repo_root / "apple" / "corebind" / "go.mod").read_text()
    match = re.search(r"(?m)^\s*github\.com/metacubex/mihomo\s+v([^\s]+)", gomod)
    if not match:
        raise RuntimeError("apple/corebind/go.mod does not declare github.com/metacubex/mihomo")
    return match.group(1).strip()


def verify_mihomo_version_alignment(repo_root: Path = ROOT) -> str:
    expected = read_pinned_mihomo_version(repo_root)
    actual = read_corebind_mihomo_version(repo_root)
    if actual != expected:
        raise RuntimeError(
            f"Embedded Mihomo version drift: apple/corebind/go.mod has v{actual}, "
            f"expected v{expected} from scripts/macos/dependencies.json"
        )
    return expected


def extract_header_exports(header_text: str) -> set[str]:
    return set(re.findall(r"\b(NF[A-Za-z0-9_]+)\s*\(", header_text))


def extract_cgo_exports(capi_go_text: str) -> set[str]:
    return set(re.findall(r"(?m)^//export\s+(NF[A-Za-z0-9_]+)\s*$", capi_go_text))


def verify_cabi_contract(repo_root: Path = ROOT) -> set[str]:
    header = (repo_root / "apple" / "corebind" / "include" / "NetFleetCoreC.h").read_text()
    capi = (repo_root / "apple" / "corebind" / "capi.go").read_text()
    h_syms = extract_header_exports(header)
    go_syms = extract_cgo_exports(capi)
    if not h_syms:
        raise RuntimeError("No NF* declarations found in NetFleetCoreC.h")
    if h_syms != go_syms:
        missing_in_go = sorted(h_syms - go_syms)
        missing_in_h = sorted(go_syms - h_syms)
        raise RuntimeError(
            f"C-ABI export mismatch between NetFleetCoreC.h and capi.go: "
            f"missing_in_go={missing_in_go}, missing_in_header={missing_in_h}"
        )
    return h_syms


def resolve_developer_dir(env: dict[str, str] | None = None) -> str:
    cur_env = dict(os.environ if env is None else env)
    explicit = cur_env.get("DEVELOPER_DIR", "").strip()
    if explicit:
        return explicit
    default_xcode = Path("/Applications/Xcode.app/Contents/Developer")
    if default_xcode.is_dir():
        probe = subprocess.run(
            ["xcodebuild", "-version"],
            env=cur_env,
            text=True,
            capture_output=True,
            check=False,
        )
        if probe.returncode != 0:
            return str(default_xcode)
    return ""


def target_specs(platforms: list[str], sim_archs: tuple[str, ...] = ("arm64", "amd64")) -> list[dict]:
    specs: list[dict] = []
    for plat in platforms:
        if plat == "ios":
            specs.append({
                "platform": "ios",
                "slice_id": "ios-arm64",
                "sdk": "iphoneos",
                "slices": [
                    {"goos": "ios", "goarch": "arm64", "clang_arch": "arm64", "triple": "arm64-apple-ios16.0"}
                ],
            })
        elif plat == "ios-simulator":
            sub_slices = []
            for arch in sim_archs:
                if arch == "arm64":
                    sub_slices.append({
                        "goos": "ios",
                        "goarch": "arm64",
                        "clang_arch": "arm64",
                        "triple": "arm64-apple-ios16.0-simulator",
                    })
                elif arch in ("amd64", "x86_64"):
                    sub_slices.append({
                        "goos": "ios",
                        "goarch": "amd64",
                        "clang_arch": "x86_64",
                        "triple": "x86_64-apple-ios16.0-simulator",
                    })
                else:
                    raise ValueError(f"Unsupported simulator arch: {arch}")
            label = "_".join(s["clang_arch"] for s in sub_slices)
            specs.append({
                "platform": "ios-simulator",
                "slice_id": f"ios-{label}-simulator",
                "sdk": "iphonesimulator",
                "slices": sub_slices,
            })
        elif plat == "macos":
            specs.append({
                "platform": "macos",
                "slice_id": "macos-arm64",
                "sdk": "macosx",
                "slices": [
                    {"goos": "darwin", "goarch": "arm64", "clang_arch": "arm64", "triple": "arm64-apple-macos13.0"}
                ],
            })
        else:
            raise ValueError(f"Unknown platform: {plat}")
    return specs


def build_identity(repo_root: Path, require_clean: bool = False) -> dict:
    def git(*args: str) -> str:
        return subprocess.check_output(["git", "-C", str(repo_root), *args], text=True).strip()

    dirty = bool(git("status", "--porcelain"))
    if require_clean and dirty:
        raise RuntimeError("Clean source tree is required when --require-clean-source is set")
    return {
        "package_version": read_product_version(repo_root),
        "mihomo_version": verify_mihomo_version_alignment(repo_root),
        "source_commit": git("rev-parse", "HEAD"),
        "source_tree": git("rev-parse", "HEAD^{tree}"),
        "working_tree_dirty": dirty,
        "channel": "development" if dirty else "local",
    }


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def xcrun_lookup(sdk: str, args: list[str], base_env: dict[str, str]) -> str:
    out = subprocess.check_output(["xcrun", "--sdk", sdk, *args], env=base_env, text=True).strip()
    if not out:
        raise RuntimeError(f"xcrun --sdk {sdk} {' '.join(args)} returned empty output")
    return out


def compile_arch_archive(
    sdk: str,
    goos: str,
    goarch: str,
    clang_arch: str,
    triple: str,
    version: str,
    out_archive: Path,
    base_env: dict[str, str],
    mihomo_version: str = "",
) -> None:
    sdk_path = xcrun_lookup(sdk, ["--show-sdk-path"], base_env)
    cc = xcrun_lookup(sdk, ["--find", "clang"], base_env)
    cxx = xcrun_lookup(sdk, ["--find", "clang++"], base_env)
    cflags = f"-isysroot {sdk_path} -arch {clang_arch} -target {triple}"

    env = dict(base_env)
    env.update({
        "CGO_ENABLED": "1",
        "GOOS": goos,
        "GOARCH": goarch,
        "CC": cc,
        "CXX": cxx,
        "CGO_CFLAGS": cflags,
        "CGO_CXXFLAGS": cflags,
        "CGO_LDFLAGS": cflags,
    })
    out_archive.parent.mkdir(parents=True, exist_ok=True)
    cmd = [
        "go",
        "build",
        "-trimpath",
        "-tags",
        "with_gvisor",
        "-buildmode=c-archive",
        "-ldflags",
        f"-s -w -X main.buildVersion={version}" + (f" -X github.com/metacubex/mihomo/constant.Version=v{mihomo_version}" if mihomo_version else ""),
        "-o",
        str(out_archive),
        ".",
    ]
    subprocess.run(cmd, cwd=COREBIND_DIR, env=env, check=True)


def build_xcframework(
    output_root: Path = DEFAULT_OUTPUT_ROOT,
    platforms: list[str] | None = None,
    sim_archs: tuple[str, ...] = ("arm64", "amd64"),
    require_clean: bool = False,
) -> tuple[Path, dict]:
    verify_cabi_contract(ROOT)
    identity = build_identity(ROOT, require_clean=require_clean)
    selected = platforms or list(PLATFORM_CHOICES)
    specs = target_specs(selected, sim_archs=sim_archs)

    base_env = dict(os.environ)
    dev_dir = resolve_developer_dir(base_env)
    if dev_dir:
        base_env["DEVELOPER_DIR"] = dev_dir

    output_root.mkdir(parents=True, exist_ok=True)
    xcframework_path = output_root / f"{FRAMEWORK_NAME}.xcframework"
    if xcframework_path.exists():
        shutil.rmtree(xcframework_path)

    with tempfile.TemporaryDirectory(prefix="netfleet-xcfw-") as tmp:
        tmp_root = Path(tmp)
        staged_headers = tmp_root / "include"
        staged_headers.mkdir(parents=True, exist_ok=True)
        shutil.copy2(HEADERS_SRC / "NetFleetCoreC.h", staged_headers / "NetFleetCoreC.h")
        shutil.copy2(HEADERS_SRC / "module.modulemap", staged_headers / "module.modulemap")

        xcodebuild_args = ["xcodebuild", "-create-xcframework"]
        slice_records = []

        for spec in specs:
            slice_dir = tmp_root / spec["slice_id"]
            slice_dir.mkdir(parents=True, exist_ok=True)
            built_archives: list[Path] = []

            for sub in spec["slices"]:
                arch_out = slice_dir / sub["clang_arch"] / ARCHIVE_FILENAME
                print(
                    f"[NetFleetCore] compiling {spec['slice_id']} ({sub['triple']}) ...",
                    flush=True,
                )
                compile_arch_archive(
                    sdk=spec["sdk"],
                    goos=sub["goos"],
                    goarch=sub["goarch"],
                    clang_arch=sub["clang_arch"],
                    triple=sub["triple"],
                    version=identity["package_version"],
                    out_archive=arch_out,
                    base_env=base_env,
                    mihomo_version=identity["mihomo_version"],
                )
                built_archives.append(arch_out)

            final_archive = slice_dir / ARCHIVE_FILENAME
            if len(built_archives) == 1:
                shutil.copy2(built_archives[0], final_archive)
            else:
                subprocess.run(
                    ["lipo", "-create", *(str(a) for a in built_archives), "-output", str(final_archive)],
                    env=base_env,
                    check=True,
                )

            xcodebuild_args.extend([
                "-library",
                str(final_archive),
                "-headers",
                str(staged_headers),
            ])
            slice_records.append({
                "slice_id": spec["slice_id"],
                "platform": spec["platform"],
                "sdk": spec["sdk"],
                "archs": [s["clang_arch"] for s in spec["slices"]],
                "size_bytes": final_archive.stat().st_size,
                "sha256": sha256_file(final_archive),
            })

        xcodebuild_args.extend(["-output", str(xcframework_path)])
        subprocess.run(xcodebuild_args, env=base_env, check=True)

    manifest = {
        **identity,
        "xcframework": str(xcframework_path.relative_to(ROOT))
        if xcframework_path.is_relative_to(ROOT)
        else str(xcframework_path),
        "slices": slice_records,
    }
    (output_root / "build.json").write_text(json.dumps(manifest, indent=2) + "\n")
    return xcframework_path, manifest


def run_swift_smoke_test(xcframework_path: Path) -> dict:
    base_env = dict(os.environ)
    dev_dir = resolve_developer_dir(base_env)
    if dev_dir:
        base_env["DEVELOPER_DIR"] = dev_dir

    mac_slice = xcframework_path / "macos-arm64"
    if not mac_slice.is_dir():
        candidates = list(xcframework_path.glob("macos-*"))
        if not candidates:
            raise RuntimeError(f"No macOS slice found inside {xcframework_path}")
        mac_slice = candidates[0]

    headers_dir = mac_slice / "Headers"
    archive_path = mac_slice / ARCHIVE_FILENAME

    swift_code = r"""import Foundation
import NetFleetCoreC

func takeString(_ ptr: UnsafeMutablePointer<CChar>?) -> String {
    guard let p = ptr else { return "" }
    defer { NFFreeString(p) }
    return String(cString: p)
}

let verStr = takeString(NFVersion())
let fm = FileManager.default
let appGroup = (NSTemporaryDirectory() as NSString).appendingPathComponent("nf-swift-smoke-\(UUID().uuidString)")
try fm.createDirectory(atPath: (appGroup as NSString).appendingPathComponent("policy-sources"), withIntermediateDirectories: true)
try fm.createDirectory(atPath: (appGroup as NSString).appendingPathComponent("subscriptions"), withIntermediateDirectories: true)
defer { try? fm.removeItem(atPath: appGroup) }

let baseObj: [String: Any] = [
    "id": "base-v2",
    "bundle_version": 2,
    "rule-providers": [String: Any](),
    "services": [
        [
            "id": "openai",
            "display_name": "OpenAI",
            "business_group": "ai",
            "default_egress": "openai",
            "rules": ["DOMAIN-SUFFIX,openai.com"]
        ]
    ]
]
try JSONSerialization.data(withJSONObject: baseObj).write(
    to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("policy-sources/base-v2.json"))
)

let subObj: [String: Any] = [
    "proxies": [
        ["name": "SG-01", "type": "http", "server": "sg1.medopl.net", "port": 443],
        ["name": "JP-01", "type": "http", "server": "jp1.medopl.net", "port": 443]
    ]
]
try JSONSerialization.data(withJSONObject: subObj).write(
    to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("subscriptions/doggy.yaml"))
)

let polObj: [String: Any] = [
    "schema_version": 3,
    "main": ["target": "apple", "enabled": true],
    "policy_source": ["kind": "bundle", "ref": "bundle:base-v2"],
    "recovery_profile": ["ref": "file:Original.json"],
    "providers": [
        "doggy": ["section": "doggy", "enabled": true, "role": "primary", "billing": "subscription"]
    ],
    "regions": [
        "sg": ["display_name": "Singapore", "mode": "auto"],
        "jp": ["display_name": "Japan", "mode": "auto"]
    ],
    "provider_regions": [
        "doggy": [
            ["region": "sg", "filter": "SG"],
            ["region": "jp", "filter": "JP"]
        ]
    ],
    "egresses": [
        "overseas": ["display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"],
        "openai": ["display_name": "OpenAI", "enabled": true, "display_order": 2, "mode": "automatic"]
    ]
]
try JSONSerialization.data(withJSONObject: polObj).write(
    to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("policy.json"))
)

let cfgObj: [String: Any] = [
    "profile_kind": "mobile_extension",
    "app_group_dir": appGroup,
    "trusted_ssids": ["OPL-Home-5G"]
]
let cfgData = try JSONSerialization.data(withJSONObject: cfgObj)
let cfgStr = String(data: cfgData, encoding: .utf8)!

var errPtr: UnsafeMutablePointer<CChar>? = nil
let handle = cfgStr.withCString { NFEngineCreate($0, &errPtr) }
if handle <= 0 {
    fatalError("NFEngineCreate failed: \(takeString(errPtr))")
}

var manPtr: UnsafeMutablePointer<CChar>? = nil
let startRC = NFEngineStart(handle, &manPtr, &errPtr)
if startRC != 0 {
    fatalError("NFEngineStart failed: \(takeString(errPtr))")
}
_ = takeString(manPtr)

var respPtr: UnsafeMutablePointer<CChar>? = nil
var respLen: Int32 = 0
let statusHTTP = "GET".withCString { m in
    "/v1/status".withCString { p in
        NFEngineDispatchAPI(handle, m, p, nil, 0, &respPtr, &respLen)
    }
}
let statusBody = takeString(respPtr)
if statusHTTP != 200 {
    fatalError("GET /v1/status returned \(statusHTTP): \(statusBody)")
}

let selectPayload = Data("{\"region\":\"jp\",\"reconnect\":true}".utf8)
let selectHTTP = selectPayload.withUnsafeBytes { rawBuf in
    "POST".withCString { m in
        "/v1/egresses/openai/select".withCString { p in
            NFEngineDispatchAPI(handle, m, p, rawBuf.baseAddress, Int32(selectPayload.count), &respPtr, &respLen)
        }
    }
}
let selectBody = takeString(respPtr)
if selectHTTP != 200 {
    fatalError("POST /v1/egresses/openai/select returned \(selectHTTP): \(selectBody)")
}

let metricsJSON = takeString(NFEngineMetrics(handle))
_ = takeString(NFEngineMemoryWarning(handle))
let closeRC = NFEngineClose(handle)
if closeRC != 0 {
    fatalError("NFEngineClose failed: \(closeRC)")
}

print("{\"version\":\(verStr),\"http_status\":\(statusHTTP),\"select_status\":\(selectHTTP),\"metrics\":\(metricsJSON)}")
"""

    with tempfile.TemporaryDirectory(prefix="nf-swift-smoke-") as tmp:
        tmp_dir = Path(tmp)
        swift_src = tmp_dir / "smoke.swift"
        swift_bin = tmp_dir / "smoke"
        swift_src.write_text(swift_code)

        swiftc = xcrun_lookup("macosx", ["--find", "swiftc"], base_env)
        sdk_path = xcrun_lookup("macosx", ["--show-sdk-path"], base_env)
        cmd = [
            swiftc,
            "-sdk",
            sdk_path,
            "-target",
            "arm64-apple-macos13.0",
            "-I",
            str(headers_dir),
            str(swift_src),
            str(archive_path),
            "-framework",
            "CoreFoundation",
            "-framework",
            "Foundation",
            "-framework",
            "Security",
            "-framework",
            "SystemConfiguration",
            "-lresolv",
            "-o",
            str(swift_bin),
        ]
        subprocess.run(cmd, env=base_env, check=True)
        res = subprocess.run([str(swift_bin)], env=base_env, text=True, capture_output=True, check=True)
        return json.loads(res.stdout.strip().splitlines()[-1])


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--output-dir",
        type=Path,
        default=DEFAULT_OUTPUT_ROOT,
        help="Directory where NetFleetCore.xcframework and build.json will be emitted",
    )
    parser.add_argument(
        "--platforms",
        default="ios,ios-simulator,macos",
        help="Comma-separated platforms from: ios,ios-simulator,macos",
    )
    parser.add_argument(
        "--sim-archs",
        default="arm64,amd64",
        help="Comma-separated iOS Simulator architectures (default: arm64,amd64)",
    )
    parser.add_argument(
        "--require-clean-source",
        action="store_true",
        help="Fail if git working tree has uncommitted changes",
    )
    parser.add_argument(
        "--smoke-test-swift",
        action="store_true",
        help="Compile and run a real Swift binary linked against the macOS slice",
    )
    args = parser.parse_args()

    platforms = [p.strip() for p in args.platforms.split(",") if p.strip()]
    sim_archs = tuple(a.strip() for a in args.sim_archs.split(",") if a.strip())

    xcfw, manifest = build_xcframework(
        output_root=args.output_dir.resolve(),
        platforms=platforms,
        sim_archs=sim_archs,
        require_clean=args.require_clean_source,
    )
    print(f"[NetFleetCore] built {xcfw} ({len(manifest['slices'])} slices)")
    if args.smoke_test_swift:
        smoke = run_swift_smoke_test(xcfw)
        heap_mib = smoke["metrics"]["heap_inuse_bytes"] / (1024 * 1024)
        print(
            f"[NetFleetCore] Swift C-ABI smoke test OK: "
            f"HTTP {smoke['http_status']}/{smoke['select_status']}, "
            f"Mihomo {smoke['version']['mihomo_version']}, "
            f"HeapInuse={heap_mib:.2f} MiB"
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())

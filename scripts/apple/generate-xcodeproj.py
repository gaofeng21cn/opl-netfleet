#!/usr/bin/env python3
"""Deterministically generate apple/OPLNetFleetApple.xcodeproj for shared iOS + macOS targets."""
from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import plistlib
import re

ROOT = Path(__file__).resolve().parents[2]

EXPECTED_CABI_SYMBOLS = {
    "NFVersion",
    "NFDiscoverUtunFD",
    "NFEngineCreate",
    "NFEngineConfigureTUN",
    "NFEngineStart",
    "NFEngineDispatchAPI",
    "NFEngineProbeAndSelect",
    "NFEngineNetworkChanged",
    "NFEngineMemoryWarning",
    "NFEngineMetrics",
    "NFEngineClose",
    "NFFreeString",
}


def pbx_id(seed: str) -> str:
    return hashlib.sha1(f"opl-netfleet-apple::{seed}".encode("utf-8")).hexdigest()[:24].upper()


def pbx_str(val: str) -> str:
    if re.fullmatch(r"[A-Za-z0-9_./$]+", val):
        return val
    escaped = val.replace("\\", "\\\\").replace('"', '\\"')
    return f'"{escaped}"'


def read_product_version(repo_root: Path = ROOT) -> str:
    data = json.loads((repo_root / "product-version.json").read_text(encoding="utf-8"))
    ver = str(data.get("version", "")).strip()
    if not ver:
        raise RuntimeError("product-version.json is missing version")
    return ver


def read_build_number(repo_root: Path = ROOT) -> str:
    plist_path = repo_root / "desktop" / "app" / "Info.plist"
    if plist_path.is_file():
        info = plistlib.loads(plist_path.read_bytes())
        val = str(info.get("CFBundleVersion", "")).strip()
        if re.fullmatch(r"[1-9][0-9]*", val):
            return val
    return "1"


def verify_cabi_alignment(repo_root: Path = ROOT) -> None:
    header = repo_root / "apple" / "corebind" / "include" / "NetFleetCoreC.h"
    if not header.is_file():
        return
    text = header.read_text(encoding="utf-8")
    found = set(re.findall(r"\b(NF[A-Za-z0-9_]+)\s*\(", text))
    if found != EXPECTED_CABI_SYMBOLS:
        raise RuntimeError(
            f"NetFleetCoreC.h symbol drift: missing={sorted(EXPECTED_CABI_SYMBOLS - found)}, "
            f"extra={sorted(found - EXPECTED_CABI_SYMBOLS)}"
        )
    adapter = (repo_root / "apple" / "Extension" / "GeneratedCABIAdapter.swift").read_text(encoding="utf-8")
    for sym in EXPECTED_CABI_SYMBOLS:
        if sym not in adapter:
            raise RuntimeError(f"GeneratedCABIAdapter.swift does not reference {sym}")


def render_pbxproj(
    version: str,
    build_number: str = "1",
    bundle_prefix: str = "com.onepersonlab.netfleet.apple",
) -> str:
    shared_files = [
        "NetFleetConstants.swift",
        "OnDemandRuleBuilder.swift",
        "AppGroupIPC.swift",
        "MacEngineConvergence.swift",
        "ControlPlaneModels.swift",
        "MobileBundleImporter.swift",
        "OPLCloudSyncClient.swift",
        "TunnelManagerController.swift",
    ]
    tunnel_shared_files = [
        "NetFleetConstants.swift",
        "OnDemandRuleBuilder.swift",
        "AppGroupIPC.swift",
        "MacEngineConvergence.swift",
    ]
    app_files = [
        "NetFleetTheme.swift",
        "OPLNetFleetAppleApp.swift",
        "AppleDesktopAPIBridge.swift",
        "NetFleetWebViewContainer.swift",
        "TunnelHostRootView.swift",
    ]
    ext_files = [
        "GeneratedCABIAdapter.swift",
        "NetFleetCoreBridge.swift",
        "JetsamMemoryMonitor.swift",
        "PacketTunnelProvider.swift",
    ]
    config_files = [
        "Host-Info.plist",
        "Tunnel-Info.plist",
        "OPLNetFleetHost.ios.entitlements",
        "OPLNetFleetHost.macos.entitlements",
        "OPLNetFleetTunnel.ios.entitlements",
        "OPLNetFleetTunnel.macos.entitlements",
    ]

    file_refs: dict[str, tuple[str, str, str, str]] = {}
    for f in shared_files:
        file_refs[f"Shared/{f}"] = (pbx_id(f"fileref:Shared/{f}"), "sourcecode.swift", f, "<group>")
    for f in app_files:
        file_refs[f"App/{f}"] = (pbx_id(f"fileref:App/{f}"), "sourcecode.swift", f, "<group>")
    for f in ext_files:
        file_refs[f"Extension/{f}"] = (pbx_id(f"fileref:Extension/{f}"), "sourcecode.swift", f, "<group>")
    for f in config_files:
        ftype = "text.plist.entitlements" if f.endswith(".entitlements") else "text.plist.xml"
        file_refs[f"Config/{f}"] = (pbx_id(f"fileref:Config/{f}"), ftype, f, "<group>")

    assets_ref_id = pbx_id("fileref:Resources/Assets.xcassets")
    builtin_ref_id = pbx_id("fileref:Resources/builtin")
    web_ref_id = pbx_id("fileref:Resources/web")
    xcfw_ref_id = pbx_id("fileref:NetFleetCore.xcframework")
    ne_fw_ref_id = pbx_id("fileref:NetworkExtension.framework")
    wk_fw_ref_id = pbx_id("fileref:WebKit.framework")
    sec_fw_ref_id = pbx_id("fileref:Security.framework")
    sc_fw_ref_id = pbx_id("fileref:SystemConfiguration.framework")
    resolv_ref_id = pbx_id("fileref:libresolv.tbd")
    cxx_ref_id = pbx_id("fileref:libc++.tbd")

    host_prod_id = pbx_id("product:OPLNetFleetHost.app")
    tunnel_prod_id = pbx_id("product:OPLNetFleetTunnel.appex")

    build_files: list[tuple[str, str, str]] = []
    host_source_bf_ids: list[str] = []
    for rel in [
        *(f"Shared/{f}" for f in shared_files),
        *(f"App/{f}" for f in app_files),
        "Extension/GeneratedCABIAdapter.swift",
        "Extension/NetFleetCoreBridge.swift",
        "Extension/JetsamMemoryMonitor.swift",
    ]:
        bf_id = pbx_id(f"buildfile:host:{rel}")
        build_files.append((bf_id, file_refs[rel][0], ""))
        host_source_bf_ids.append(bf_id)

    tunnel_source_bf_ids: list[str] = []
    for rel in [*(f"Shared/{f}" for f in tunnel_shared_files), *(f"Extension/{f}" for f in ext_files)]:
        bf_id = pbx_id(f"buildfile:tunnel:{rel}")
        build_files.append((bf_id, file_refs[rel][0], ""))
        tunnel_source_bf_ids.append(bf_id)

    host_ne_bf_id = pbx_id("buildfile:host:NetworkExtension.framework")
    host_wk_bf_id = pbx_id("buildfile:host:WebKit.framework")
    build_files.append((host_ne_bf_id, ne_fw_ref_id, ""))
    build_files.append((host_wk_bf_id, wk_fw_ref_id, ""))

    tunnel_fw_bfs = [
        (pbx_id("buildfile:tunnel:NetFleetCore.xcframework"), xcfw_ref_id),
        (pbx_id("buildfile:tunnel:NetworkExtension.framework"), ne_fw_ref_id),
        (pbx_id("buildfile:tunnel:Security.framework"), sec_fw_ref_id),
        (pbx_id("buildfile:tunnel:SystemConfiguration.framework"), sc_fw_ref_id),
        (pbx_id("buildfile:tunnel:libresolv.tbd"), resolv_ref_id),
        (pbx_id("buildfile:tunnel:libc++.tbd"), cxx_ref_id),
    ]
    for bf_id, ref_id in tunnel_fw_bfs:
        build_files.append((bf_id, ref_id, ""))

    host_assets_bf_id = pbx_id("buildfile:host:Assets.xcassets")
    host_builtin_bf_id = pbx_id("buildfile:host:builtin")
    host_web_bf_id = pbx_id("buildfile:host:web")
    tunnel_builtin_bf_id = pbx_id("buildfile:tunnel:builtin")
    build_files.append((host_assets_bf_id, assets_ref_id, ""))
    build_files.append((host_builtin_bf_id, builtin_ref_id, ""))
    build_files.append((host_web_bf_id, web_ref_id, ""))
    build_files.append((tunnel_builtin_bf_id, builtin_ref_id, ""))

    embed_appex_bf_id = pbx_id("buildfile:host:embed:OPLNetFleetTunnel.appex")
    build_files.append((embed_appex_bf_id, tunnel_prod_id, "settings = {ATTRIBUTES = (RemoveHeadersOnCopy, ); }; "))

    project_id = pbx_id("project:OPLNetFleetApple")
    main_group_id = pbx_id("group:main")
    shared_group_id = pbx_id("group:Shared")
    app_group_id = pbx_id("group:App")
    ext_group_id = pbx_id("group:Extension")
    cfg_group_id = pbx_id("group:Config")
    res_group_id = pbx_id("group:Resources")
    fw_group_id = pbx_id("group:Frameworks")
    prod_group_id = pbx_id("group:Products")

    host_target_id = pbx_id("target:OPLNetFleetHost")
    tunnel_target_id = pbx_id("target:OPLNetFleetTunnel")

    host_sources_phase_id = pbx_id("phase:host:sources")
    host_fw_phase_id = pbx_id("phase:host:frameworks")
    host_res_phase_id = pbx_id("phase:host:resources")
    host_embed_phase_id = pbx_id("phase:host:embed")

    tunnel_sources_phase_id = pbx_id("phase:tunnel:sources")
    tunnel_fw_phase_id = pbx_id("phase:tunnel:frameworks")
    tunnel_res_phase_id = pbx_id("phase:tunnel:resources")

    proxy_id = pbx_id("proxy:host->tunnel")
    dep_id = pbx_id("dep:host->tunnel")

    proj_cfg_list_id = pbx_id("cfglist:project")
    host_cfg_list_id = pbx_id("cfglist:host")
    tunnel_cfg_list_id = pbx_id("cfglist:tunnel")

    proj_debug_id = pbx_id("cfg:project:Debug")
    proj_release_id = pbx_id("cfg:project:Release")
    host_debug_id = pbx_id("cfg:host:Debug")
    host_release_id = pbx_id("cfg:host:Release")
    tunnel_debug_id = pbx_id("cfg:tunnel:Debug")
    tunnel_release_id = pbx_id("cfg:tunnel:Release")

    lines: list[str] = [
        "// !$*UTF8*$!",
        "{",
        "\tarchiveVersion = 1;",
        "\tclasses = {",
        "\t};",
        "\tobjectVersion = 56;",
        "\tobjects = {",
        "",
        "/* Begin PBXBuildFile section */",
    ]
    for bf_id, ref_id, extra in build_files:
        lines.append(f"\t\t{bf_id} = {{isa = PBXBuildFile; fileRef = {ref_id}; {extra}}};")
    lines.extend([
        "/* End PBXBuildFile section */",
        "",
        "/* Begin PBXContainerItemProxy section */",
        f"\t\t{proxy_id} = {{",
        "\t\t\tisa = PBXContainerItemProxy;",
        f"\t\t\tcontainerPortal = {project_id};",
        "\t\t\tproxyType = 1;",
        f"\t\t\tremoteGlobalIDString = {tunnel_target_id};",
        "\t\t\tremoteInfo = OPLNetFleetTunnel;",
        "\t\t};",
        "/* End PBXContainerItemProxy section */",
        "",
        "/* Begin PBXCopyFilesBuildPhase section */",
        f"\t\t{host_embed_phase_id} = {{",
        "\t\t\tisa = PBXCopyFilesBuildPhase;",
        "\t\t\tbuildActionMask = 2147483647;",
        '\t\t\tdstPath = "";',
        "\t\t\tdstSubfolderSpec = 13;",
        "\t\t\tfiles = (",
        f"\t\t\t\t{embed_appex_bf_id},",
        "\t\t\t);",
        '\t\t\tname = "Embed App Extensions";',
        "\t\t\trunOnlyForDeploymentPostprocessing = 0;",
        "\t\t};",
        "/* End PBXCopyFilesBuildPhase section */",
        "",
        "/* Begin PBXFileReference section */",
    ])
    for _, (ref_id, ftype, fname, stree) in sorted(file_refs.items()):
        lines.append(
            f"\t\t{ref_id} = {{isa = PBXFileReference; lastKnownFileType = {pbx_str(ftype)}; "
            f"path = {pbx_str(fname)}; sourceTree = {pbx_str(stree)}; }};"
        )
    lines.extend([
        f'\t\t{assets_ref_id} = {{isa = PBXFileReference; lastKnownFileType = folder.assetcatalog; path = Assets.xcassets; sourceTree = "<group>"; }};',
        f'\t\t{builtin_ref_id} = {{isa = PBXFileReference; lastKnownFileType = folder; path = builtin; sourceTree = "<group>"; }};',
        f'\t\t{web_ref_id} = {{isa = PBXFileReference; lastKnownFileType = folder; path = web; sourceTree = "<group>"; }};',
        f'\t\t{xcfw_ref_id} = {{isa = PBXFileReference; lastKnownFileType = wrapper.xcframework; name = NetFleetCore.xcframework; path = "../.build/apple/NetFleetCore.xcframework"; sourceTree = "<group>"; }};',
        f"\t\t{ne_fw_ref_id} = {{isa = PBXFileReference; lastKnownFileType = wrapper.framework; name = NetworkExtension.framework; path = System/Library/Frameworks/NetworkExtension.framework; sourceTree = SDKROOT; }};",
        f"\t\t{wk_fw_ref_id} = {{isa = PBXFileReference; lastKnownFileType = wrapper.framework; name = WebKit.framework; path = System/Library/Frameworks/WebKit.framework; sourceTree = SDKROOT; }};",
        f"\t\t{sec_fw_ref_id} = {{isa = PBXFileReference; lastKnownFileType = wrapper.framework; name = Security.framework; path = System/Library/Frameworks/Security.framework; sourceTree = SDKROOT; }};",
        f"\t\t{sc_fw_ref_id} = {{isa = PBXFileReference; lastKnownFileType = wrapper.framework; name = SystemConfiguration.framework; path = System/Library/Frameworks/SystemConfiguration.framework; sourceTree = SDKROOT; }};",
        f'\t\t{resolv_ref_id} = {{isa = PBXFileReference; lastKnownFileType = "sourcecode.text-based-dylib-definition"; name = libresolv.tbd; path = usr/lib/libresolv.tbd; sourceTree = SDKROOT; }};',
        f'\t\t{cxx_ref_id} = {{isa = PBXFileReference; lastKnownFileType = "sourcecode.text-based-dylib-definition"; name = "libc++.tbd"; path = "usr/lib/libc++.tbd"; sourceTree = SDKROOT; }};',
        f"\t\t{host_prod_id} = {{isa = PBXFileReference; explicitFileType = wrapper.application; includeInIndex = 0; path = OPLNetFleetHost.app; sourceTree = BUILT_PRODUCTS_DIR; }};",
        f'\t\t{tunnel_prod_id} = {{isa = PBXFileReference; explicitFileType = "wrapper.app-extension"; includeInIndex = 0; path = OPLNetFleetTunnel.appex; sourceTree = BUILT_PRODUCTS_DIR; }};',
        "/* End PBXFileReference section */",
        "",
        "/* Begin PBXFrameworksBuildPhase section */",
        f"\t\t{host_fw_phase_id} = {{",
        "\t\t\tisa = PBXFrameworksBuildPhase;",
        "\t\t\tbuildActionMask = 2147483647;",
        "\t\t\tfiles = (",
        f"\t\t\t\t{host_ne_bf_id},",
        f"\t\t\t\t{host_wk_bf_id},",
        "\t\t\t);",
        "\t\t\trunOnlyForDeploymentPostprocessing = 0;",
        "\t\t};",
        f"\t\t{tunnel_fw_phase_id} = {{",
        "\t\t\tisa = PBXFrameworksBuildPhase;",
        "\t\t\tbuildActionMask = 2147483647;",
        "\t\t\tfiles = (",
        *[f"\t\t\t\t{bf_id}," for bf_id, _ in tunnel_fw_bfs],
        "\t\t\t);",
        "\t\t\trunOnlyForDeploymentPostprocessing = 0;",
        "\t\t};",
        "/* End PBXFrameworksBuildPhase section */",
        "",
        "/* Begin PBXGroup section */",
        f"\t\t{main_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        f"\t\t\t\t{shared_group_id},",
        f"\t\t\t\t{app_group_id},",
        f"\t\t\t\t{ext_group_id},",
        f"\t\t\t\t{cfg_group_id},",
        f"\t\t\t\t{res_group_id},",
        f"\t\t\t\t{fw_group_id},",
        f"\t\t\t\t{prod_group_id},",
        "\t\t\t);",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{shared_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        *[f"\t\t\t\t{file_refs[f'Shared/{f}'][0]}," for f in shared_files],
        "\t\t\t);",
        "\t\t\tpath = Shared;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{app_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        *[f"\t\t\t\t{file_refs[f'App/{f}'][0]}," for f in app_files],
        "\t\t\t);",
        "\t\t\tpath = App;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{ext_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        *[f"\t\t\t\t{file_refs[f'Extension/{f}'][0]}," for f in ext_files],
        "\t\t\t);",
        "\t\t\tpath = Extension;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{cfg_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        *[f"\t\t\t\t{file_refs[f'Config/{f}'][0]}," for f in config_files],
        "\t\t\t);",
        "\t\t\tpath = Config;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{res_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        f"\t\t\t\t{assets_ref_id},",
        f"\t\t\t\t{builtin_ref_id},",
        f"\t\t\t\t{web_ref_id},",
        "\t\t\t);",
        "\t\t\tpath = Resources;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{fw_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        f"\t\t\t\t{xcfw_ref_id},",
        f"\t\t\t\t{ne_fw_ref_id},",
        f"\t\t\t\t{wk_fw_ref_id},",
        f"\t\t\t\t{sec_fw_ref_id},",
        f"\t\t\t\t{sc_fw_ref_id},",
        f"\t\t\t\t{resolv_ref_id},",
        f"\t\t\t\t{cxx_ref_id},",
        "\t\t\t);",
        "\t\t\tname = Frameworks;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        f"\t\t{prod_group_id} = {{",
        "\t\t\tisa = PBXGroup;",
        "\t\t\tchildren = (",
        f"\t\t\t\t{host_prod_id},",
        f"\t\t\t\t{tunnel_prod_id},",
        "\t\t\t);",
        "\t\t\tname = Products;",
        '\t\t\tsourceTree = "<group>";',
        "\t\t};",
        "/* End PBXGroup section */",
        "",
        "/* Begin PBXNativeTarget section */",
        f"\t\t{host_target_id} = {{",
        "\t\t\tisa = PBXNativeTarget;",
        f"\t\t\tbuildConfigurationList = {host_cfg_list_id};",
        "\t\t\tbuildPhases = (",
        f"\t\t\t\t{host_sources_phase_id},",
        f"\t\t\t\t{host_fw_phase_id},",
        f"\t\t\t\t{host_res_phase_id},",
        f"\t\t\t\t{host_embed_phase_id},",
        "\t\t\t);",
        "\t\t\tbuildRules = ();",
        "\t\t\tdependencies = (",
        f"\t\t\t\t{dep_id},",
        "\t\t\t);",
        "\t\t\tname = OPLNetFleetHost;",
        "\t\t\tproductName = OPLNetFleetHost;",
        f"\t\t\tproductReference = {host_prod_id};",
        '\t\t\tproductType = "com.apple.product-type.application";',
        "\t\t};",
        f"\t\t{tunnel_target_id} = {{",
        "\t\t\tisa = PBXNativeTarget;",
        f"\t\t\tbuildConfigurationList = {tunnel_cfg_list_id};",
        "\t\t\tbuildPhases = (",
        f"\t\t\t\t{tunnel_sources_phase_id},",
        f"\t\t\t\t{tunnel_fw_phase_id},",
        f"\t\t\t\t{tunnel_res_phase_id},",
        "\t\t\t);",
        "\t\t\tbuildRules = ();",
        "\t\t\tdependencies = ();",
        "\t\t\tname = OPLNetFleetTunnel;",
        "\t\t\tproductName = OPLNetFleetTunnel;",
        f"\t\t\tproductReference = {tunnel_prod_id};",
        '\t\t\tproductType = "com.apple.product-type.app-extension";',
        "\t\t};",
        "/* End PBXNativeTarget section */",
        "",
        "/* Begin PBXProject section */",
        f"\t\t{project_id} = {{",
        "\t\t\tisa = PBXProject;",
        "\t\t\tattributes = {",
        "\t\t\t\tBuildIndependentTargetsInParallel = 1;",
        "\t\t\t\tLastSwiftUpdateCheck = 1600;",
        "\t\t\t\tLastUpgradeCheck = 1600;",
        "\t\t\t};",
        f"\t\t\tbuildConfigurationList = {proj_cfg_list_id};",
        '\t\t\tcompatibilityVersion = "Xcode 14.0";',
        '\t\t\tdevelopmentRegion = "zh-Hans";',
        "\t\t\thasScannedForEncodings = 0;",
        "\t\t\tknownRegions = (en, \"zh-Hans\", Base);",
        f"\t\t\tmainGroup = {main_group_id};",
        f"\t\t\tproductRefGroup = {prod_group_id};",
        '\t\t\tprojectDirPath = "";',
        '\t\t\tprojectRoot = "";',
        "\t\t\ttargets = (",
        f"\t\t\t\t{host_target_id},",
        f"\t\t\t\t{tunnel_target_id},",
        "\t\t\t);",
        "\t\t};",
        "/* End PBXProject section */",
        "",
        "/* Begin PBXResourcesBuildPhase section */",
        f"\t\t{host_res_phase_id} = {{isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ({host_assets_bf_id}, {host_builtin_bf_id}, {host_web_bf_id}, ); runOnlyForDeploymentPostprocessing = 0; }};",
        f"\t\t{tunnel_res_phase_id} = {{isa = PBXResourcesBuildPhase; buildActionMask = 2147483647; files = ({tunnel_builtin_bf_id}, ); runOnlyForDeploymentPostprocessing = 0; }};",
        "/* End PBXResourcesBuildPhase section */",
        "",
        "/* Begin PBXSourcesBuildPhase section */",
        f"\t\t{host_sources_phase_id} = {{",
        "\t\t\tisa = PBXSourcesBuildPhase;",
        "\t\t\tbuildActionMask = 2147483647;",
        "\t\t\tfiles = (",
        *[f"\t\t\t\t{bf_id}," for bf_id in host_source_bf_ids],
        "\t\t\t);",
        "\t\t\trunOnlyForDeploymentPostprocessing = 0;",
        "\t\t};",
        f"\t\t{tunnel_sources_phase_id} = {{",
        "\t\t\tisa = PBXSourcesBuildPhase;",
        "\t\t\tbuildActionMask = 2147483647;",
        "\t\t\tfiles = (",
        *[f"\t\t\t\t{bf_id}," for bf_id in tunnel_source_bf_ids],
        "\t\t\t);",
        "\t\t\trunOnlyForDeploymentPostprocessing = 0;",
        "\t\t};",
        "/* End PBXSourcesBuildPhase section */",
        "",
        "/* Begin PBXTargetDependency section */",
        f"\t\t{dep_id} = {{isa = PBXTargetDependency; target = {tunnel_target_id}; targetProxy = {proxy_id}; }};",
        "/* End PBXTargetDependency section */",
        "",
        "/* Begin XCBuildConfiguration section */",
    ])

    def emit_proj_cfg(cfg_id: str, name: str, debug: bool) -> None:
        opt = "-Onone" if debug else "-O"
        comp_mode = "singlefile" if debug else "wholemodule"
        active_arch = "YES" if debug else "NO"
        lines.extend([
            f"\t\t{cfg_id} = {{",
            "\t\t\tisa = XCBuildConfiguration;",
            "\t\t\tbuildSettings = {",
            "\t\t\t\tALWAYS_SEARCH_USER_PATHS = NO;",
            "\t\t\t\tCLANG_ENABLE_MODULES = YES;",
            "\t\t\t\tCLANG_ENABLE_OBJC_ARC = YES;",
            "\t\t\t\tCODE_SIGN_STYLE = Automatic;",
            f"\t\t\t\tCURRENT_PROJECT_VERSION = {pbx_str(build_number)};",
            "\t\t\t\tENABLE_USER_SCRIPT_SANDBOXING = NO;",
            "\t\t\t\tIPHONEOS_DEPLOYMENT_TARGET = 16.0;",
            "\t\t\t\tMACOSX_DEPLOYMENT_TARGET = 13.0;",
            f"\t\t\t\tMARKETING_VERSION = {pbx_str(version)};",
            f"\t\t\t\tNETFLEET_BUNDLE_ID_PREFIX = {pbx_str(bundle_prefix)};",
            f"\t\t\t\tONLY_ACTIVE_ARCH = {active_arch};",
            '\t\t\t\tSUPPORTED_PLATFORMS = "iphoneos iphonesimulator macosx";',
            "\t\t\t\tSUPPORTS_MACCATALYST = NO;",
            f"\t\t\t\tSWIFT_COMPILATION_MODE = {comp_mode};",
            f'\t\t\t\tSWIFT_OPTIMIZATION_LEVEL = "{opt}";',
            "\t\t\t\tSWIFT_VERSION = 5.0;",
            '\t\t\t\tTARGETED_DEVICE_FAMILY = "1,2";',
            "\t\t\t};",
            f"\t\t\tname = {name};",
            "\t\t};",
        ])

    def emit_host_cfg(cfg_id: str, name: str) -> None:
        lines.extend([
            f"\t\t{cfg_id} = {{",
            "\t\t\tisa = XCBuildConfiguration;",
            "\t\t\tbuildSettings = {",
            "\t\t\t\tASSETCATALOG_COMPILER_APPICON_NAME = AppIcon;",
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=iphoneos*]" = Config/OPLNetFleetHost.ios.entitlements;',
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=iphonesimulator*]" = Config/OPLNetFleetHost.ios.entitlements;',
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=macosx*]" = Config/OPLNetFleetHost.macos.entitlements;',
            '\t\t\t\t"EXCLUDED_SOURCE_FILE_NAMES[sdk=iphoneos*]" = ("GeneratedCABIAdapter.swift", "NetFleetCoreBridge.swift", "JetsamMemoryMonitor.swift");',
            '\t\t\t\t"EXCLUDED_SOURCE_FILE_NAMES[sdk=macosx*]" = ("GeneratedCABIAdapter.swift", "NetFleetCoreBridge.swift", "JetsamMemoryMonitor.swift");',
            "\t\t\t\tINFOPLIST_FILE = Config/Host-Info.plist;",
            '\t\t\t\tLD_RUNPATH_SEARCH_PATHS = "$(inherited) @executable_path/Frameworks";',
            '\t\t\t\t"LD_RUNPATH_SEARCH_PATHS[sdk=macosx*]" = "$(inherited) @executable_path/../Frameworks";',
            '\t\t\t\t"LIBRARY_SEARCH_PATHS[sdk=iphonesimulator*]" = ("$(inherited)", "$(PROJECT_DIR)/../.build/apple/NetFleetCore.xcframework/ios-arm64_x86_64-simulator");',
            '\t\t\t\t"OTHER_LDFLAGS[sdk=iphonesimulator*]" = ("$(inherited)", "-lNetFleetCore", "-lresolv", "-lc++", "-framework", "Security", "-framework", "SystemConfiguration");',
            '\t\t\t\tPRODUCT_BUNDLE_IDENTIFIER = "$(NETFLEET_BUNDLE_ID_PREFIX)";',
            '\t\t\t\tPRODUCT_NAME = "$(TARGET_NAME)";',
            "\t\t\t\tSDKROOT = auto;",
            "\t\t\t};",
            f"\t\t\tname = {name};",
            "\t\t};",
        ])

    def emit_tunnel_cfg(cfg_id: str, name: str) -> None:
        lines.extend([
            f"\t\t{cfg_id} = {{",
            "\t\t\tisa = XCBuildConfiguration;",
            "\t\t\tbuildSettings = {",
            "\t\t\t\tAPPLICATION_EXTENSION_API_ONLY = YES;",
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=iphoneos*]" = Config/OPLNetFleetTunnel.ios.entitlements;',
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=iphonesimulator*]" = Config/OPLNetFleetTunnel.ios.entitlements;',
            '\t\t\t\t"CODE_SIGN_ENTITLEMENTS[sdk=macosx*]" = Config/OPLNetFleetTunnel.macos.entitlements;',
            "\t\t\t\tINFOPLIST_FILE = Config/Tunnel-Info.plist;",
            '\t\t\t\tLD_RUNPATH_SEARCH_PATHS = "$(inherited) @executable_path/Frameworks @executable_path/../../Frameworks";',
            '\t\t\t\t"LD_RUNPATH_SEARCH_PATHS[sdk=macosx*]" = "$(inherited) @executable_path/../Frameworks @executable_path/../../../../Frameworks";',
            '\t\t\t\tOTHER_LDFLAGS = ("$(inherited)", "-lresolv", "-lc++");',
            '\t\t\t\tPRODUCT_BUNDLE_IDENTIFIER = "$(NETFLEET_BUNDLE_ID_PREFIX).tunnel";',
            '\t\t\t\tPRODUCT_NAME = "$(TARGET_NAME)";',
            "\t\t\t\tSDKROOT = auto;",
            "\t\t\t\tSKIP_INSTALL = YES;",
            "\t\t\t};",
            f"\t\t\tname = {name};",
            "\t\t};",
        ])

    emit_proj_cfg(proj_debug_id, "Debug", debug=True)
    emit_proj_cfg(proj_release_id, "Release", debug=False)
    emit_host_cfg(host_debug_id, "Debug")
    emit_host_cfg(host_release_id, "Release")
    emit_tunnel_cfg(tunnel_debug_id, "Debug")
    emit_tunnel_cfg(tunnel_release_id, "Release")

    lines.extend([
        "/* End XCBuildConfiguration section */",
        "",
        "/* Begin XCConfigurationList section */",
        f"\t\t{proj_cfg_list_id} = {{isa = XCConfigurationList; buildConfigurations = ({proj_debug_id}, {proj_release_id}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};",
        f"\t\t{host_cfg_list_id} = {{isa = XCConfigurationList; buildConfigurations = ({host_debug_id}, {host_release_id}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};",
        f"\t\t{tunnel_cfg_list_id} = {{isa = XCConfigurationList; buildConfigurations = ({tunnel_debug_id}, {tunnel_release_id}, ); defaultConfigurationIsVisible = 0; defaultConfigurationName = Release; }};",
        "/* End XCConfigurationList section */",
        "\t};",
        f"\trootObject = {project_id};",
        "}",
        "",
    ])
    return "\n".join(lines)


def render_shared_scheme() -> str:
    host_id = pbx_id("target:OPLNetFleetHost")
    tunnel_id = pbx_id("target:OPLNetFleetTunnel")
    return f"""<?xml version="1.0" encoding="UTF-8"?>
<Scheme LastUpgradeVersion = "1600" version = "1.7">
   <BuildAction parallelizeBuildables = "YES" buildImplicitDependencies = "YES">
      <BuildActionEntries>
         <BuildActionEntry buildForTesting = "YES" buildForRunning = "YES" buildForProfiling = "YES" buildForArchiving = "YES" buildForAnalyzing = "YES">
            <BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{tunnel_id}" BuildableName = "OPLNetFleetTunnel.appex" BlueprintName = "OPLNetFleetTunnel" ReferencedContainer = "container:OPLNetFleetApple.xcodeproj"/>
         </BuildActionEntry>
         <BuildActionEntry buildForTesting = "YES" buildForRunning = "YES" buildForProfiling = "YES" buildForArchiving = "YES" buildForAnalyzing = "YES">
            <BuildableReference BuildableIdentifier = "primary" BlueprintIdentifier = "{host_id}" BuildableName = "OPLNetFleetHost.app" BlueprintName = "OPLNetFleetHost" ReferencedContainer = "container:OPLNetFleetApple.xcodeproj"/>
         </BuildActionEntry>
      </BuildActionEntries>
   </BuildAction>
   <ArchiveAction buildConfiguration = "Release" revealArchiveInOrganizer = "YES">
   </ArchiveAction>
</Scheme>
"""


def generate_project(repo_root: Path = ROOT, bundle_prefix: str = "com.onepersonlab.netfleet.apple") -> Path:
    version = read_product_version(repo_root)
    build_number = read_build_number(repo_root)
    verify_cabi_alignment(repo_root)
    xcodeproj_dir = repo_root / "apple" / "OPLNetFleetApple.xcodeproj"
    xcodeproj_dir.mkdir(parents=True, exist_ok=True)
    (xcodeproj_dir / "project.pbxproj").write_text(
        render_pbxproj(version=version, build_number=build_number, bundle_prefix=bundle_prefix),
        encoding="utf-8",
    )
    scheme_dir = xcodeproj_dir / "xcshareddata" / "xcschemes"
    scheme_dir.mkdir(parents=True, exist_ok=True)
    (scheme_dir / "OPLNetFleetHost.xcscheme").write_text(render_shared_scheme(), encoding="utf-8")
    (repo_root / "apple" / "Resources" / "builtin").mkdir(parents=True, exist_ok=True)
    (repo_root / "apple" / "Resources" / "web").mkdir(parents=True, exist_ok=True)
    return xcodeproj_dir


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bundle-id-prefix", default="com.onepersonlab.netfleet.apple")
    args = parser.parse_args()
    print(f"[OPLNetFleetApple] generated {generate_project(ROOT, args.bundle_id_prefix)}")

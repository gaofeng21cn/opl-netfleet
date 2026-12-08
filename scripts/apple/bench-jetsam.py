#!/usr/bin/env python3
"""Run 180-node multi-airport (2x Doggy primary + 1x Mojie reserve) + real .mrs 50 MiB Jetsam phys_footprint benchmark."""
from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[2]
XCFW = ROOT / ".build" / "apple" / "NetFleetCore.xcframework"
BUILTIN = ROOT / "apple" / "Resources" / "builtin"
OUT_JSON = ROOT / ".build" / "apple" / "jetsam-benchmark.json"

SWIFT_BENCH = r'''import Darwin
import Foundation
import NetFleetCoreC

func takeString(_ ptr: UnsafeMutablePointer<CChar>?) -> String {
    guard let p = ptr else { return "" }
    defer { NFFreeString(p) }
    return String(cString: p)
}

func parseJSON(_ text: String) -> Any {
    guard let data = text.data(using: .utf8),
          let obj = try? JSONSerialization.jsonObject(with: data)
    else { return [String: Any]() }
    return obj
}

func kernelFootprint() -> (phys: UInt64, rss: UInt64) {
    var info = task_vm_info_data_t()
    var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
    let kr: kern_return_t = withUnsafeMutablePointer(to: &info) { p in
        p.withMemoryRebound(to: integer_t.self, capacity: Int(count)) { ip in
            task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), ip, &count)
        }
    }
    return kr == KERN_SUCCESS ? (UInt64(info.phys_footprint), UInt64(info.resident_size)) : (0, 0)
}

let builtinPath = CommandLine.arguments[1]
let fm = FileManager.default
let appGroup = (NSTemporaryDirectory() as NSString).appendingPathComponent("nf-jetsam-bench-\(UUID().uuidString)")
try fm.createDirectory(atPath: (appGroup as NSString).appendingPathComponent("subscriptions"), withIntermediateDirectories: true)
defer { try? fm.removeItem(atPath: appGroup) }

let phase0 = kernelFootprint()

let regions = ["SG", "JP", "HK", "TW", "US", "KR", "DE", "UK"]
for providerID in ["doggy_a", "doggy_b", "mojie"] {
    var proxies: [[String: Any]] = []
    for idx in 1...60 {
        let reg = regions[(idx - 1) % regions.count]
        proxies.append([
            "name": "\(providerID.uppercased())-\(reg)-\(String(format: "%02d", idx))",
            "type": "ss",
            "server": "127.0.0.1",
            "port": 10000 + idx,
            "cipher": "aes-256-gcm",
            "password": "bench-key-0123456789abcdef"
        ])
    }
    let subData = try JSONSerialization.data(withJSONObject: ["proxies": proxies])
    try subData.write(to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("subscriptions/\(providerID).yaml")))
}

let regionDefs: [String: Any] = [
    "sg": ["display_name": "Singapore", "mode": "auto"],
    "jp": ["display_name": "Japan", "mode": "auto"],
    "hk": ["display_name": "Hong Kong", "mode": "auto"],
    "us": ["display_name": "United States", "mode": "auto"],
    "tw": ["display_name": "Taiwan", "mode": "auto"],
    "kr": ["display_name": "Korea", "mode": "auto"],
    "de": ["display_name": "Germany", "mode": "auto"],
    "uk": ["display_name": "United Kingdom", "mode": "auto"]
]
let regionRules: [[String: String]] = [
    ["region": "sg", "filter": "SG"], ["region": "jp", "filter": "JP"],
    ["region": "hk", "filter": "HK"], ["region": "us", "filter": "US"],
    ["region": "tw", "filter": "TW"], ["region": "kr", "filter": "KR"],
    ["region": "de", "filter": "DE"], ["region": "uk", "filter": "UK"]
]
let pol: [String: Any] = [
    "schema_version": 3,
    "main": ["target": "apple", "enabled": true],
    "policy_source": ["kind": "bundle", "ref": "bundle:base-v2"],
    "recovery_profile": ["ref": "file:Original.json"],
    "checks": ["latency": ["url": "http://127.0.0.1:1/generate_204"]],
    "providers": [
        "doggy_a": ["section": "doggy_a", "enabled": true, "role": "primary", "billing": "subscription"],
        "doggy_b": ["section": "doggy_b", "enabled": true, "role": "primary", "billing": "subscription"],
        "mojie": ["section": "mojie", "enabled": true, "role": "reserve", "billing": "buyout"]
    ],
    "regions": regionDefs,
    "provider_regions": ["doggy_a": regionRules, "doggy_b": regionRules, "mojie": regionRules],
    "egresses": [
        "overseas": ["display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"],
        "openai": ["display_name": "OpenAI", "enabled": true, "display_order": 2, "mode": "automatic", "fallback_egress": "overseas"],
        "claude": ["display_name": "Claude", "enabled": true, "display_order": 3, "mode": "automatic", "fallback_egress": "overseas"],
        "gemini": ["display_name": "Gemini", "enabled": true, "display_order": 4, "mode": "automatic", "fallback_egress": "overseas"],
        "gmail": ["display_name": "Gmail", "enabled": true, "display_order": 5, "mode": "automatic", "fallback_egress": "overseas"],
        "netflix": ["display_name": "Netflix", "enabled": true, "display_order": 6, "mode": "automatic", "fallback_egress": "overseas"],
        "disney": ["display_name": "Disney+", "enabled": true, "display_order": 7, "mode": "automatic", "fallback_egress": "overseas"]
    ]
]
try JSONSerialization.data(withJSONObject: pol).write(to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("policy.json")))

let cfg: [String: Any] = [
    "profile_kind": "mobile_extension",
    "app_group_dir": appGroup,
    "builtin_dir": builtinPath,
    "trusted_ssids": ["OPL-Home-5G", "OPL-Lab-5G"]
]
let cfgStr = String(data: try JSONSerialization.data(withJSONObject: cfg), encoding: .utf8)!
var errPtr: UnsafeMutablePointer<CChar>?
let handle = cfgStr.withCString { NFEngineCreate($0, &errPtr) }
if handle <= 0 { fputs("NFEngineCreate failed: \(takeString(errPtr))\n", stderr); exit(2) }

var manPtr: UnsafeMutablePointer<CChar>?
if NFEngineStart(handle, &manPtr, &errPtr) != 0 {
    fputs("NFEngineStart failed: \(takeString(errPtr))\n", stderr); exit(3)
}
_ = takeString(manPtr)

let rulesetsStaged = (try? fm.contentsOfDirectory(atPath: (appGroup as NSString).appendingPathComponent("rulesets")).filter { $0.hasSuffix(".mrs") }.count) ?? 0
let phase1 = kernelFootprint()
let metrics1 = parseJSON(takeString(NFEngineMetrics(handle)))

var peakPhys = phase1.phys
let egressIDs = ["openai", "claude", "gemini", "netflix", "overseas"]
let regIDs = ["sg", "jp", "us", "hk", "tw"]

// Run full 180-node ProbeAndSelect + 50 rounds of API & network transition churn
var routesPtr: UnsafeMutablePointer<CChar>?
_ = "".withCString { t in NFEngineProbeAndSelect(handle, t, &routesPtr, &errPtr) }
_ = takeString(routesPtr)
_ = takeString(errPtr)

for i in 0..<50 {
    var respPtr: UnsafeMutablePointer<CChar>?
    var respLen: Int32 = 0
    _ = "GET".withCString { m in "/v1/status".withCString { p in NFEngineDispatchAPI(handle, m, p, nil, 0, &respPtr, &respLen) } }
    _ = takeString(respPtr)

    if i % 10 == 0 {
        let eg = egressIDs[(i / 10) % egressIDs.count]
        let rg = regIDs[(i / 10) % regIDs.count]
        let body = Data("{\"region\":\"\(rg)\",\"reconnect\":true}".utf8)
        _ = body.withUnsafeBytes { raw in
            "POST".withCString { m in
                "/v1/egresses/\(eg)/select".withCString { p in
                    NFEngineDispatchAPI(handle, m, p, raw.baseAddress, Int32(body.count), &respPtr, &respLen)
                }
            }
        }
        _ = takeString(respPtr)
        _ = "cellular".withCString { nt in "".withCString { ss in takeString(NFEngineNetworkChanged(handle, nt, ss)) } }
        // Mutate policy every 20th iteration to force genuine Mihomo .mrs + 180-node hot-reload!
        if i % 20 == 0 {
            var mutPol = pol
            var mutEgresses = pol["egresses"] as! [String: [String: Any]]
            var oa = mutEgresses["openai"]!
            oa["mode"] = (i == 20) ? "manual" : "automatic"
            if i == 20 { oa["manual_region"] = "jp" }
            mutEgresses["openai"] = oa
            mutPol["egresses"] = mutEgresses
            try JSONSerialization.data(withJSONObject: mutPol).write(to: URL(fileURLWithPath: (appGroup as NSString).appendingPathComponent("policy.json")))
        }
        _ = NFEngineStart(handle, &manPtr, &errPtr)
        _ = takeString(manPtr)
        _ = takeString(errPtr)
    }
    let cur = kernelFootprint().phys
    if cur > peakPhys { peakPhys = cur }
}
let phase2 = kernelFootprint()
if phase2.phys > peakPhys { peakPhys = phase2.phys }
let metrics2 = parseJSON(takeString(NFEngineMetrics(handle)))

let compactStats = parseJSON(takeString(NFEngineMemoryWarning(handle)))
let phase3 = kernelFootprint()
let metrics3 = parseJSON(takeString(NFEngineMetrics(handle)))

_ = NFEngineClose(handle)
let phase4 = kernelFootprint()

let summary: [String: Any] = [
    "nodes_loaded": 180,
    "providers": ["doggy_a", "doggy_b", "mojie"],
    "referenced_mrs_rulesets_loaded": rulesetsStaged,
    "jetsam_hard_limit_mib": 50.0,
    "jetsam_warning_threshold_mib": 38.0,
    "jetsam_critical_threshold_mib": 44.0,
    "cold_phys_mib": Double(phase0.phys) / 1048576.0,
    "started_phys_mib": Double(phase1.phys) / 1048576.0,
    "churn_50x_phys_mib": Double(phase2.phys) / 1048576.0,
    "peak_phys_mib": Double(peakPhys) / 1048576.0,
    "post_compaction_phys_mib": Double(phase3.phys) / 1048576.0,
    "post_close_phys_mib": Double(phase4.phys) / 1048576.0,
    "metrics_started": metrics1,
    "metrics_churn": metrics2,
    "metrics_compacted": metrics3,
    "compaction_stats": compactStats
]
let outData = try JSONSerialization.data(withJSONObject: summary, options: [.sortedKeys])
print(String(data: outData, encoding: .utf8)!)
'''


def main() -> int:
    env = dict(os.environ)
    if Path("/Applications/Xcode.app/Contents/Developer").is_dir() and not env.get("DEVELOPER_DIR"):
        env["DEVELOPER_DIR"] = "/Applications/Xcode.app/Contents/Developer"

    if not (BUILTIN / "rulesets.lock.json").is_file():
        subprocess.run([sys.executable, str(ROOT / "scripts" / "macos" / "builtin-assets.py"), "--output", str(BUILTIN)], cwd=ROOT, env=env, check=True)

    mac_slice = XCFW / "macos-arm64"
    swiftc = subprocess.check_output(["xcrun", "--sdk", "macosx", "--find", "swiftc"], env=env, text=True).strip()
    sdk_path = subprocess.check_output(["xcrun", "--sdk", "macosx", "--show-sdk-path"], env=env, text=True).strip()

    with tempfile.TemporaryDirectory(prefix="nf-jetsam-bench-") as tmp:
        tmp_dir = Path(tmp)
        src = tmp_dir / "bench.swift"
        bin_path = tmp_dir / "bench"
        src.write_text(SWIFT_BENCH, encoding="utf-8")
        subprocess.run([
            swiftc, "-O", "-sdk", sdk_path, "-target", "arm64-apple-macos13.0",
            "-I", str(mac_slice / "Headers"),
            str(src), str(mac_slice / "libNetFleetCore.a"),
            "-framework", "CoreFoundation", "-framework", "Foundation",
            "-framework", "Security", "-framework", "SystemConfiguration",
            "-lresolv", "-lc++", "-o", str(bin_path),
        ], env=env, check=True)
        res = subprocess.run([str(bin_path), str(BUILTIN)], env=env, text=True, capture_output=True)
        if res.returncode != 0:
            sys.stderr.write(res.stderr)
            raise RuntimeError(f"bench exited with {res.returncode}: {res.stderr}")
        report = json.loads(res.stdout.strip().splitlines()[-1])

    OUT_JSON.parent.mkdir(parents=True, exist_ok=True)
    OUT_JSON.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, indent=2))
    if report["peak_phys_mib"] >= 50.0:
        raise RuntimeError(f"Jetsam 50 MiB limit exceeded: peak_phys_mib={report['peak_phys_mib']:.2f}")
    return 0


if __name__ == "__main__":
    sys.exit(main())

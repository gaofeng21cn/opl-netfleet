import Foundation
import os.log

public struct EngineRuntimeMetrics: Codable, Sendable {
    public var heapInuseBytes: UInt64
    public var heapAllocBytes: UInt64
    public var sysBytes: UInt64
    public var goroutines: Int

    enum CodingKeys: String, CodingKey {
        case heapInuseBytes = "heap_inuse_bytes"
        case heapAllocBytes = "heap_alloc_bytes"
        case sysBytes = "sys_bytes"
        case goroutines = "num_goroutine"
    }

    public init(
        heapInuseBytes: UInt64 = 0,
        heapAllocBytes: UInt64 = 0,
        sysBytes: UInt64 = 0,
        goroutines: Int = 0
    ) {
        self.heapInuseBytes = heapInuseBytes
        self.heapAllocBytes = heapAllocBytes
        self.sysBytes = sysBytes
        self.goroutines = goroutines
    }
}

public final class NetFleetCoreBridge: @unchecked Sendable {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple.tunnel", category: "CoreBridge")

    private let queue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.corebridge", qos: .userInitiated)
    private var handle: Int64 = 0

    public init() {}

    deinit { close() }

    public static func stageBuiltinResourcesIfNeeded(
        appGroup: AppGroupPaths,
        bundle: Bundle = .main
    ) throws -> URL? {
        try appGroup.ensureDirectoryLayout()
        let fm = FileManager.default
        let builtinRoot = bundle.resourceURL?.appendingPathComponent("builtin", isDirectory: true)

        if let builtinRoot, fm.fileExists(atPath: builtinRoot.path) {
            let srcLock = builtinRoot.appendingPathComponent("rulesets.lock.json")
            let dstLock = appGroup.rulesetsLockURL
            let needsSync: Bool = {
                guard fm.fileExists(atPath: srcLock.path) else { return true }
                guard fm.fileExists(atPath: dstLock.path),
                      let a = try? Data(contentsOf: srcLock),
                      let b = try? Data(contentsOf: dstLock)
                else { return true }
                return a != b
            }()

            if needsSync {
                for item in ["policy-sources", "rulesets.lock.json", "probes.v1.json", "direct-cdn.v1.json"] {
                    let src = builtinRoot.appendingPathComponent(item)
                    let dst = appGroup.rootURL.appendingPathComponent(item)
                    guard fm.fileExists(atPath: src.path) else { continue }
                    if fm.fileExists(atPath: dst.path) { try fm.removeItem(at: dst) }
                    try fm.copyItem(at: src, to: dst)
                    AppGroupPaths.applyBackgroundReadableProtection(at: dst)
                }
            }
        }

        if !fm.fileExists(atPath: appGroup.policyURL.path) {
            try writeBootstrapPolicyIfMissing(to: appGroup)
        }
        return builtinRoot
    }

    private static func writeBootstrapPolicyIfMissing(to appGroup: AppGroupPaths) throws {
        let fm = FileManager.default
        let baseBundlePath = appGroup.policySourcesDir.appendingPathComponent("base-v2.json")
        if !fm.fileExists(atPath: baseBundlePath.path) {
            let minimalBase: [String: Any] = [
                "id": "base-v2",
                "bundle_version": 2,
                "rule-providers": [String: Any](),
                "services": [Any](),
            ]
            let baseData = try JSONSerialization.data(withJSONObject: minimalBase, options: [.prettyPrinted, .sortedKeys])
            try AppGroupPaths.writeAtomically(baseData, to: baseBundlePath)
        }

        let bootstrapSub = appGroup.subscriptionsDir.appendingPathComponent("bootstrap.yaml")
        if !fm.fileExists(atPath: bootstrapSub.path) {
            let minimalSub = "proxies:\n  - { name: Bootstrap-Direct, type: http, server: 127.0.0.1, port: 8080 }\n"
            try AppGroupPaths.writeAtomically(Data(minimalSub.utf8), to: bootstrapSub)
        }

        let bootstrapPolicy: [String: Any] = [
            "schema_version": 3,
            "main": ["target": "apple", "enabled": true],
            "policy_source": ["kind": "bundle", "ref": "bundle:base-v2"],
            "recovery_profile": ["ref": "file:Original.json"],
            "checks": ["latency": ["url": "https://www.gstatic.com/generate_204"]],
            "providers": [
                "bootstrap": ["section": "bootstrap", "enabled": true, "role": "primary", "billing": "subscription"],
            ],
            "regions": ["sg": ["display_name": "Singapore", "mode": "auto"]],
            "provider_regions": ["bootstrap": [["region": "sg", "filter": ".*"]]],
            "egresses": [
                "overseas": ["display_name": "海外加速", "enabled": true, "display_order": 1, "mode": "automatic"],
            ],
        ]
        let data = try JSONSerialization.data(withJSONObject: bootstrapPolicy, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(data, to: appGroup.policyURL)
    }

    @discardableResult
    public func start(
        appGroup: AppGroupPaths,
        builtinDir: URL?,
        trustedSSIDs: [String],
        tunFD: Int32? = nil,
        stack: String = "gvisor",
        mtu: Int = 1500,
        dnsHijack: [String] = ["any:53", "tcp://any:53"],
        simulatorMixedPort: Int = 0
    ) throws -> String {
        try queue.sync {
            if handle > 0 {
                _ = NetFleetCABI.closeEngine(handle: handle)
                handle = 0
            }
            let resolvedMixedPort = simulatorMixedPort > 0
                ? simulatorMixedPort
                : MacEngineConvergenceManager.effectiveDesktopMixedPort(from: appGroup)
            var cfg: [String: Any] = [
                "profile_kind": NetFleetAppleConstants.runtimeProfileKind,
                "app_group_dir": appGroup.rootURL.path,
                "trusted_ssids": trustedSSIDs,
            ]
            if resolvedMixedPort > 0 {
                cfg["mixed_port"] = resolvedMixedPort
                if simulatorMixedPort > 0 {
                    cfg["allow_simulator_mixed_port"] = true
                }
            }
            if let builtinDir, FileManager.default.fileExists(atPath: builtinDir.path) {
                cfg["builtin_dir"] = builtinDir.path
            }
            let cfgData = try JSONSerialization.data(withJSONObject: cfg)
            let created = try NetFleetCABI.createEngine(configJSON: String(decoding: cfgData, as: UTF8.self))
            do {
                if let tunFD, tunFD >= 0 {
                    let tunOpts: [String: Any] = [
                        "enable": true,
                        "file_descriptor": Int(tunFD),
                        "stack": stack,
                        "mtu": mtu,
                        "dns_hijack": dnsHijack,
                    ]
                    let tunData = try JSONSerialization.data(withJSONObject: tunOpts)
                    try NetFleetCABI.configureTUN(handle: created, tunJSON: String(decoding: tunData, as: UTF8.self))
                }
                let manifest = try NetFleetCABI.startOrReconcileEngine(handle: created)
                self.handle = created
                Self.logger.info("NetFleetCore engine started (handle=\(created), profile=\(NetFleetAppleConstants.runtimeProfileKind), mixedPort=\(resolvedMixedPort), tunFD=\(tunFD ?? -1))")
                return manifest
            } catch {
                _ = NetFleetCABI.closeEngine(handle: created)
                throw error
            }
        }
    }

    public func attachUTun(
        fileDescriptor: Int32? = nil,
        stack: String = "gvisor",
        mtu: Int = 1500,
        dnsHijack: [String] = ["any:53", "tcp://any:53"]
    ) throws {
        try queue.sync {
            guard handle > 0 else { return }
            let fd = fileDescriptor ?? NetFleetCABI.discoverUtunFD()
            guard fd >= 0 else {
                throw NSError(
                    domain: "NetFleetCoreC",
                    code: -4,
                    userInfo: [NSLocalizedDescriptionKey: "no active utun or packetFlow file descriptor available"]
                )
            }
            let opts: [String: Any] = [
                "enable": true,
                "file_descriptor": Int(fd),
                "stack": stack,
                "mtu": mtu,
                "dns_hijack": dnsHijack,
            ]
            let data = try JSONSerialization.data(withJSONObject: opts)
            try NetFleetCABI.configureTUN(handle: handle, tunJSON: String(decoding: data, as: UTF8.self))
        }
    }

    public func detachUTun() {
        queue.sync {
            guard handle > 0 else { return }
            try? NetFleetCABI.configureTUN(handle: handle, tunJSON: "{\"enable\":false}")
        }
    }

    @discardableResult
    public func reconcile() throws -> String {
        try queue.sync {
            guard handle > 0 else { throw AppGroupIPCError.tunnelNotConnected }
            return try NetFleetCABI.startOrReconcileEngine(handle: handle)
        }
    }

    @discardableResult
    public func probeAndSelect(targetEgress: String = "") throws -> String {
        try queue.sync {
            guard handle > 0 else { throw AppGroupIPCError.tunnelNotConnected }
            return try NetFleetCABI.probeAndSelect(handle: handle, targetEgress: targetEgress)
        }
    }

    @discardableResult
    public func notifyNetworkChanged(networkType: String, ssid: String) -> String {
        queue.sync {
            guard handle > 0 else { return "{}" }
            return NetFleetCABI.networkChanged(handle: handle, networkType: networkType, ssid: ssid)
        }
    }

    public func dispatchAPI(method: String, path: String, body: Data? = nil) -> (statusCode: Int, payload: Data) {
        queue.sync {
            guard handle > 0 else {
                return (503, Data("{\"error\":\"engine_not_running\"}".utf8))
            }
            return NetFleetCABI.dispatchAPI(handle: handle, method: method, path: path, body: body)
        }
    }

    @discardableResult
    public func memoryWarning() -> String {
        queue.sync {
            guard handle > 0 else { return "{}" }
            return NetFleetCABI.memoryWarning(handle: handle)
        }
    }

    public func runtimeMetrics() -> EngineRuntimeMetrics {
        queue.sync {
            guard handle > 0 else { return EngineRuntimeMetrics() }
            let raw = NetFleetCABI.metricsJSON(handle: handle)
            guard let data = raw.data(using: .utf8),
                  let parsed = try? JSONDecoder().decode(EngineRuntimeMetrics.self, from: data)
            else { return EngineRuntimeMetrics() }
            return parsed
        }
    }

    public func close() {
        queue.sync {
            guard handle > 0 else { return }
            _ = NetFleetCABI.closeEngine(handle: handle)
            handle = 0
        }
    }
}

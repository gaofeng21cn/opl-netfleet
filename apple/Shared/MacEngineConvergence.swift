import Darwin
import Foundation

public extension NetFleetAppleConstants {
    static let urlScheme = "opl-netfleet"
    static let defaultCloudConsoleOrigin = ""
}

public extension AppGroupPaths {
    var eventsLedgerURL: URL { rootURL.appendingPathComponent("events.json", isDirectory: false) }
    var mobileBundleReceiptURL: URL { rootURL.appendingPathComponent("mobile-bundle.json", isDirectory: false) }
    var macConvergenceConfigURL: URL { rootURL.appendingPathComponent("mac-convergence.json", isDirectory: false) }
    var subscriptionsStateURL: URL { subscriptionsDir.appendingPathComponent("subscriptions.json", isDirectory: false) }
    var siteSyncDir: URL { rootURL.appendingPathComponent("site-sync", isDirectory: true) }
    var siteSyncConfigURL: URL { siteSyncDir.appendingPathComponent("config.json", isDirectory: false) }
    var siteSyncAppliedURL: URL { siteSyncDir.appendingPathComponent("applied.json", isDirectory: false) }
    var siteSyncDeviceIDURL: URL { siteSyncDir.appendingPathComponent("device-id", isDirectory: false) }
    var siteSyncRuntimeDir: URL { siteSyncDir.appendingPathComponent("runtime", isDirectory: true) }
    var siteSyncReceiptURL: URL { siteSyncRuntimeDir.appendingPathComponent("receipt.json", isDirectory: false) }
}

public enum MacEngineBackendMode: String, Codable, CaseIterable, Identifiable, Sendable {
    case networkExtension = "network_extension"
    case legacyHelperDaemon = "legacy_helper_daemon"

    public var id: String { rawValue }

    public var displayTitle: String {
        switch self {
        case .networkExtension:
            return "单进程 NetworkExtension 架构（推荐 · 与 iOS 同构）"
        case .legacyHelperDaemon:
            return "传统 Helper 守护进程模式（Legacy LaunchAgent 兼容）"
        }
    }

    public var summaryText: String {
        switch self {
        case .networkExtension:
            return "由系统 NEPacketTunnelProvider 托管单进程 Go + Embedded Mihomo，支持按需 Wi-Fi 旁路、零端口 IPC 与可选本地 Mixed-Port 代理。"
        case .legacyHelperDaemon:
            return "停用当前 App 的 NetworkExtension 隧道接管，交回桌面独立守护进程（OPL/data/opl-netfleet，兼容旧版 OPL NetFleet）运行，避免双 TUN 冲突。"
        }
    }
}

public struct MacConvergenceConfig: Codable, Equatable, Sendable {
    public var backendMode: MacEngineBackendMode
    public var enableLocalMixedPortProxy: Bool
    public var mixedPort: Int
    public var migratedAtUnixMs: Int64?
    public var lastMigratedSourcePath: String?

    public init(
        backendMode: MacEngineBackendMode = .networkExtension,
        enableLocalMixedPortProxy: Bool = true,
        mixedPort: Int = 7890,
        migratedAtUnixMs: Int64? = nil,
        lastMigratedSourcePath: String? = nil
    ) {
        self.backendMode = backendMode
        self.enableLocalMixedPortProxy = enableLocalMixedPortProxy
        self.mixedPort = max(1024, min(65535, mixedPort))
        self.migratedAtUnixMs = migratedAtUnixMs
        self.lastMigratedSourcePath = lastMigratedSourcePath
    }
}

public struct MacLegacyRuntimeInspection: Equatable, Sendable {
    public var legacyDirectoryPath: String
    public var directoryExists: Bool
    public var hasLegacyPolicy: Bool
    public var legacySubscriptionFiles: [String]
    public var hasLegacyCloudBinding: Bool
    public var activeDaemonPID: Int32?
    public var hasSocketFile: Bool
    public var hasDesktopLockFile: Bool

    public init(
        legacyDirectoryPath: String = "",
        directoryExists: Bool = false,
        hasLegacyPolicy: Bool = false,
        legacySubscriptionFiles: [String] = [],
        hasLegacyCloudBinding: Bool = false,
        activeDaemonPID: Int32? = nil,
        hasSocketFile: Bool = false,
        hasDesktopLockFile: Bool = false
    ) {
        self.legacyDirectoryPath = legacyDirectoryPath
        self.directoryExists = directoryExists
        self.hasLegacyPolicy = hasLegacyPolicy
        self.legacySubscriptionFiles = legacySubscriptionFiles
        self.hasLegacyCloudBinding = hasLegacyCloudBinding
        self.activeDaemonPID = activeDaemonPID
        self.hasSocketFile = hasSocketFile
        self.hasDesktopLockFile = hasDesktopLockFile
    }

    public var isLegacyDaemonLikelyRunning: Bool {
        if let pid = activeDaemonPID, pid > 0 {
            return true
        }
        return false
    }

    public var hasMigratableArtifacts: Bool {
        hasLegacyPolicy || !legacySubscriptionFiles.isEmpty || hasLegacyCloudBinding
    }
}

public struct MacMigrationSummary: Equatable, Sendable {
    public var copiedPolicy: Bool
    public var copiedSubscriptionCount: Int
    public var copiedCloudBinding: Bool
    public var sourceDirectoryPath: String

    public init(
        copiedPolicy: Bool,
        copiedSubscriptionCount: Int,
        copiedCloudBinding: Bool,
        sourceDirectoryPath: String
    ) {
        self.copiedPolicy = copiedPolicy
        self.copiedSubscriptionCount = copiedSubscriptionCount
        self.copiedCloudBinding = copiedCloudBinding
        self.sourceDirectoryPath = sourceDirectoryPath
    }
}

public enum MacEngineConvergenceManager {
    public static func loadConfig(from paths: AppGroupPaths) -> MacConvergenceConfig {
        guard FileManager.default.fileExists(atPath: paths.macConvergenceConfigURL.path),
              let data = try? AppGroupPaths.readCoordinated(from: paths.macConvergenceConfigURL),
              let decoded = try? JSONDecoder().decode(MacConvergenceConfig.self, from: data)
        else {
            return MacConvergenceConfig()
        }
        return decoded
    }

    public static func saveConfig(_ config: MacConvergenceConfig, to paths: AppGroupPaths) throws {
        var normalized = config
        normalized.mixedPort = max(1024, min(65535, config.mixedPort))
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try encoder.encode(normalized)
        try AppGroupPaths.writeAtomically(data, to: paths.macConvergenceConfigURL)
    }

    public static func effectiveDesktopMixedPort(from paths: AppGroupPaths) -> Int {
        #if os(macOS)
        let cfg = loadConfig(from: paths)
        guard cfg.backendMode == .networkExtension, cfg.enableLocalMixedPortProxy else {
            return 0
        }
        return max(1024, min(65535, cfg.mixedPort))
        #else
        return 0
        #endif
    }

    public static func candidateDesktopSupportDirectoryURLs(
        userHome: String? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> [URL] {
        let resolvedHome: String
        if let explicitHome = userHome, !explicitHome.isEmpty {
            resolvedHome = explicitHome
        } else if let pw = getpwuid(getuid()), let dirPtr = pw.pointee.pw_dir {
            resolvedHome = String(cString: dirPtr)
        } else {
            resolvedHome = NSHomeDirectory()
        }
        let homeURL = URL(fileURLWithPath: resolvedHome, isDirectory: true)
        var urls: [URL] = []
        if let explicit = environment["NETFLEET_STATE_DIR"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !explicit.isEmpty {
            urls.append(URL(fileURLWithPath: (explicit as NSString).expandingTildeInPath, isDirectory: true))
        }
        if let oplData = environment["OPL_DATA_HOME"]?.trimmingCharacters(in: .whitespacesAndNewlines),
           !oplData.isEmpty {
            urls.append(
                URL(fileURLWithPath: (oplData as NSString).expandingTildeInPath, isDirectory: true)
                    .appendingPathComponent("opl-netfleet", isDirectory: true)
            )
        } else if let oplHome = environment["OPL_HOME"]?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !oplHome.isEmpty {
            urls.append(
                URL(fileURLWithPath: (oplHome as NSString).expandingTildeInPath, isDirectory: true)
                    .appendingPathComponent("data", isDirectory: true)
                    .appendingPathComponent("opl-netfleet", isDirectory: true)
            )
        }
        let appSupport = homeURL
            .appendingPathComponent("Library", isDirectory: true)
            .appendingPathComponent("Application Support", isDirectory: true)
        urls.append(
            appSupport
                .appendingPathComponent("OPL", isDirectory: true)
                .appendingPathComponent("data", isDirectory: true)
                .appendingPathComponent("opl-netfleet", isDirectory: true)
        )
        urls.append(appSupport.appendingPathComponent("OPL NetFleet", isDirectory: true))
        return urls
    }

    public static func defaultLegacySupportDirectoryURL(
        userHome: String? = nil,
        environment: [String: String] = ProcessInfo.processInfo.environment
    ) -> URL {
        let candidates = candidateDesktopSupportDirectoryURLs(userHome: userHome, environment: environment)
        let fm = FileManager.default
        for url in candidates {
            var isDir: ObjCBool = false
            if fm.fileExists(atPath: url.path, isDirectory: &isDir), isDir.boolValue {
                return url
            }
        }
        return candidates.first ?? URL(fileURLWithPath: NSHomeDirectory(), isDirectory: true)
    }

    public static func inspectLegacyDesktopState(customDirectoryURL: URL? = nil) -> MacLegacyRuntimeInspection {
        let dir = customDirectoryURL ?? defaultLegacySupportDirectoryURL()
        let fm = FileManager.default
        var isDir: ObjCBool = false
        guard fm.fileExists(atPath: dir.path, isDirectory: &isDir), isDir.boolValue else {
            return MacLegacyRuntimeInspection(legacyDirectoryPath: dir.path, directoryExists: false)
        }

        let hasPolicy = fm.fileExists(atPath: dir.appendingPathComponent("policy.json").path)
        let subsDir = dir.appendingPathComponent("subscriptions", isDirectory: true)
        var yamlFiles: [String] = []
        if let entries = try? fm.contentsOfDirectory(atPath: subsDir.path) {
            yamlFiles = entries.filter { $0.lowercased().hasSuffix(".yaml") && $0 != "bootstrap.yaml" }.sorted()
        }
        let hasCloud = fm.fileExists(
            atPath: dir.appendingPathComponent("site-sync", isDirectory: true)
                .appendingPathComponent("config.json").path
        )

        var activePID: Int32?
        for pidFile in ["runtime.pid", "netfleetd.pid", "mihomo.pid"] {
            let pidURL = dir.appendingPathComponent(pidFile)
            if let text = try? String(contentsOf: pidURL, encoding: .utf8) {
                let clean = text.trimmingCharacters(in: .whitespacesAndNewlines)
                if let parsed = Int32(clean), parsed > 1 {
                    if Darwin.kill(parsed, 0) == 0 || errno == EPERM {
                        activePID = parsed
                        break
                    }
                }
            }
        }

        let hasSock = fm.fileExists(atPath: dir.appendingPathComponent("netfleetd.sock").path)
        let hasLock = fm.fileExists(atPath: dir.appendingPathComponent("desktop.lock").path)

        return MacLegacyRuntimeInspection(
            legacyDirectoryPath: dir.path,
            directoryExists: true,
            hasLegacyPolicy: hasPolicy,
            legacySubscriptionFiles: yamlFiles,
            hasLegacyCloudBinding: hasCloud,
            activeDaemonPID: activePID,
            hasSocketFile: hasSock,
            hasDesktopLockFile: hasLock
        )
    }

    public static func migrateLegacyStateToAppGroup(
        from customLegacyURL: URL? = nil,
        to appGroup: AppGroupPaths
    ) throws -> MacMigrationSummary {
        try appGroup.ensureDirectoryLayout()
        let srcRoot = customLegacyURL ?? defaultLegacySupportDirectoryURL()
        let fm = FileManager.default

        var copiedPolicy = false
        let srcPolicy = srcRoot.appendingPathComponent("policy.json")
        if fm.fileExists(atPath: srcPolicy.path),
           let rawPolicy = try? Data(contentsOf: srcPolicy),
           var obj = (try? JSONSerialization.jsonObject(with: rawPolicy)) as? [String: Any] {
            var mainMap = (obj["main"] as? [String: Any]) ?? [:]
            mainMap["target"] = "apple"
            mainMap["enabled"] = true
            obj["main"] = mainMap
            let rewritten = try JSONSerialization.data(withJSONObject: obj, options: [.prettyPrinted, .sortedKeys])
            try AppGroupPaths.writeAtomically(rewritten, to: appGroup.policyURL)
            copiedPolicy = true
        }

        var copiedSubs = 0
        let srcSubsDir = srcRoot.appendingPathComponent("subscriptions", isDirectory: true)
        if let entries = try? fm.contentsOfDirectory(at: srcSubsDir, includingPropertiesForKeys: nil) {
            for entry in entries where entry.pathExtension.lowercased() == "yaml" {
                if let raw = try? Data(contentsOf: entry) {
                    let dst = appGroup.subscriptionsDir.appendingPathComponent(entry.lastPathComponent)
                    try AppGroupPaths.writeAtomically(raw, to: dst)
                    copiedSubs += 1
                }
            }
            let srcMeta = srcSubsDir.appendingPathComponent("subscriptions.json")
            if fm.fileExists(atPath: srcMeta.path),
               let rawMeta = try? Data(contentsOf: srcMeta),
               var metaObj = (try? JSONSerialization.jsonObject(with: rawMeta)) as? [String: Any],
               var sources = metaObj["sources"] as? [[String: Any]] {
                for idx in sources.indices {
                    let sec = (sources[idx]["section"] as? String)
                        ?? (sources[idx]["id"] as? String)
                        ?? "default"
                    let newCacheURL = appGroup.subscriptionsDir.appendingPathComponent("\(sec).yaml")
                    sources[idx]["cache_path"] = newCacheURL.path
                }
                metaObj["sources"] = sources
                let rewrittenMeta = try JSONSerialization.data(withJSONObject: metaObj, options: [.prettyPrinted, .sortedKeys])
                try AppGroupPaths.writeAtomically(rewrittenMeta, to: appGroup.subscriptionsStateURL)
            }
        }

        var copiedCloud = false
        let srcCloud = srcRoot.appendingPathComponent("site-sync", isDirectory: true)
            .appendingPathComponent("config.json")
        if fm.fileExists(atPath: srcCloud.path), let rawCloud = try? Data(contentsOf: srcCloud) {
            try AppGroupPaths.writeAtomically(rawCloud, to: appGroup.siteSyncConfigURL)
            copiedCloud = true
        }

        var cfg = loadConfig(from: appGroup)
        cfg.migratedAtUnixMs = Int64(Date().timeIntervalSince1970 * 1000.0)
        cfg.lastMigratedSourcePath = srcRoot.path
        try saveConfig(cfg, to: appGroup)

        return MacMigrationSummary(
            copiedPolicy: copiedPolicy,
            copiedSubscriptionCount: copiedSubs,
            copiedCloudBinding: copiedCloud,
            sourceDirectoryPath: srcRoot.path
        )
    }
}

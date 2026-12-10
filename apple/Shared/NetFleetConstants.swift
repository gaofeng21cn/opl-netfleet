import Foundation
import os.log

public enum NetFleetAppleConstants {
    public static let defaultHostBundleIdentifier = "com.onepersonlab.netfleet.apple"
    public static let tunnelBundleSuffix = ".tunnel"
    public static let appGroupIdentifier = "group.com.onepersonlab.netfleet"
    public static let ipcProtocolSchema = "opl-netfleet-apple-ipc.v1"

    public static let darwinPolicyChangedNotification = "com.onepersonlab.netfleet.apple.policyDidChange"
    public static let darwinTelemetryUpdatedNotification = "com.onepersonlab.netfleet.apple.telemetryDidUpdate"

    public static let iOSJetsamHardLimitBytes: UInt64 = 50 * 1024 * 1024
    public static let iOSJetsamWarningThresholdBytes: UInt64 = 38 * 1024 * 1024
    public static let iOSJetsamCriticalThresholdBytes: UInt64 = 44 * 1024 * 1024
    public static let macOSExtensionBudgetBytes: UInt64 = 512 * 1024 * 1024

    public static var runtimeProfileKind: String {
        #if os(iOS)
        return "mobile_extension"
        #else
        return "desktop"
        #endif
    }

    public static var activeMemoryHardLimitBytes: UInt64 {
        #if os(iOS)
        return iOSJetsamHardLimitBytes
        #else
        return macOSExtensionBudgetBytes
        #endif
    }

    public static func resolvedTunnelBundleIdentifier(from bundle: Bundle = .main) -> String {
        let current = bundle.bundleIdentifier ?? defaultHostBundleIdentifier
        if current.hasSuffix(tunnelBundleSuffix) {
            return current
        }
        return current + tunnelBundleSuffix
    }
}

public struct AppGroupPaths: Sendable {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple", category: "AppGroupPaths")

    public let rootURL: URL
    public let isFallbackContainer: Bool

    public var policyURL: URL { rootURL.appendingPathComponent("policy.json", isDirectory: false) }
    public var onDemandConfigURL: URL { rootURL.appendingPathComponent("on-demand.json", isDirectory: false) }
    public var rulesetsLockURL: URL { rootURL.appendingPathComponent("rulesets.lock.json", isDirectory: false) }
    public var probesConfigURL: URL { rootURL.appendingPathComponent("probes.v1.json", isDirectory: false) }
    public var directCDNConfigURL: URL { rootURL.appendingPathComponent("direct-cdn.v1.json", isDirectory: false) }

    public var policySourcesDir: URL { rootURL.appendingPathComponent("policy-sources", isDirectory: true) }
    public var subscriptionsDir: URL { rootURL.appendingPathComponent("subscriptions", isDirectory: true) }
    public var providersDir: URL { rootURL.appendingPathComponent("providers", isDirectory: true) }
    public var rulesetsDir: URL { rootURL.appendingPathComponent("rulesets", isDirectory: true) }
    public var telemetryDir: URL { rootURL.appendingPathComponent("telemetry", isDirectory: true) }

    public var latestStatusSnapshotURL: URL {
        telemetryDir.appendingPathComponent("latest-status.json", isDirectory: false)
    }

    public var jetsamLedgerURL: URL {
        telemetryDir.appendingPathComponent("jetsam-ledger.json", isDirectory: false)
    }

    public var lastTunnelErrorURL: URL {
        telemetryDir.appendingPathComponent("last-tunnel-error.json", isDirectory: false)
    }

    public init(groupIdentifier: String = NetFleetAppleConstants.appGroupIdentifier, customRootURL: URL? = nil) {
        if let customRootURL {
            self.rootURL = customRootURL
            self.isFallbackContainer = false
            return
        }
        if let container = FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: groupIdentifier) {
            self.rootURL = container.appendingPathComponent("NetFleet", isDirectory: true)
            self.isFallbackContainer = false
        } else {
            let base = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first
                ?? URL(fileURLWithPath: NSTemporaryDirectory(), isDirectory: true)
            self.rootURL = base.appendingPathComponent("OPLNetFleetAppGroupFallback", isDirectory: true)
            self.isFallbackContainer = true
            Self.logger.warning("App Group container unavailable; falling back to local sandbox directory.")
        }
    }

    public func ensureDirectoryLayout() throws {
        let fm = FileManager.default
        for dir in [rootURL, policySourcesDir, subscriptionsDir, providersDir, rulesetsDir, telemetryDir] {
            try fm.createDirectory(at: dir, withIntermediateDirectories: true)
            Self.applyBackgroundReadableProtection(at: dir)
        }
    }

    public static func writeAtomically(_ data: Data, to destination: URL) throws {
        var coordinatorError: NSError?
        var writeError: Error?
        let coordinator = NSFileCoordinator(filePresenter: nil)
        coordinator.coordinate(writingItemAt: destination, options: .forReplacing, error: &coordinatorError) { coordinatedURL in
            do {
                try FileManager.default.createDirectory(
                    at: coordinatedURL.deletingLastPathComponent(),
                    withIntermediateDirectories: true
                )
                try data.write(to: coordinatedURL, options: .atomic)
                Self.applyBackgroundReadableProtection(at: coordinatedURL)
            } catch {
                writeError = error
            }
        }
        if let coordinatorError { throw coordinatorError }
        if let writeError { throw writeError }
    }

    public static func readCoordinated(from source: URL) throws -> Data {
        var coordinatorError: NSError?
        var readResult: Result<Data, Error>?
        let coordinator = NSFileCoordinator(filePresenter: nil)
        coordinator.coordinate(readingItemAt: source, options: [], error: &coordinatorError) { coordinatedURL in
            readResult = Result { try Data(contentsOf: coordinatedURL) }
        }
        if let coordinatorError { throw coordinatorError }
        guard let readResult else { throw CocoaError(.fileReadUnknown) }
        return try readResult.get()
    }

    public static func applyBackgroundReadableProtection(at url: URL) {
        #if os(iOS)
        try? FileManager.default.setAttributes(
            [.protectionKey: FileProtectionType.completeUntilFirstUserAuthentication],
            ofItemAtPath: url.path
        )
        #endif
    }
}

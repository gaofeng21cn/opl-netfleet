import Foundation
import NetworkExtension

public struct OnDemandPolicySpec: Codable, Equatable, Sendable {
    public var enabled: Bool
    public var trustedWiFiSSIDs: [String]
    public var connectOnUntrustedWiFi: Bool
    public var connectOnCellular: Bool
    public var fallbackConnectOtherInterfaces: Bool

    public init(
        enabled: Bool = true,
        trustedWiFiSSIDs: [String] = [],
        connectOnUntrustedWiFi: Bool = true,
        connectOnCellular: Bool = true,
        fallbackConnectOtherInterfaces: Bool = true
    ) {
        self.enabled = enabled
        self.trustedWiFiSSIDs = trustedWiFiSSIDs
        self.connectOnUntrustedWiFi = connectOnUntrustedWiFi
        self.connectOnCellular = connectOnCellular
        self.fallbackConnectOtherInterfaces = fallbackConnectOtherInterfaces
    }

    public var normalizedTrustedSSIDs: [String] {
        var seen = Set<String>()
        var result: [String] = []
        for raw in trustedWiFiSSIDs {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !trimmed.isEmpty, !seen.contains(trimmed) else { continue }
            seen.insert(trimmed)
            result.append(trimmed)
        }
        return result
    }
}

public enum OnDemandRuleBuilder {
    public static func buildRules(from spec: OnDemandPolicySpec) -> [NEOnDemandRule] {
        guard spec.enabled else { return [] }

        var rules: [NEOnDemandRule] = []
        let trustedSSIDs = spec.normalizedTrustedSSIDs

        if !trustedSSIDs.isEmpty {
            let bypassTrustedWiFi = NEOnDemandRuleDisconnect()
            bypassTrustedWiFi.interfaceTypeMatch = .wiFi
            bypassTrustedWiFi.ssidMatch = trustedSSIDs
            rules.append(bypassTrustedWiFi)
        }

        let untrustedWiFiRule: NEOnDemandRule = spec.connectOnUntrustedWiFi
            ? NEOnDemandRuleConnect()
            : NEOnDemandRuleDisconnect()
        untrustedWiFiRule.interfaceTypeMatch = .wiFi
        rules.append(untrustedWiFiRule)

        #if os(iOS)
        let cellularRule: NEOnDemandRule = spec.connectOnCellular
            ? NEOnDemandRuleConnect()
            : NEOnDemandRuleDisconnect()
        cellularRule.interfaceTypeMatch = .cellular
        rules.append(cellularRule)
        #endif

        let fallbackRule: NEOnDemandRule = spec.fallbackConnectOtherInterfaces
            ? NEOnDemandRuleConnect()
            : NEOnDemandRuleIgnore()
        fallbackRule.interfaceTypeMatch = .any
        rules.append(fallbackRule)

        return rules
    }

    public static func loadSpec(from paths: AppGroupPaths) -> OnDemandPolicySpec {
        guard FileManager.default.fileExists(atPath: paths.onDemandConfigURL.path),
              let data = try? AppGroupPaths.readCoordinated(from: paths.onDemandConfigURL),
              let decoded = try? JSONDecoder().decode(OnDemandPolicySpec.self, from: data)
        else {
            return OnDemandPolicySpec()
        }
        return decoded
    }

    public static func saveSpec(_ spec: OnDemandPolicySpec, to paths: AppGroupPaths) throws {
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        let data = try encoder.encode(spec)
        try AppGroupPaths.writeAtomically(data, to: paths.onDemandConfigURL)
    }
}

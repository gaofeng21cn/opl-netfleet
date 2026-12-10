import CryptoKit
import Foundation

public struct MobileBundleReceipt: Codable, Equatable, Sendable {
    public var profileTitle: String
    public var subscribedURL: String
    public var origin: String
    public var grantedProviders: [String]
    public var providerRoles: [String: String]
    public var providerBilling: [String: String]
    public var bypassSSIDs: [String]
    public var totalNodeCount: Int
    public var lastSyncedUnixMs: Int64

    public init(
        profileTitle: String,
        subscribedURL: String,
        origin: String,
        grantedProviders: [String],
        providerRoles: [String: String],
        providerBilling: [String: String],
        bypassSSIDs: [String],
        totalNodeCount: Int,
        lastSyncedUnixMs: Int64
    ) {
        self.profileTitle = profileTitle
        self.subscribedURL = subscribedURL
        self.origin = origin
        self.grantedProviders = grantedProviders
        self.providerRoles = providerRoles
        self.providerBilling = providerBilling
        self.bypassSSIDs = bypassSSIDs
        self.totalNodeCount = totalNodeCount
        self.lastSyncedUnixMs = lastSyncedUnixMs
    }

    public var maskedSubscribedURL: String {
        guard let regex = try? NSRegularExpression(pattern: "/api/v1/mobile/([A-Za-z0-9_-]{8})[A-Za-z0-9_-]{27,}([A-Za-z0-9_-]{4})/") else {
            return subscribedURL
        }
        let range = NSRange(subscribedURL.startIndex..<subscribedURL.endIndex, in: subscribedURL)
        return regex.stringByReplacingMatches(in: subscribedURL, range: range, withTemplate: "/api/v1/mobile/$1••••••••$2/")
    }
}

public enum MobileBundleImportError: LocalizedError {
    case emptyOrInvalidURL
    case httpFailure(statusCode: Int, url: String)
    case emptyProvidersInProfile
    case noNodesDiscovered

    public var errorDescription: String? {
        switch self {
        case .emptyOrInvalidURL:
            return "请输入有效的 OPL Cloud 移动合成订阅链接（https://.../api/v1/mobile/...）或 opl-netfleet:// 深度链接。"
        case let .httpFailure(code, url):
            return "拉取订阅失败 (HTTP \(code)): \(url)"
        case .emptyProvidersInProfile:
            return "订阅配置中未发现已授权的 proxy-providers 或节点列表。"
        case .noNodesDiscovered:
            return "已下载的订阅源中未解析到可用代理节点。"
        }
    }
}

public enum MobileBundleImporter {
    private struct RegionTemplate {
        let id: String
        let flag: String
        let displayName: String
        let order: Int
        let pattern: String
    }

    private static let defaultRegionTemplates: [RegionTemplate] = [
        .init(id: "hong_kong", flag: "🇭🇰", displayName: "香港", order: 10, pattern: "(?i)(?:香港|hong\\s*kong|\\bhk\\b|🇭🇰)"),
        .init(id: "macau", flag: "🇲🇴", displayName: "澳门", order: 15, pattern: "(?i)(?:澳门|澳門|macau|macao|\\bmo\\b|🇲🇴)"),
        .init(id: "taiwan", flag: "🇨🇳", displayName: "台湾", order: 20, pattern: "(?i)(?:台湾|台灣|taiwan|\\btw\\b|🇹🇼)"),
        .init(id: "japan", flag: "🇯🇵", displayName: "日本", order: 30, pattern: "(?i)(?:日本|japan|tokyo|osaka|\\bjp\\b|🇯🇵)"),
        .init(id: "singapore", flag: "🇸🇬", displayName: "新加坡", order: 40, pattern: "(?i)(?:新加坡|狮城|singapore|\\bsg\\b|🇸🇬)"),
        .init(id: "usa", flag: "🇺🇸", displayName: "美国", order: 50, pattern: "(?i)(?:美国|美國|united\\s*states|america|\\bus\\b|\\busa\\b|los\\s*angeles|san\\s*jose|seattle|🇺🇸)"),
        .init(id: "korea", flag: "🇰🇷", displayName: "韩国", order: 60, pattern: "(?i)(?:韩国|韓國|korea|seoul|\\bkr\\b|🇰🇷)"),
        .init(id: "uk", flag: "🇬🇧", displayName: "英国", order: 70, pattern: "(?i)(?:英国|英國|united\\s*kingdom|london|\\buk\\b|\\bgb\\b|🇬🇧)"),
        .init(id: "germany", flag: "🇩🇪", displayName: "德国", order: 80, pattern: "(?i)(?:德国|德國|germany|frankfurt|\\bde\\b|🇩🇪)"),
        .init(id: "russia", flag: "🇷🇺", displayName: "俄罗斯", order: 85, pattern: "(?i)(?:俄罗斯|俄羅斯|russia|moscow|\\bru\\b|🇷🇺)"),
    ]

    public struct ResolvedImportLink: Sendable {
        public var profileURL: URL
        public var hintedTitle: String?
        public var hintedBypassSSIDs: [String]
    }

    public static func loadReceipt(from paths: AppGroupPaths) -> MobileBundleReceipt? {
        guard FileManager.default.fileExists(atPath: paths.mobileBundleReceiptURL.path),
              let data = try? AppGroupPaths.readCoordinated(from: paths.mobileBundleReceiptURL),
              let decoded = try? JSONDecoder().decode(MobileBundleReceipt.self, from: data)
        else {
            return nil
        }
        return decoded
    }

    public static func resolveImportLink(from rawInput: String) throws -> ResolvedImportLink {
        let trimmed = rawInput.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let candidateURL = URL(string: trimmed) else {
            throw MobileBundleImportError.emptyOrInvalidURL
        }

        if candidateURL.scheme?.lowercased() == NetFleetAppleConstants.urlScheme {
            guard let comps = URLComponents(url: candidateURL, resolvingAgainstBaseURL: false) else {
                throw MobileBundleImportError.emptyOrInvalidURL
            }
            let items = comps.queryItems ?? []
            guard let targetStr = items.first(where: { $0.name == "url" || $0.name == "subscription" })?.value,
                  let innerURL = URL(string: targetStr),
                  let scheme = innerURL.scheme?.lowercased(),
                  scheme == "https" || scheme == "http"
            else {
                throw MobileBundleImportError.emptyOrInvalidURL
            }
            let title = items.first(where: { $0.name == "name" || $0.name == "title" })?.value
            let bypassRaw = items.first(where: { $0.name == "bypass_ssids" || $0.name == "trusted_ssids" })?.value ?? ""
            let ssids = bypassRaw
                .split(separator: ",")
                .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                .filter { !$0.isEmpty }
            return ResolvedImportLink(profileURL: ensureMihomoTargetQuery(innerURL), hintedTitle: title, hintedBypassSSIDs: ssids)
        }

        guard let scheme = candidateURL.scheme?.lowercased(), scheme == "https" || scheme == "http" else {
            throw MobileBundleImportError.emptyOrInvalidURL
        }
        return ResolvedImportLink(profileURL: ensureMihomoTargetQuery(candidateURL), hintedTitle: nil, hintedBypassSSIDs: [])
    }

    public static func importAndStageBundle(
        rawURLString: String,
        into paths: AppGroupPaths,
        session: URLSession = .shared
    ) async throws -> MobileBundleReceipt {
        try paths.ensureDirectoryLayout()
        let resolved = try resolveImportLink(from: rawURLString)
        let (profileData, profileResp) = try await fetchRaw(url: resolved.profileURL, session: session)
        let profileText = String(decoding: profileData, as: UTF8.self)

        let parsedMeta = parseSynthesizedProfileYAML(
            text: profileText,
            response: profileResp,
            fallbackURL: resolved.profileURL,
            hintedTitle: resolved.hintedTitle,
            hintedBypassSSIDs: resolved.hintedBypassSSIDs
        )

        struct DownloadedProvider {
            let id: String
            let displayName: String
            let url: String
            let yamlData: Data
            let sha256: String
            let nodeNames: [String]
            let role: String
            let billing: String
            let quota: [String: Any]
        }

        var downloaded: [DownloadedProvider] = []

        if !parsedMeta.providerURLs.isEmpty {
            for entry in parsedMeta.providerURLs {
                guard let pURL = URL(string: entry.url) else { continue }
                let (pData, pResp) = try await fetchRaw(url: pURL, session: session)
                let pText = String(decoding: pData, as: UTF8.self)
                let nodes = extractProxyNodeNames(from: pText)
                guard !nodes.isEmpty else { continue }
                let userinfo = headerValue("Subscription-Userinfo", in: pResp)
                let (quotaDict, isBuyout) = parseSubscriptionUserinfo(userinfo)
                let role = parsedMeta.providerRoles[entry.id] ?? inferRole(id: entry.id, nodeNames: nodes)
                let billing = isBuyout ? "buyout" : "subscription"
                downloaded.append(DownloadedProvider(
                    id: entry.id,
                    displayName: entry.displayName,
                    url: entry.url,
                    yamlData: pData,
                    sha256: sha256Hex(pData),
                    nodeNames: nodes,
                    role: role,
                    billing: billing,
                    quota: quotaDict
                ))
            }
        } else {
            let inlineNodes = extractProxyNodeNames(from: profileText)
            if !inlineNodes.isEmpty {
                let userinfo = headerValue("Subscription-Userinfo", in: profileResp)
                let (quotaDict, isBuyout) = parseSubscriptionUserinfo(userinfo)
                downloaded.append(DownloadedProvider(
                    id: "mobile_bundle",
                    displayName: parsedMeta.profileTitle,
                    url: resolved.profileURL.absoluteString,
                    yamlData: profileData,
                    sha256: sha256Hex(profileData),
                    nodeNames: inlineNodes,
                    role: "primary",
                    billing: isBuyout ? "buyout" : "subscription",
                    quota: quotaDict
                ))
            }
        }

        guard !downloaded.isEmpty else {
            throw MobileBundleImportError.noNodesDiscovered
        }

        let nowSec = Int64(Date().timeIntervalSince1970)
        var sourcesJSON: [[String: Any]] = []
        var providerRoles: [String: String] = [:]
        var providerBilling: [String: String] = [:]
        var totalNodes = 0

        for item in downloaded {
            let cacheURL = paths.subscriptionsDir.appendingPathComponent("\(item.id).yaml")
            try AppGroupPaths.writeAtomically(item.yamlData, to: cacheURL)
            providerRoles[item.id] = item.role
            providerBilling[item.id] = item.billing
            totalNodes += item.nodeNames.count

            sourcesJSON.append([
                "id": item.id,
                "section": item.id,
                "name": item.displayName,
                "url": item.url,
                "user_agent": "clash.meta",
                "enabled": true,
                "imported": true,
                "digest": item.sha256,
                "cache_path": cacheURL.path,
                "node_count": item.nodeNames.count,
                "quota": item.quota,
                "last_attempt": nowSec,
                "last_success": nowSec,
                "last_result": "updated",
            ])
        }

        let snapshotObj: [String: Any] = [
            "sources": sourcesJSON,
            "updated_at": nowSec,
        ]
        let snapshotData = try JSONSerialization.data(withJSONObject: snapshotObj, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(snapshotData, to: paths.subscriptionsStateURL)

        try synthesizeOfflinePolicyJSON(
            providers: downloaded.map { ($0.id, $0.role, $0.billing, $0.quota, $0.nodeNames) },
            into: paths
        )

        let origin: String = {
            guard var comps = URLComponents(url: resolved.profileURL, resolvingAgainstBaseURL: false) else {
                return NetFleetAppleConstants.defaultCloudConsoleOrigin
            }
            comps.path = ""
            comps.query = nil
            comps.fragment = nil
            return comps.string ?? NetFleetAppleConstants.defaultCloudConsoleOrigin
        }()

        let receipt = MobileBundleReceipt(
            profileTitle: parsedMeta.profileTitle,
            subscribedURL: resolved.profileURL.absoluteString,
            origin: origin,
            grantedProviders: downloaded.map(\.id),
            providerRoles: providerRoles,
            providerBilling: providerBilling,
            bypassSSIDs: parsedMeta.bypassSSIDs,
            totalNodeCount: totalNodes,
            lastSyncedUnixMs: nowSec * 1000
        )
        let encoder = JSONEncoder()
        encoder.outputFormatting = [.prettyPrinted, .sortedKeys]
        try AppGroupPaths.writeAtomically(try encoder.encode(receipt), to: paths.mobileBundleReceiptURL)
        return receipt
    }

    private struct ParsedSynthesizedYAML {
        var profileTitle: String
        var providerURLs: [(id: String, displayName: String, url: String)]
        var providerRoles: [String: String]
        var bypassSSIDs: [String]
    }

    private static func parseSynthesizedProfileYAML(
        text: String,
        response: HTTPURLResponse,
        fallbackURL: URL,
        hintedTitle: String?,
        hintedBypassSSIDs: [String]
    ) -> ParsedSynthesizedYAML {
        var title = hintedTitle?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if title.isEmpty, let headerTitle = headerValue("Profile-Title", in: response), !headerTitle.isEmpty {
            if headerTitle.lowercased().hasPrefix("base64:"),
               let decoded = Data(base64Encoded: String(headerTitle.dropFirst(7))),
               let str = String(data: decoded, encoding: .utf8), !str.isEmpty {
                title = str
            } else {
                title = headerTitle
            }
        }

        var bypassSet = Set(hintedBypassSSIDs)
        var providerRoles: [String: String] = [:]
        var providers: [(id: String, displayName: String, url: String)] = []

        let lines = text.components(separatedBy: .newlines)
        var inProxyProviders = false
        var currentProviderID: String?
        var currentProviderURL: String?

        func flushCurrentProvider() {
            if let pid = currentProviderID, let purl = currentProviderURL, !pid.isEmpty, !purl.isEmpty {
                let cleanID = sanitizeIdentifier(pid)
                let label = "NetFleet · \(pid)"
                providers.append((id: cleanID, displayName: label, url: purl))
            }
            currentProviderID = nil
            currentProviderURL = nil
        }

        for rawLine in lines {
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            if trimmed.hasPrefix("#") {
                if title.isEmpty, let range = trimmed.range(of: "NetFleet · ") {
                    title = String(trimmed[range.lowerBound...]).trimmingCharacters(in: CharacterSet(charactersIn: "# "))
                }
                if let r = trimmed.range(of: "bypass_ssids:", options: .caseInsensitive) {
                    let tail = trimmed[r.upperBound...]
                    for item in tail.split(separator: ",") {
                        let clean = item.trimmingCharacters(in: CharacterSet(charactersIn: " []\"'"))
                        if !clean.isEmpty { bypassSet.insert(clean) }
                    }
                }
                if let r = trimmed.range(of: "role:", options: .caseInsensitive), let cur = currentProviderID {
                    let val = trimmed[r.upperBound...].trimmingCharacters(in: .whitespaces).lowercased()
                    if val.hasPrefix("reserve") { providerRoles[sanitizeIdentifier(cur)] = "reserve" }
                    if val.hasPrefix("primary") { providerRoles[sanitizeIdentifier(cur)] = "primary" }
                }
                continue
            }

            if !rawLine.hasPrefix(" ") && !rawLine.hasPrefix("\t") && !trimmed.isEmpty {
                flushCurrentProvider()
                inProxyProviders = (trimmed == "proxy-providers:")
                continue
            }

            if inProxyProviders {
                let indent = rawLine.prefix { $0 == " " || $0 == "\t" }.count
                if indent == 2, trimmed.hasSuffix(":"), !trimmed.hasPrefix("-") {
                    flushCurrentProvider()
                    currentProviderID = String(trimmed.dropLast()).trimmingCharacters(in: CharacterSet(charactersIn: "\"' "))
                } else if indent >= 4, trimmed.lowercased().hasPrefix("url:") {
                    let val = String(trimmed.dropFirst(4)).trimmingCharacters(in: CharacterSet(charactersIn: " \"'"))
                    if val.hasPrefix("http://") || val.hasPrefix("https://") {
                        currentProviderURL = val
                    }
                }
            }
        }
        flushCurrentProvider()

        // Also scan wifi-ssid bypass rules emitted for Stash/Mihomo profiles if present.
        for rawLine in lines {
            let t = rawLine.trimmingCharacters(in: .whitespaces)
            if t.uppercased().contains("WIFI-SSID,") || t.lowercased().contains("ssid:") {
                let parts = t.split(separator: ",").map { $0.trimmingCharacters(in: CharacterSet(charactersIn: " -\"'")) }
                if parts.count >= 3, parts[0].uppercased().hasSuffix("WIFI-SSID"), parts[2].uppercased() == "DIRECT" {
                    if !parts[1].isEmpty { bypassSet.insert(parts[1]) }
                }
            }
        }

        if title.isEmpty {
            let slug = fallbackURL.deletingPathExtension().lastPathComponent
            title = slug.isEmpty ? "NetFleet · 移动合成订阅" : "NetFleet · \(slug)"
        }

        return ParsedSynthesizedYAML(
            profileTitle: title,
            providerURLs: providers,
            providerRoles: providerRoles,
            bypassSSIDs: Array(bypassSet).sorted()
        )
    }

    internal static func synthesizeOfflinePolicyJSON(
        providers: [(id: String, role: String, billing: String, quota: [String: Any], nodeNames: [String])],
        into paths: AppGroupPaths
    ) throws {
        let existing: [String: Any]? = {
            guard FileManager.default.fileExists(atPath: paths.policyURL.path),
                  let raw = try? AppGroupPaths.readCoordinated(from: paths.policyURL),
                  let obj = try? JSONSerialization.jsonObject(with: raw) as? [String: Any]
            else { return nil }
            return obj
        }()

        var providersMap: [String: [String: Any]] = [:]
        var regionsMap: [String: [String: Any]] = [:]
        var providerRegionsMap: [String: [[String: Any]]] = [:]

        for item in providers {
            providersMap[item.id] = [
                "section": item.id,
                "enabled": true,
                "role": item.role,
                "billing": item.billing,
                "quota": item.quota,
            ]
            var mappings: [[String: Any]] = []
            for tpl in defaultRegionTemplates {
                guard let regex = try? NSRegularExpression(pattern: tpl.pattern) else { continue }
                let matched = item.nodeNames.contains { name in
                    let r = NSRange(name.startIndex..<name.endIndex, in: name)
                    return regex.firstMatch(in: name, range: r) != nil
                }
                if matched {
                    regionsMap[tpl.id] = [
                        "flag": tpl.flag,
                        "display_name": tpl.displayName,
                        "mode": "automatic",
                        "display_order": tpl.order,
                    ]
                    mappings.append(["region": tpl.id, "filter": tpl.pattern])
                }
            }
            if mappings.isEmpty && !item.nodeNames.isEmpty {
                regionsMap["global"] = [
                    "flag": "🌐",
                    "display_name": "通用节点",
                    "mode": "automatic",
                    "display_order": 90,
                ]
                mappings.append(["region": "global", "filter": ".*"])
            }
            providerRegionsMap[item.id] = mappings
        }
        if !providersMap.values.contains(where: { ($0["role"] as? String) == "primary" && ($0["enabled"] as? Bool) == true }) {
            let preferredID = providers.first(where: { !$0.nodeNames.isEmpty })?.id ?? providers.first?.id
            if let preferredID, var pr = providersMap[preferredID] {
                pr["role"] = "primary"
                providersMap[preferredID] = pr
            }
        }
        if regionsMap.isEmpty {
            regionsMap["global"] = [
                "flag": "🌐",
                "display_name": "通用节点",
                "mode": "automatic",
                "display_order": 90,
            ]
        }

        let aiExcluded = ["hong_kong", "macau", "russia"].filter { regionsMap[$0] != nil && regionsMap.count > 1 }
        let aiScope: [String: Any] = aiExcluded.isEmpty ? [:] : ["regions": ["exclude": aiExcluded]]

        var egressesMap: [String: [String: Any]] = [
            "overseas": ["display_name": "海外加速", "display_order": 10, "enabled": true, "mode": "automatic", "scope": [String: Any]()],
            "gemini": ["display_name": "Gemini", "display_order": 20, "enabled": true, "mode": "automatic", "fallback_egress": "overseas", "scope": aiScope],
            "openai": ["display_name": "OpenAI", "display_order": 25, "enabled": true, "mode": "automatic", "fallback_egress": "overseas", "scope": aiScope],
            "claude": ["display_name": "Claude", "display_order": 30, "enabled": false, "mode": "automatic", "fallback_egress": "overseas", "scope": aiScope],
            "gmail": ["display_name": "Gmail", "display_order": 40, "enabled": true, "mode": "automatic", "fallback_egress": "overseas", "scope": [String: Any]()],
            "disney": ["display_name": "Disney+", "display_order": 50, "enabled": true, "mode": "automatic", "fallback_egress": "overseas", "scope": [String: Any]()],
            "netflix": ["display_name": "Netflix", "display_order": 60, "enabled": false, "mode": "automatic", "fallback_egress": "overseas", "scope": [String: Any]()],
        ]

        if let prevEgresses = existing?["egresses"] as? [String: [String: Any]] {
            for (eid, prevEg) in prevEgresses {
                var merged = prevEg
                if let mr = merged["manual_region"] as? String, !mr.isEmpty, regionsMap[mr] == nil {
                    merged.removeValue(forKey: "manual_region")
                    merged["mode"] = "automatic"
                }
                egressesMap[eid] = merged
            }
        }

        var doc: [String: Any] = [
            "schema_version": 3,
            "main": ["target": "apple", "enabled": true],
            "policy_source": ["kind": "bundle", "ref": "bundle:base-v2"],
            "recovery_profile": ["ref": "file:Original.json"],
            "providers": providersMap,
            "regions": regionsMap,
            "provider_regions": providerRegionsMap,
            "egresses": egressesMap,
            "selection": [
                "region_switch_margin_ms": 150,
                "leaf_switch_margin_ms": 150,
                "max_probe_concurrency": 8,
                "per_provider_probe_concurrency": 4,
                "unknown_grace_rounds": 1,
                "probe_slot_count": 2,
            ],
            "automation": [
                "enabled": true,
                "selection_interval_seconds": 1800,
                "subscription_refresh_enabled": true,
                "subscription_refresh_interval_seconds": 43200,
                "poll_interval_seconds": 15,
                "startup_grace_seconds": 120,
                "runtime_grace_seconds": 45,
            ],
            "checks": [
                "latency": [
                    "method": "mihomo_delay",
                    "url": "https://www.gstatic.com/generate_204",
                    "timeout_ms": 5000,
                    "expected_status": 204,
                ],
            ],
        ]

        for preservedKey in ["service_overrides", "custom_services", "routing_rules", "service_probes", "fail_open"] {
            if let val = existing?[preservedKey] {
                doc[preservedKey] = val
            }
        }

        let raw = try JSONSerialization.data(withJSONObject: doc, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(raw, to: paths.policyURL)
    }

    private static let pseudoOrInfoNodeRegex: NSRegularExpression? = try? NSRegularExpression(
        pattern: #"^(?:direct|reject|pass|block|global|compatible|自动选择|故障转移|负载均衡)$|剩余流量|距离下次重置|套餐到期|过期时间|到期时间|官网|群组|频道|客服|公告|说明|网址|地址|更新订阅|防失联|防迷路|仅能访问|仅访问官网|仅限官网|已到期|流量用完|请续费|续费后|续费使用|流量重置|重置剩余|过滤掉\s*\d+\s*条|traffic\s*reset|expire\s*date|days?\s*left|\b\d+(?:\.\d+)?\s*[KMGT]?B\s*\|"#,
        options: [.caseInsensitive]
    )

    internal static func isInfoOrPseudoNodeName(_ name: String) -> Bool {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return true }
        guard let regex = pseudoOrInfoNodeRegex else { return false }
        let range = NSRange(trimmed.startIndex..<trimmed.endIndex, in: trimmed)
        return regex.firstMatch(in: trimmed, options: [], range: range) != nil
    }

    internal static func extractProxyNodeNames(from yamlText: String) -> [String] {
        var names: [String] = []
        var inProxies = false
        for rawLine in yamlText.components(separatedBy: .newlines) {
            let trimmed = rawLine.trimmingCharacters(in: .whitespaces)
            if trimmed.isEmpty || trimmed.hasPrefix("#") { continue }
            if !rawLine.hasPrefix(" ") && !rawLine.hasPrefix("\t") {
                if trimmed == "proxies:" {
                    inProxies = true
                    continue
                }
                if !trimmed.hasPrefix("-") {
                    inProxies = false
                    continue
                }
            }
            guard inProxies else { continue }
            if let nameRange = trimmed.range(of: #"(?:^|[\{,\s]|-\s+)name\s*:"#, options: .regularExpression) {
                var after = String(trimmed[nameRange.upperBound...]).trimmingCharacters(in: .whitespaces)
                let extracted: String?
                if after.hasPrefix("\"") {
                    after.removeFirst()
                    extracted = after.firstIndex(of: "\"").map { String(after[..<$0]) }
                } else if after.hasPrefix("'") {
                    after.removeFirst()
                    extracted = after.firstIndex(of: "'").map { String(after[..<$0]) }
                } else {
                    let token = after.split(whereSeparator: { $0 == "," || $0 == "}" }).first.map(String.init) ?? after
                    let clean = token.trimmingCharacters(in: .whitespaces)
                    extracted = clean.isEmpty ? nil : clean
                }
                if let clean = extracted?.trimmingCharacters(in: .whitespacesAndNewlines),
                   !clean.isEmpty,
                   !isInfoOrPseudoNodeName(clean) {
                    names.append(clean)
                }
            }
        }
        return names
    }

    internal static func parseSubscriptionUserinfo(_ header: String?) -> (quota: [String: Any], isBuyout: Bool) {
        guard let header, !header.isEmpty else {
            return (["state": "unknown"], false)
        }
        var upload: Int64 = 0
        var download: Int64 = 0
        var total: Int64?
        var remaining: Int64?
        var expireUnix: Int64?

        for part in header.split(separator: ";") {
            let kv = part.split(separator: "=", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespaces) }
            guard kv.count == 2, let num = Int64(kv[1]) else { continue }
            switch kv[0].lowercased() {
            case "upload": upload = num
            case "download": download = num
            case "total": total = num
            case "remaining": remaining = num
            case "expire": if num > 0 { expireUnix = num }
            default: break
            }
        }

        if remaining == nil, let total {
            remaining = max(0, total - upload - download)
        }

        var quota: [String: Any] = [
            "upload_bytes": upload,
            "download_bytes": download,
        ]
        if let total { quota["total_bytes"] = total }
        if let remaining { quota["remaining_bytes"] = remaining }
        if let expireUnix {
            let iso = ISO8601DateFormatter().string(from: Date(timeIntervalSince1970: TimeInterval(expireUnix)))
            quota["expires_at"] = iso
        }

        var isExpired = false
        if let expiresAtStr = quota["expires_at"] as? String {
            let isoFractional = ISO8601DateFormatter()
            isoFractional.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
            let parsedDate = isoFractional.date(from: expiresAtStr) ?? ISO8601DateFormatter().date(from: expiresAtStr)
            if let parsedDate, parsedDate <= Date() {
                isExpired = true
            }
        }
        if isExpired {
            quota["state"] = "exhausted"
        } else if let remaining, remaining == 0 {
            quota["state"] = "exhausted"
        } else if total != nil || remaining != nil {
            quota["state"] = "available"
        } else {
            quota["state"] = "unknown"
        }

        let hasPositiveBytes = ((total ?? 0) > 0) || ((remaining ?? 0) > 0)
        let isBuyout = hasPositiveBytes && (expireUnix == nil)
        return (quota, isBuyout)
    }

    internal static func inferRole(id: String, nodeNames: [String]) -> String {
        let lower = id.lowercased()
        if lower.contains("mojie") || lower.contains("reserve") || lower.contains("backup") {
            return "reserve"
        }
        let sample = nodeNames.prefix(5).joined(separator: " ")
        if sample.contains("灾备") || sample.contains("按量") {
            return "reserve"
        }
        return "primary"
    }

    private static func ensureMihomoTargetQuery(_ url: URL) -> URL {
        guard var comps = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return url }
        guard comps.path.contains("/api/v1/mobile/") else { return url }
        var items = comps.queryItems ?? []
        if !items.contains(where: { $0.name == "target" }) {
            items.append(URLQueryItem(name: "target", value: "mihomo"))
            comps.queryItems = items
        }
        return comps.url ?? url
    }

    private static func fetchRaw(url: URL, session: URLSession) async throws -> (Data, HTTPURLResponse) {
        var req = URLRequest(url: url)
        req.timeoutInterval = 25
        req.setValue("clash.meta/OPLNetFleetApple", forHTTPHeaderField: "User-Agent")
        let (data, resp) = try await session.data(for: req)
        guard let http = resp as? HTTPURLResponse else {
            throw MobileBundleImportError.httpFailure(statusCode: 0, url: url.absoluteString)
        }
        guard (200..<300).contains(http.statusCode) else {
            throw MobileBundleImportError.httpFailure(statusCode: http.statusCode, url: url.absoluteString)
        }
        return (data, http)
    }

    internal static func headerValue(_ name: String, in response: HTTPURLResponse) -> String? {
        for (k, v) in response.allHeaderFields {
            if String(describing: k).caseInsensitiveCompare(name) == .orderedSame {
                return String(describing: v).trimmingCharacters(in: .whitespacesAndNewlines)
            }
        }
        return nil
    }

    internal static func sanitizeIdentifier(_ raw: String) -> String {
        let allowed = raw.lowercased().map { ch -> Character in
            if ch.isASCII && (ch.isLetter || ch.isNumber || ch == "_" || ch == "-") {
                return ch
            }
            return "_"
        }
        let collapsed = String(allowed).trimmingCharacters(in: CharacterSet(charactersIn: "_-"))
        return collapsed.isEmpty ? "provider" : collapsed
    }

    internal static func sha256Hex(_ data: Data) -> String {
        SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
    }
}

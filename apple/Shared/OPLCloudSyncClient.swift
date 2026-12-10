import Foundation

public struct OPLCloudSyncError: LocalizedError, Sendable {
    public let code: String

    public init(_ code: String) {
        self.code = code
    }

    public var errorDescription: String? {
        code
    }
}

public struct OPLCloudEnrollResponse: Sendable {
    public let siteID: String
    public let name: String
    public let origin: String
    public let appliedRevision: Int
    public let appliedPolicyRevision: Int
    public let subscriptionCount: Int
    public let trustedSSIDs: [String]
}

public struct OPLCloudSyncSummary: Sendable {
    public let desiredRevision: Int
    public let desiredPolicyRevision: Int
    public let subscriptionCount: Int
    public let trustedSSIDs: [String]
}

public enum OPLCloudSyncClient {
    public static let defaultDiscoveryOrigin = "https://cloud.medopl.com"

    public static var allowLoopbackHTTP: Bool {
        ProcessInfo.processInfo.environment["OPL_NETFLEET_ALLOW_LOOPBACK_CLOUD"] == "1"
    }

    public static func defaultDeviceDisplayName() -> String {
        let host = ProcessInfo.processInfo.hostName
            .replacingOccurrences(of: ".local", with: "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        if !host.isEmpty, host.lowercased() != "localhost" {
            return String(host.prefix(80))
        }
        return "OPL Apple Device"
    }

    public static func validateOrigin(_ raw: String, allowLoopback: Bool = allowLoopbackHTTP) throws -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines).replacingOccurrences(of: "/+$", with: "", options: .regularExpression)
        guard let url = URL(string: trimmed),
              let scheme = url.scheme?.lowercased(),
              let host = url.host?.lowercased(),
              !host.isEmpty
        else {
            throw OPLCloudSyncError("invalid_cloud_origin")
        }
        if scheme == "https" {
            return trimmed
        }
        if allowLoopback && scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1") {
            return trimmed
        }
        throw OPLCloudSyncError("invalid_cloud_origin")
    }

    public static func ensureDeviceID(paths: AppGroupPaths) throws -> String {
        if FileManager.default.fileExists(atPath: paths.siteSyncDeviceIDURL.path),
           let existing = try? String(data: AppGroupPaths.readCoordinated(from: paths.siteSyncDeviceIDURL), encoding: .utf8) {
            let clean = existing.trimmingCharacters(in: .whitespacesAndNewlines)
            if clean.count >= 8 {
                return clean
            }
        }
        let generated = UUID().uuidString.lowercased()
        try paths.ensureDirectoryLayout()
        if let data = (generated + "\n").data(using: .utf8) {
            try AppGroupPaths.writeAtomically(data, to: paths.siteSyncDeviceIDURL)
        }
        return generated
    }

    public static func enroll(
        origin directOriginRaw: String? = nil,
        cloudOrigin cloudOriginRaw: String? = nil,
        email emailRaw: String? = nil,
        password: String? = nil,
        totpCode totpRaw: String? = nil,
        grantToken grantTokenRaw: String? = nil,
        siteID siteIDRaw: String? = nil,
        deviceName nameRaw: String? = nil,
        paths: AppGroupPaths
    ) async throws -> OPLCloudEnrollResponse {
        try paths.ensureDirectoryLayout()
        let directOrigin = (directOriginRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let cloudOrigin = (cloudOriginRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let grantToken = (grantTokenRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let email = (emailRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let pass = password ?? ""
        let totp = (totpRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let siteID = (siteIDRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let rawName = (nameRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let siteName = rawName.isEmpty ? defaultDeviceDisplayName() : String(rawName.prefix(120))

        if !siteID.isEmpty, !isValidSiteID(siteID) {
            throw OPLCloudSyncError("invalid_site_id")
        }
        if !totp.isEmpty, (totp.count > 16 || !totp.allSatisfy(\.isNumber)) {
            throw OPLCloudSyncError("invalid_totp_code")
        }

        let devID = try ensureDeviceID(paths: paths)
        let targetOrigin: String
        let statusCode: Int
        let respObj: [String: Any]

        if !grantToken.isEmpty {
            let validOrigin = try validateOrigin(directOrigin)
            targetOrigin = validOrigin
            var payload: [String: Any] = [
                "name": siteName,
                "device_id": devID,
                "device_class": "mobile",
            ]
            if !siteID.isEmpty { payload["site_id"] = siteID }
            (statusCode, respObj) = try await requestJSON(
                method: "POST",
                origin: validOrigin,
                path: "/api/v1/agent/enroll",
                body: payload,
                bearer: grantToken
            )
        } else if !directOrigin.isEmpty {
            guard !email.isEmpty, email.count <= 254, !pass.isEmpty, pass.count <= 512 else {
                throw OPLCloudSyncError("credentials_required")
            }
            let validOrigin = try validateOrigin(directOrigin)
            targetOrigin = validOrigin
            var payload: [String: Any] = [
                "email": email,
                "password": pass,
                "name": siteName,
                "device_id": devID,
                "device_class": "mobile",
            ]
            if !siteID.isEmpty { payload["site_id"] = siteID }
            (statusCode, respObj) = try await requestJSON(
                method: "POST",
                origin: validOrigin,
                path: "/api/v1/agent/enroll",
                body: payload,
                bearer: nil
            )
        } else {
            guard !email.isEmpty, email.count <= 254, !pass.isEmpty, pass.count <= 512 else {
                throw OPLCloudSyncError("credentials_required")
            }
            let discoveryOrigin = try validateOrigin(cloudOrigin.isEmpty ? defaultDiscoveryOrigin : cloudOrigin)
            var grantReq: [String: Any] = [
                "email": email,
                "password": pass,
                "service": "netfleet_cloud",
                "scope": "device:enroll",
            ]
            if !totp.isEmpty {
                grantReq["totp_code"] = totp
            }
            let (gStatus, gObj): (Int, [String: Any])
            do {
                (gStatus, gObj) = try await requestJSON(
                    method: "POST",
                    origin: discoveryOrigin,
                    path: "/api/v2/client/service-grant",
                    body: grantReq,
                    bearer: nil
                )
            } catch {
                throw OPLCloudSyncError("cloud_discovery_unreachable")
            }
            let gCodeErr = (gObj["code"] as? String) ?? (gObj["error"] as? String) ?? ""
            switch gStatus {
            case 401:
                throw OPLCloudSyncError("enroll_unauthorized")
            case 403:
                throw OPLCloudSyncError(gCodeErr == "service_not_entitled" ? "service_not_entitled" : "enroll_forbidden")
            case 429:
                throw OPLCloudSyncError("rate_limited")
            default:
                break
            }
            if gStatus == 200 && (gObj["requires_2fa"] as? Bool) == true {
                throw OPLCloudSyncError("requires_2fa")
            }
            guard gStatus == 200,
                  (gObj["enabled"] as? Bool) == true,
                  let dispatchedGrant = gObj["grant_token"] as? String,
                  !dispatchedGrant.isEmpty,
                  let dispatchedOriginRaw = gObj["origin"] as? String
            else {
                throw OPLCloudSyncError(gCodeErr.isEmpty ? "enroll_rejected" : gCodeErr)
            }
            let dispatchedOrigin = try validateOrigin(dispatchedOriginRaw)
            targetOrigin = dispatchedOrigin
            var payload: [String: Any] = [
                "name": siteName,
                "device_id": devID,
                "device_class": "mobile",
            ]
            if !siteID.isEmpty { payload["site_id"] = siteID }
            (statusCode, respObj) = try await requestJSON(
                method: "POST",
                origin: dispatchedOrigin,
                path: "/api/v1/agent/enroll",
                body: payload,
                bearer: dispatchedGrant
            )
        }

        let enrollErr = (respObj["error"] as? String) ?? ""
        switch statusCode {
        case 401:
            throw OPLCloudSyncError("enroll_unauthorized")
        case 403:
            throw OPLCloudSyncError(enrollErr.isEmpty ? "enroll_forbidden" : enrollErr)
        case 409:
            throw OPLCloudSyncError(enrollErr.isEmpty ? "site_conflict" : enrollErr)
        case 429:
            throw OPLCloudSyncError("rate_limited")
        default:
            break
        }

        guard statusCode == 200,
              (respObj["ok"] as? Bool) == true,
              let finalSiteID = respObj["site_id"] as? String,
              !finalSiteID.isEmpty,
              let deviceToken = respObj["device_token"] as? String,
              deviceToken.count >= 24
        else {
            throw OPLCloudSyncError(enrollErr.isEmpty ? "enroll_rejected" : enrollErr)
        }

        let finalNameRaw = (respObj["name"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let finalName = finalNameRaw.isEmpty ? siteName : finalNameRaw

        let existingCfg = loadJSONDictionary(at: paths.siteSyncConfigURL)
        let sameBinding = (existingCfg?["site_id"] as? String) == finalSiteID && (existingCfg?["origin"] as? String) == targetOrigin
        if !sameBinding {
            try? FileManager.default.removeItem(at: paths.siteSyncAppliedURL)
            try? FileManager.default.removeItem(at: paths.siteSyncReceiptURL)
        }

        let configObj: [String: Any] = [
            "enabled": true,
            "origin": targetOrigin,
            "site_id": finalSiteID,
            "name": finalName,
            "device_id": devID,
            "token": deviceToken,
            "auto_sections": true,
            "sections": sameBinding ? ((existingCfg?["sections"] as? [String: String]) ?? [:]) : [String: String](),
            "managed_subscriptions_mode": "cloud",
        ]
        try writeJSONAtomically(configObj, to: paths.siteSyncConfigURL)

        let summary = try await syncNow(paths: paths, force: true)
        return OPLCloudEnrollResponse(
            siteID: finalSiteID,
            name: finalName,
            origin: targetOrigin,
            appliedRevision: summary.desiredRevision,
            appliedPolicyRevision: summary.desiredPolicyRevision,
            subscriptionCount: summary.subscriptionCount,
            trustedSSIDs: summary.trustedSSIDs
        )
    }

    public static func bind(
        origin originRaw: String,
        siteID siteIDRaw: String,
        name nameRaw: String?,
        deviceToken tokenRaw: String,
        paths: AppGroupPaths
    ) async throws -> OPLCloudSyncSummary {
        try paths.ensureDirectoryLayout()
        let origin = try validateOrigin(originRaw)
        let siteID = siteIDRaw.trimmingCharacters(in: .whitespacesAndNewlines)
        let token = tokenRaw.trimmingCharacters(in: .whitespacesAndNewlines)
        let name = (nameRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard isValidSiteID(siteID) else {
            throw OPLCloudSyncError("invalid_site_id")
        }
        guard token.count >= 24 else {
            throw OPLCloudSyncError("invalid_device_token")
        }
        let devID = try ensureDeviceID(paths: paths)
        let finalName = name.isEmpty ? defaultDeviceDisplayName() : String(name.prefix(120))
        let configObj: [String: Any] = [
            "enabled": true,
            "origin": origin,
            "site_id": siteID,
            "name": finalName,
            "device_id": devID,
            "token": token,
            "auto_sections": true,
            "sections": [String: String](),
            "managed_subscriptions_mode": "local",
        ]
        try writeJSONAtomically(configObj, to: paths.siteSyncConfigURL)
        try? FileManager.default.removeItem(at: paths.siteSyncAppliedURL)
        return try await syncNow(paths: paths, force: true)
    }

    @discardableResult
    public static func syncNow(paths: AppGroupPaths, force: Bool = false) async throws -> OPLCloudSyncSummary {
        try paths.ensureDirectoryLayout()
        guard var cfg = loadJSONDictionary(at: paths.siteSyncConfigURL),
              (cfg["enabled"] as? Bool) == true,
              let origin = cfg["origin"] as? String,
              let siteID = cfg["site_id"] as? String,
              let token = cfg["token"] as? String,
              !token.isEmpty
        else {
            throw OPLCloudSyncError("site_sync_not_connected")
        }

        let validOrigin = try validateOrigin(origin)
        var applied = loadJSONDictionary(at: paths.siteSyncAppliedURL) ?? [:]
        var appliedRev = (applied["origin"] as? String == validOrigin && applied["site_id"] as? String == siteID)
            ? ((applied["revision"] as? Int) ?? 0)
            : 0
        var appliedPolicyRev = (applied["origin"] as? String == validOrigin && applied["site_id"] as? String == siteID)
            ? ((applied["policy_revision"] as? Int) ?? 0)
            : 0

        let subsState = loadJSONDictionary(at: paths.subscriptionsStateURL)
        let existingSources = (subsState?["sources"] as? [[String: Any]]) ?? []
        let localSubsMeta: [[String: Any]] = existingSources.compactMap { item in
            guard let id = (item["id"] as? String) ?? (item["section"] as? String), !id.isEmpty else { return nil }
            var meta: [String: Any] = [
                "id": id,
                "name": (item["name"] as? String) ?? id,
                "has_url": ((item["url"] as? String)?.isEmpty == false),
            ]
            if let alias = item["alias"] as? String, !alias.isEmpty { meta["alias"] = alias }
            if let ua = item["user_agent"] as? String, !ua.isEmpty { meta["user_agent"] = ua }
            if let resetDay = item["quota_reset_day"] as? Int, resetDay >= 1, resetDay <= 31 { meta["quota_reset_day"] = resetDay }
            if let nodeCount = item["node_count"] as? Int, nodeCount >= 0 { meta["node_count"] = nodeCount }
            return meta
        }

        let managedMode = (cfg["managed_subscriptions_mode"] as? String) ?? (appliedRev > 0 ? "cloud" : "local")
        let heartbeatBody: [String: Any] = [
            "site_id": siteID,
            "applied_revision": appliedRev,
            "applied_policy_revision": appliedPolicyRev,
            "mode": FileManager.default.fileExists(atPath: paths.policyURL.path) ? "netfleet" : "unknown",
            "route_units": [Any](),
            "services": [Any](),
            "egresses": [Any](),
            "business_groups": [Any](),
            "selection": [
                "automatic_egress_ids": [String](),
                "paused_egress_ids": [String](),
                "automation_paused": false,
            ],
            "traffic": [
                "upload_bps": 0,
                "download_bps": 0,
                "upload_bytes": 0,
                "download_bytes": 0,
            ],
            "local_subscriptions": localSubsMeta,
            "managed_subscriptions_mode": managedMode,
        ]

        let nowEpoch = Int64(Date().timeIntervalSince1970)
        let (hbStatus, hbObj): (Int, [String: Any])
        do {
            (hbStatus, hbObj) = try await requestJSON(
                method: "POST",
                origin: validOrigin,
                path: "/api/v1/agent/heartbeat",
                body: heartbeatBody,
                bearer: token
            )
        } catch {
            writeReceipt(ok: false, error: "heartbeat_failed", desiredRev: nil, desiredPolicyRev: nil, at: nowEpoch, to: paths)
            throw OPLCloudSyncError("cloud_unreachable")
        }

        guard hbStatus == 200, (hbObj["ok"] as? Bool) == true, let desiredRev = hbObj["desired_revision"] as? Int else {
            writeReceipt(ok: false, error: "heartbeat_failed", desiredRev: nil, desiredPolicyRev: nil, at: nowEpoch, to: paths)
            throw OPLCloudSyncError("heartbeat_failed")
        }
        let desiredPolicyRev = (hbObj["desired_policy_revision"] as? Int) ?? 0

        var subscriptionCount = existingSources.count
        if force || desiredRev != appliedRev {
            let (subStatus, subObj) = try await requestJSON(
                method: "GET",
                origin: validOrigin,
                path: "/api/v1/agent/subscriptions",
                body: nil,
                bearer: token
            )
            guard subStatus == 200, let cloudSubs = subObj["subscriptions"] as? [[String: Any]] else {
                writeReceipt(ok: false, error: "subscription_response_rejected", desiredRev: desiredRev, desiredPolicyRev: desiredPolicyRev, at: nowEpoch, to: paths)
                throw OPLCloudSyncError("subscription_response_rejected")
            }
            let authoritative = (subObj["authoritative"] as? Bool) ?? !cloudSubs.isEmpty
            subscriptionCount = try await applyCloudSubscriptions(cloudSubs, authoritative: authoritative, paths: paths)
            appliedRev = desiredRev
            applied = [
                "origin": validOrigin,
                "site_id": siteID,
                "revision": appliedRev,
                "policy_revision": appliedPolicyRev,
            ]
            try writeJSONAtomically(applied, to: paths.siteSyncAppliedURL)
            if authoritative && (cfg["managed_subscriptions_mode"] as? String) != "cloud" {
                cfg["managed_subscriptions_mode"] = "cloud"
                try writeJSONAtomically(cfg, to: paths.siteSyncConfigURL)
            }
        }

        var syncedSSIDs: [String] = []
        if let (polStatus, polObj) = try? await requestJSON(
            method: "GET",
            origin: validOrigin,
            path: "/api/v1/agent/policy",
            body: nil,
            bearer: token
        ), polStatus == 200 {
            if let incomingSSIDs = polObj["trusted_ssids"] as? [String], !incomingSSIDs.isEmpty {
                syncedSSIDs = mergeTrustedSSIDs(incomingSSIDs, paths: paths)
            }
            if desiredPolicyRev > 0,
               desiredPolicyRev != appliedPolicyRev,
               let fleetPolicy = polObj["policy"] as? [String: Any] {
                try mergeFleetPolicy(fleetPolicy, into: paths)
                appliedPolicyRev = desiredPolicyRev
                applied = [
                    "origin": validOrigin,
                    "site_id": siteID,
                    "revision": appliedRev,
                    "policy_revision": appliedPolicyRev,
                ]
                try writeJSONAtomically(applied, to: paths.siteSyncAppliedURL)
            }
        } else if desiredPolicyRev > 0 && desiredPolicyRev != appliedPolicyRev {
            writeReceipt(ok: false, error: "fleet_policy_apply_failed", desiredRev: desiredRev, desiredPolicyRev: desiredPolicyRev, at: nowEpoch, to: paths)
            throw OPLCloudSyncError("fleet_policy_apply_failed")
        }

        writeReceipt(ok: true, error: nil, desiredRev: desiredRev, desiredPolicyRev: desiredPolicyRev, at: nowEpoch, to: paths)
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
        return OPLCloudSyncSummary(
            desiredRevision: desiredRev,
            desiredPolicyRevision: desiredPolicyRev,
            subscriptionCount: subscriptionCount,
            trustedSSIDs: syncedSSIDs
        )
    }

    public static func disconnect(paths: AppGroupPaths) async {
        if let cfg = loadJSONDictionary(at: paths.siteSyncConfigURL),
           let origin = cfg["origin"] as? String,
           let token = cfg["token"] as? String,
           let validOrigin = try? validateOrigin(origin),
           !token.isEmpty {
            _ = try? await requestJSON(
                method: "POST",
                origin: validOrigin,
                path: "/api/v1/agent/unenroll",
                body: nil,
                bearer: token
            )
        }
        try? FileManager.default.removeItem(at: paths.siteSyncConfigURL)
        try? FileManager.default.removeItem(at: paths.siteSyncAppliedURL)
        try? FileManager.default.removeItem(at: paths.siteSyncReceiptURL)
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
    }

    public static func saveManualSubscription(
        paths: AppGroupPaths,
        id: String?,
        name: String,
        url urlString: String,
        userAgent: String?,
        quotaResetDay: Int?
    ) async throws {
        try paths.ensureDirectoryLayout()
        let cleanURL = urlString.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let url = URL(string: cleanURL),
              let scheme = url.scheme?.lowercased(),
              scheme == "https" || (allowLoopbackHTTP && scheme == "http" && (url.host?.lowercased() == "127.0.0.1" || url.host?.lowercased() == "localhost"))
        else {
            throw OPLCloudSyncError("invalid_subscription_url")
        }

        let section = MobileBundleImporter.sanitizeIdentifier(
            (id?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? id! : name)
        )
        let ua = (userAgent?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? userAgent! : "clash.meta")
        let (yamlData, response) = try await downloadSubscription(url: url, userAgent: ua)
        let yamlText = String(decoding: yamlData, as: UTF8.self)
        let nodes = MobileBundleImporter.extractProxyNodeNames(from: yamlText)
        guard !nodes.isEmpty else {
            throw OPLCloudSyncError("subscription_has_no_nodes")
        }
        let userinfo = MobileBundleImporter.headerValue("Subscription-Userinfo", in: response)
        var (quota, isBuyout) = MobileBundleImporter.parseSubscriptionUserinfo(userinfo)
        if let quotaResetDay, quotaResetDay >= 1, quotaResetDay <= 31 {
            quota["reset_day"] = quotaResetDay
        }
        let cacheURL = paths.subscriptionsDir.appendingPathComponent("\(section).yaml")
        try AppGroupPaths.writeAtomically(yamlData, to: cacheURL)
        let nowSec = Int64(Date().timeIntervalSince1970)
        let displayName = name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? section : name.trimmingCharacters(in: .whitespacesAndNewlines)
        var entry: [String: Any] = [
            "id": section,
            "section": section,
            "name": displayName,
            "url": cleanURL,
            "user_agent": ua,
            "enabled": true,
            "imported": false,
            "digest": MobileBundleImporter.sha256Hex(yamlData),
            "cache_path": cacheURL.path,
            "node_count": nodes.count,
            "quota": quota,
            "role": MobileBundleImporter.inferRole(id: section, nodeNames: nodes),
            "billing": isBuyout ? "buyout" : "subscription",
            "last_attempt": nowSec,
            "last_success": nowSec,
            "last_result": "updated",
        ]
        if let quotaResetDay, quotaResetDay >= 1, quotaResetDay <= 31 {
            entry["quota_reset_day"] = quotaResetDay
        }

        var existing = ((loadJSONDictionary(at: paths.subscriptionsStateURL)?["sources"] as? [[String: Any]]) ?? [])
            .filter { ($0["section"] as? String ?? $0["id"] as? String) != section }
        existing.append(entry)
        try writeSubscriptionsAndResynthesize(sources: existing, paths: paths)
    }

    public static func deleteManualSubscription(paths: AppGroupPaths, id: String) throws {
        try paths.ensureDirectoryLayout()
        let section = id.replacingOccurrences(of: "-", with: "_")
        let existing = ((loadJSONDictionary(at: paths.subscriptionsStateURL)?["sources"] as? [[String: Any]]) ?? [])
        let filtered = existing.filter {
            ($0["id"] as? String) != id && ($0["section"] as? String) != section && ($0["section"] as? String) != id
        }
        guard !filtered.isEmpty else {
            throw OPLCloudSyncError("last_provider_required")
        }
        try? FileManager.default.removeItem(at: paths.subscriptionsDir.appendingPathComponent("\(section).yaml"))
        try writeSubscriptionsAndResynthesize(sources: filtered, paths: paths)
    }

    public static func refreshLocalSubscriptions(paths: AppGroupPaths) async throws {
        try paths.ensureDirectoryLayout()
        let existing = (loadJSONDictionary(at: paths.subscriptionsStateURL)?["sources"] as? [[String: Any]]) ?? []
        guard !existing.isEmpty else {
            throw OPLCloudSyncError("subscription_required")
        }
        let nowSec = Int64(Date().timeIntervalSince1970)
        var updated: [[String: Any]] = []
        for var src in existing {
            guard (src["enabled"] as? Bool) ?? true,
                  let rawURL = src["url"] as? String,
                  let url = URL(string: rawURL),
                  let section = (src["section"] as? String) ?? (src["id"] as? String)
            else {
                updated.append(src)
                continue
            }
            let ua = (src["user_agent"] as? String) ?? "clash.meta"
            if let (yamlData, response) = try? await downloadSubscription(url: url, userAgent: ua) {
                let nodes = MobileBundleImporter.extractProxyNodeNames(from: String(decoding: yamlData, as: UTF8.self))
                if !nodes.isEmpty {
                    let cacheURL = paths.subscriptionsDir.appendingPathComponent("\(section).yaml")
                    try? AppGroupPaths.writeAtomically(yamlData, to: cacheURL)
                    let userinfo = MobileBundleImporter.headerValue("Subscription-Userinfo", in: response)
                    let (quota, isBuyout) = MobileBundleImporter.parseSubscriptionUserinfo(userinfo)
                    src["digest"] = MobileBundleImporter.sha256Hex(yamlData)
                    src["cache_path"] = cacheURL.path
                    src["node_count"] = nodes.count
                    src["quota"] = quota
                    src["billing"] = isBuyout ? "buyout" : "subscription"
                    src["last_success"] = nowSec
                    src["last_result"] = "updated"
                }
            }
            src["last_attempt"] = nowSec
            updated.append(src)
        }
        try writeSubscriptionsAndResynthesize(sources: updated, paths: paths)
    }

    // MARK: - Private helpers

    private static func applyCloudSubscriptions(
        _ cloudSubs: [[String: Any]],
        authoritative: Bool,
        paths: AppGroupPaths
    ) async throws -> Int {
        let nowSec = Int64(Date().timeIntervalSince1970)
        var sourcesJSON: [[String: Any]] = []
        var synthProviders: [(id: String, role: String, billing: String, quota: [String: Any], nodeNames: [String])] = []
        let existingList = (loadJSONDictionary(at: paths.subscriptionsStateURL)?["sources"] as? [[String: Any]]) ?? []
        var existingBySection: [String: [String: Any]] = [:]
        for old in existingList {
            if let sec = (old["section"] as? String) ?? (old["id"] as? String), !sec.isEmpty {
                existingBySection[sec] = old
            }
        }

        for item in cloudSubs {
            guard let rawID = item["id"] as? String,
                  let rawURL = item["url"] as? String,
                  let subURL = URL(string: rawURL)
            else { continue }
            let section = MobileBundleImporter.sanitizeIdentifier(rawID.replacingOccurrences(of: "-", with: "_"))
            let name = (item["name"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? section
            let alias = item["alias"] as? String
            let ua = (item["user_agent"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
            let userAgent = (ua?.isEmpty == false) ? ua! : "clash.meta"
            let resetDay = item["quota_reset_day"] as? Int
            let explicitRole = item["role"] as? String

            let yamlData: Data
            let response: HTTPURLResponse
            var usedFallbackCache = false
            do {
                (yamlData, response) = try await downloadSubscription(url: subURL, userAgent: userAgent)
            } catch {
                let fallbackURL = paths.subscriptionsDir.appendingPathComponent("\(section).yaml")
                guard let cachedData = try? Data(contentsOf: fallbackURL), !cachedData.isEmpty,
                      let fallbackResp = HTTPURLResponse(url: subURL, statusCode: 200, httpVersion: nil, headerFields: nil)
                else {
                    continue
                }
                yamlData = cachedData
                response = fallbackResp
                usedFallbackCache = true
            }
            let yamlText = String(decoding: yamlData, as: UTF8.self)
            let nodes = MobileBundleImporter.extractProxyNodeNames(from: yamlText)

            let prevEntry = existingBySection[section]
            var quota: [String: Any]
            let billing: String
            if usedFallbackCache {
                quota = (prevEntry?["quota"] as? [String: Any]) ?? ["state": "unknown"]
                billing = (prevEntry?["billing"] as? String) ?? "subscription"
            } else {
                let userinfo = MobileBundleImporter.headerValue("Subscription-Userinfo", in: response)
                let (parsedQuota, isBuyout) = MobileBundleImporter.parseSubscriptionUserinfo(userinfo)
                quota = parsedQuota
                billing = isBuyout ? "buyout" : "subscription"
            }
            if let resetDay, resetDay >= 1, resetDay <= 31 {
                quota["reset_day"] = resetDay
            }
            let role = (explicitRole == "primary" || explicitRole == "reserve")
                ? explicitRole!
                : MobileBundleImporter.inferRole(id: section, nodeNames: nodes)

            let cacheURL = paths.subscriptionsDir.appendingPathComponent("\(section).yaml")
            if !usedFallbackCache {
                try AppGroupPaths.writeAtomically(yamlData, to: cacheURL)
            }

            var entry: [String: Any] = [
                "id": section,
                "section": section,
                "name": name,
                "url": rawURL,
                "user_agent": userAgent,
                "enabled": true,
                "imported": false,
                "digest": MobileBundleImporter.sha256Hex(yamlData),
                "cache_path": cacheURL.path,
                "node_count": nodes.count,
                "quota": quota,
                "role": role,
                "billing": billing,
                "last_attempt": nowSec,
                "last_result": usedFallbackCache ? "update_failed" : "updated",
            ]
            if usedFallbackCache {
                if let prevSuccess = prevEntry?["last_success"] {
                    entry["last_success"] = prevSuccess
                }
            } else {
                entry["last_success"] = nowSec
            }
            if let alias, !alias.isEmpty { entry["alias"] = alias }
            if let infoURL = item["info_url"] as? String, !infoURL.isEmpty { entry["info_url"] = infoURL }
            if let resetDay, resetDay >= 1, resetDay <= 31 { entry["quota_reset_day"] = resetDay }
            sourcesJSON.append(entry)
            synthProviders.append((section, role, billing, quota, nodes))
        }

        if !cloudSubs.isEmpty && !synthProviders.contains(where: { !$0.4.isEmpty }) {
            throw OPLCloudSyncError("no_valid_subscription_nodes")
        }

        var mergedSources = sourcesJSON
        if !authoritative {
            let newSections = Set(sourcesJSON.compactMap { $0["section"] as? String })
            let existing = (loadJSONDictionary(at: paths.subscriptionsStateURL)?["sources"] as? [[String: Any]]) ?? []
            for old in existing {
                if let sec = (old["section"] as? String) ?? (old["id"] as? String), !newSections.contains(sec) {
                    mergedSources.append(old)
                }
            }
        }

        try writeJSONAtomically(["sources": mergedSources, "updated_at": nowSec], to: paths.subscriptionsStateURL)
        if !synthProviders.isEmpty {
            try MobileBundleImporter.synthesizeOfflinePolicyJSON(providers: synthProviders, into: paths)
        }
        return mergedSources.count
    }

    private static func writeSubscriptionsAndResynthesize(sources: [[String: Any]], paths: AppGroupPaths) throws {
        let nowSec = Int64(Date().timeIntervalSince1970)
        try writeJSONAtomically(["sources": sources, "updated_at": nowSec], to: paths.subscriptionsStateURL)
        var synthProviders: [(id: String, role: String, billing: String, quota: [String: Any], nodeNames: [String])] = []
        for src in sources where ((src["enabled"] as? Bool) ?? true) {
            guard let section = (src["section"] as? String) ?? (src["id"] as? String),
                  let cachePath = src["cache_path"] as? String,
                  let data = try? Data(contentsOf: URL(fileURLWithPath: cachePath))
            else { continue }
            let nodes = MobileBundleImporter.extractProxyNodeNames(from: String(decoding: data, as: UTF8.self))
            guard !nodes.isEmpty else { continue }
            let role = (src["role"] as? String) ?? MobileBundleImporter.inferRole(id: section, nodeNames: nodes)
            let billing = (src["billing"] as? String) ?? "subscription"
            let quota = (src["quota"] as? [String: Any]) ?? ["state": "unknown"]
            synthProviders.append((section, role, billing, quota, nodes))
        }
        if !synthProviders.isEmpty {
            try MobileBundleImporter.synthesizeOfflinePolicyJSON(providers: synthProviders, into: paths)
        }
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
    }

    private static func mergeTrustedSSIDs(_ incoming: [String], paths: AppGroupPaths) -> [String] {
        var spec = OnDemandRuleBuilder.loadSpec(from: paths)
        var seen = Set(spec.normalizedTrustedSSIDs)
        var merged = spec.normalizedTrustedSSIDs
        for raw in incoming {
            let clean = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !clean.isEmpty && !seen.contains(clean) {
                seen.insert(clean)
                merged.append(clean)
            }
        }
        if merged != spec.trustedWiFiSSIDs {
            spec.trustedWiFiSSIDs = merged
            try? OnDemandRuleBuilder.saveSpec(spec, to: paths)
        }
        return merged
    }

    private static func mergeFleetPolicy(_ fp: [String: Any], into paths: AppGroupPaths) throws {
        guard var doc = loadJSONDictionary(at: paths.policyURL) else { return }
        if let incomingEgresses = fp["egresses"] as? [String: [String: Any]] {
            var egresses = (doc["egresses"] as? [String: [String: Any]]) ?? [:]
            for (id, inc) in incomingEgresses {
                var eg = egresses[id] ?? [:]
                if let name = inc["display_name"] as? String { eg["display_name"] = name }
                if let order = inc["display_order"] as? Int { eg["display_order"] = order }
                if let enabled = inc["enabled"] as? Bool { eg["enabled"] = enabled }
                if let mode = inc["mode"] as? String { eg["mode"] = mode }
                if let fb = inc["fallback_egress"] as? String { eg["fallback_egress"] = fb }
                var scope = (eg["scope"] as? [String: Any]) ?? [:]
                var regions = (scope["regions"] as? [String: Any]) ?? [:]
                if let allow = inc["allow_regions"] as? [String] { regions["allow"] = allow }
                if let exclude = inc["exclude_regions"] as? [String] { regions["exclude"] = exclude }
                scope["regions"] = regions
                eg["scope"] = scope
                egresses[id] = eg
            }
            doc["egresses"] = egresses
        }
        if let customServices = fp["custom_services"] {
            doc["custom_services"] = customServices
        }
        if let serviceOverrides = fp["service_overrides"] {
            doc["service_overrides"] = serviceOverrides
        }
        if let routingRules = fp["routing_rules"] {
            doc["routing_rules"] = routingRules
        }
        try writeJSONAtomically(doc, to: paths.policyURL)
    }

    private static func downloadSubscription(url: URL, userAgent: String) async throws -> (Data, HTTPURLResponse) {
        let scheme = url.scheme?.lowercased() ?? ""
        let host = url.host?.lowercased() ?? ""
        let allowed = scheme == "https" || (allowLoopbackHTTP && scheme == "http" && (host == "127.0.0.1" || host == "localhost" || host == "::1"))
        guard allowed else {
            throw OPLCloudSyncError("invalid_subscription_url")
        }
        var req = URLRequest(url: url)
        req.timeoutInterval = 25
        req.setValue(userAgent, forHTTPHeaderField: "User-Agent")
        let (data, resp) = try await URLSession.shared.data(for: req)
        guard let http = resp as? HTTPURLResponse, (200..<300).contains(http.statusCode) else {
            throw OPLCloudSyncError("subscription_download_failed")
        }
        return (data, http)
    }

    private static func requestJSON(
        method: String,
        origin: String,
        path: String,
        body: [String: Any]?,
        bearer: String?
    ) async throws -> (Int, [String: Any]) {
        guard let url = URL(string: origin + path) else {
            throw OPLCloudSyncError("invalid_cloud_origin")
        }
        var req = URLRequest(url: url)
        req.httpMethod = method
        req.timeoutInterval = 20
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if let bearer, !bearer.isEmpty {
            req.setValue("Bearer \(bearer)", forHTTPHeaderField: "Authorization")
        }
        if let body {
            req.setValue("application/json", forHTTPHeaderField: "Content-Type")
            req.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let (data, resp) = try await URLSession.shared.data(for: req)
        guard let http = resp as? HTTPURLResponse else {
            throw OPLCloudSyncError("cloud_unreachable")
        }
        let obj = (try? JSONSerialization.jsonObject(with: data) as? [String: Any]) ?? [:]
        return (http.statusCode, obj)
    }

    private static func writeReceipt(
        ok: Bool,
        error: String?,
        desiredRev: Int?,
        desiredPolicyRev: Int?,
        at unixSec: Int64,
        to paths: AppGroupPaths
    ) {
        var obj: [String: Any] = [
            "ok": ok,
            "attempted_at": unixSec,
        ]
        if let error, !error.isEmpty { obj["error"] = error }
        if let desiredRev { obj["desired_revision"] = desiredRev }
        if let desiredPolicyRev { obj["desired_policy_revision"] = desiredPolicyRev }
        try? writeJSONAtomically(obj, to: paths.siteSyncReceiptURL)
    }

    private static func isValidSiteID(_ siteID: String) -> Bool {
        guard !siteID.isEmpty, siteID.count <= 64 else { return false }
        return siteID.allSatisfy { ch in
            ch.isASCII && (ch.isLowercase || ch.isNumber || ch == "-")
        } && siteID.first?.isASCII == true && (siteID.first!.isLowercase || siteID.first!.isNumber)
    }

    private static func loadJSONDictionary(at url: URL) -> [String: Any]? {
        guard FileManager.default.fileExists(atPath: url.path),
              let data = try? AppGroupPaths.readCoordinated(from: url),
              let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any]
        else {
            return nil
        }
        return obj
    }

    private static func writeJSONAtomically(_ obj: [String: Any], to url: URL) throws {
        let raw = try JSONSerialization.data(withJSONObject: obj, options: [.prettyPrinted, .sortedKeys])
        try AppGroupPaths.writeAtomically(raw, to: url)
    }
}

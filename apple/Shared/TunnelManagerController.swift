import Combine
import Foundation
import NetworkExtension

@MainActor
public final class TunnelManagerController: ObservableObject {
    @Published public private(set) var connectionStatus: NEVPNStatus = .invalid
    @Published public private(set) var isInstalled: Bool = false
    @Published public private(set) var isBusy: Bool = false
    @Published public private(set) var lastError: String?
    @Published public var bannerNotice: String?

    @Published public private(set) var latestStatusJSON: String = "{}"
    @Published public private(set) var statusProjection: StatusProjection = StatusProjection()
    @Published public private(set) var cloudStatus: CloudStatusProjection = CloudStatusProjection()
    @Published public private(set) var recentEvents: [DecisionEventItem] = []
    @Published public private(set) var latestJetsam: JetsamSnapshot?
    @Published public private(set) var mobileBundleReceipt: MobileBundleReceipt?
    @Published public private(set) var telemetryRevision: UInt64 = 0

    @Published public var onDemandSpec: OnDemandPolicySpec
    @Published public var macConvergence: MacConvergenceConfig
    @Published public private(set) var macLegacyInspection: MacLegacyRuntimeInspection

    public let appGroupPaths: AppGroupPaths
    private var manager: NETunnelProviderManager?
    private var vpnStatusObserver: NSObjectProtocol?
    private var darwinTelemetryToken: UUID?
    private var lastLiveRefreshAt: Date?
    private var lastForegroundCloudSyncAt: Date?

    public init(appGroupPaths: AppGroupPaths = AppGroupPaths()) {
        self.appGroupPaths = appGroupPaths
        try? appGroupPaths.ensureDirectoryLayout()
        self.onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroupPaths)
        self.macConvergence = MacEngineConvergenceManager.loadConfig(from: appGroupPaths)
        self.macLegacyInspection = MacEngineConvergenceManager.inspectLegacyDesktopState()
        self.mobileBundleReceipt = MobileBundleImporter.loadReceipt(from: appGroupPaths)
        hydrateCachedSnapshotsFromAppGroup()
        installObservers()
    }

    deinit {
        if let vpnStatusObserver {
            NotificationCenter.default.removeObserver(vpnStatusObserver)
        }
        if let darwinTelemetryToken {
            DarwinNotifyBus.shared.removeObserver(
                name: NetFleetAppleConstants.darwinTelemetryUpdatedNotification,
                token: darwinTelemetryToken
            )
        }
    }

    public var isTunnelConnected: Bool {
        connectionStatus == .connected
    }

    public func clearNotice() {
        bannerNotice = nil
        lastError = nil
    }

    public func refreshFromAppGroup() {
        onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroupPaths)
        hydrateCachedSnapshotsFromAppGroup()
    }

    public func updateOnDemandPolicy(enabled: Bool, trustedSSIDs: [String]) async throws {
        isBusy = true
        defer { isBusy = false }
        var seen = Set<String>()
        var cleaned: [String] = []
        for raw in trustedSSIDs {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty && !seen.contains(trimmed) {
                seen.insert(trimmed)
                cleaned.append(trimmed)
            }
        }
        onDemandSpec.enabled = enabled
        onDemandSpec.trustedWiFiSSIDs = cleaned
        try OnDemandRuleBuilder.saveSpec(onDemandSpec, to: appGroupPaths)
        if isInstalled {
            await installOrUpdateConfiguration()
        } else {
            DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
            hydrateCachedSnapshotsFromAppGroup()
        }
        if let err = lastError, !err.isEmpty {
            throw NSError(domain: "OPLNetFleet", code: 1, userInfo: [NSLocalizedDescriptionKey: err])
        }
    }

    public func dispatchTunnelAPI(method: String, path: String, body: Data? = nil) async throws -> Data {
        guard let session = activeConnectedSession else {
            throw AppGroupIPCError.tunnelNotConnected
        }
        let reply = try await TunnelSessionIPCClient.send(
            IPCRequestEnvelope(command: .dispatchAPI, method: method, path: path, body: body),
            via: session
        )
        if let jetsam = reply.jetsam { latestJetsam = jetsam }
        return reply.decodedPayload
    }

    public func reloadFromPreferences() async {
        isBusy = true
        defer { isBusy = false }
        refreshMacLegacyInspection()
        do {
            let managers = try await NETunnelProviderManager.loadAllFromPreferences()
            let targetBundleID = NetFleetAppleConstants.resolvedTunnelBundleIdentifier()
            let matched = managers.first { candidate in
                (candidate.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == targetBundleID
            } ?? managers.first
            self.manager = matched
            self.isInstalled = (matched != nil)
            self.connectionStatus = matched?.connection.status ?? .disconnected
            self.lastError = nil
            if connectionStatus == .connected {
                await refreshLiveStatus()
            } else {
                hydrateCachedSnapshotsFromAppGroup()
            }
        } catch {
            self.lastError = error.localizedDescription
            hydrateCachedSnapshotsFromAppGroup()
        }
    }

    public func installOrUpdateConfiguration(preservePausedOnDemand: Bool = false) async {
        isBusy = true
        defer { isBusy = false }
        do {
            try appGroupPaths.ensureDirectoryLayout()
            try OnDemandRuleBuilder.saveSpec(onDemandSpec, to: appGroupPaths)
            try MacEngineConvergenceManager.saveConfig(macConvergence, to: appGroupPaths)

            let managers = try await NETunnelProviderManager.loadAllFromPreferences()
            let targetBundleID = NetFleetAppleConstants.resolvedTunnelBundleIdentifier()
            let matched = managers.first { candidate in
                (candidate.protocolConfiguration as? NETunnelProviderProtocol)?.providerBundleIdentifier == targetBundleID
            }
            let keepPaused: Bool
            if preservePausedOnDemand,
               let matched,
               !matched.isOnDemandEnabled,
               matched.connection.status == .disconnected {
                keepPaused = true
            } else {
                keepPaused = false
            }
            let target = matched ?? NETunnelProviderManager()

            let proto = (target.protocolConfiguration as? NETunnelProviderProtocol) ?? NETunnelProviderProtocol()
            proto.providerBundleIdentifier = targetBundleID
            proto.serverAddress = "OPL NetFleet Embedded Mihomo"
            proto.providerConfiguration = [
                "app_group_id": NetFleetAppleConstants.appGroupIdentifier,
                "profile_kind": NetFleetAppleConstants.runtimeProfileKind,
            ]
            proto.disconnectOnSleep = false

            target.protocolConfiguration = proto
            target.localizedDescription = "OPL NetFleet"
            target.onDemandRules = OnDemandRuleBuilder.buildRules(from: onDemandSpec)
            #if os(macOS)
            let allowNE = (macConvergence.backendMode == .networkExtension)
            target.isOnDemandEnabled = allowNE && onDemandSpec.enabled && !keepPaused
            target.isEnabled = allowNE
            #else
            target.isOnDemandEnabled = onDemandSpec.enabled && !keepPaused
            target.isEnabled = true
            #endif

            try await target.saveToPreferences()
            try await target.loadFromPreferences()

            self.manager = target
            self.isInstalled = true
            self.connectionStatus = target.connection.status
            self.lastError = nil
            self.bannerNotice = "已将隧道与按需 Wi-Fi 旁路策略同步至系统网络设置。"
            DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
        } catch {
            self.lastError = error.localizedDescription
        }
    }

    public func startTunnel() async {
        #if os(macOS)
        refreshMacLegacyInspection()
        if macConvergence.backendMode == .legacyHelperDaemon {
            lastError = "当前处于「传统 Helper 守护进程兼容模式」，请先在「网络与系统」中切换为单进程 NetworkExtension 架构后再启动扩展隧道。"
            return
        }
        if let pid = macLegacyInspection.activeDaemonPID {
            lastError = "检测到旧版桌面守护进程仍在运行 (PID \(pid))，请先退出旧版守护进程以避免双 TUN 与端口冲突。"
            return
        }
        #endif

        if manager == nil {
            await installOrUpdateConfiguration()
        } else if let manager {
            manager.onDemandRules = OnDemandRuleBuilder.buildRules(from: onDemandSpec)
            #if os(macOS)
            let desiredOnDemand = (macConvergence.backendMode == .networkExtension) && onDemandSpec.enabled
            #else
            let desiredOnDemand = onDemandSpec.enabled
            #endif
            manager.isOnDemandEnabled = desiredOnDemand
            manager.isEnabled = true
            do {
                try await manager.saveToPreferences()
                try await manager.loadFromPreferences()
            } catch {
                lastError = error.localizedDescription
                return
            }
        }
        guard let manager else { return }
        do {
            try (manager.connection as? NETunnelProviderSession)?.startTunnel(options: nil)
            lastError = nil
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func stopTunnel() async {
        if let manager, manager.isOnDemandEnabled {
            manager.isOnDemandEnabled = false
            try? await manager.saveToPreferences()
            try? await manager.loadFromPreferences()
        }
        (manager?.connection as? NETunnelProviderSession)?.stopTunnel()
    }

    public func fetchCurrentWiFiSSID() async -> String? {
        #if os(iOS)
        return await withCheckedContinuation { continuation in
            NEHotspotNetwork.fetchCurrent { network in
                let ssid = network?.ssid.trimmingCharacters(in: .whitespacesAndNewlines)
                continuation.resume(returning: (ssid?.isEmpty == false) ? ssid : nil)
            }
        }
        #else
        return nil
        #endif
    }

    public func refreshLiveStatusIfStale(maxAge: TimeInterval = 3.0) async {
        guard connectionStatus == .connected else { return }
        if let lastLiveRefreshAt, Date().timeIntervalSince(lastLiveRefreshAt) < maxAge {
            return
        }
        await refreshLiveStatus()
    }

    public func refreshLiveStatus() async {
        mobileBundleReceipt = MobileBundleImporter.loadReceipt(from: appGroupPaths)
        guard let session = activeConnectedSession else {
            hydrateCachedSnapshotsFromAppGroup()
            return
        }
        do {
            async let statusReply = TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "GET", path: "/v1/status"),
                via: session
            )
            async let cloudReply = TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "GET", path: "/v1/cloud"),
                via: session
            )
            async let eventsReply = TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "GET", path: "/v1/events"),
                via: session
            )

            let s = try await statusReply
            latestStatusJSON = s.decodedUTF8String
            if let jetsam = s.jetsam { latestJetsam = jetsam }
            if let decoded = LocalAppGroupProjector.decodeStatusPayload(s.decodedPayload) {
                statusProjection = decoded
            }

            if let c = try? await cloudReply,
               let env = try? JSONDecoder().decode(ControlAPIEnvelope<CloudStatusProjection>.self, from: c.decodedPayload),
               let cloud = env.result {
                cloudStatus = cloud
            }

            if let e = try? await eventsReply,
               let env = try? JSONDecoder().decode(ControlAPIEnvelope<EventsProjection>.self, from: e.decodedPayload),
               let evSnap = env.result {
                recentEvents = Array(evSnap.events.suffix(40).reversed())
            }
            lastError = nil
            lastLiveRefreshAt = Date()
            try? FileManager.default.removeItem(at: appGroupPaths.lastTunnelErrorURL)
            telemetryRevision &+= 1
        } catch {
            lastError = error.localizedDescription
            hydrateCachedSnapshotsFromAppGroup()
        }
    }

    public func selectEgressRegion(egressID: String, regionID: String?) async {
        isBusy = true
        defer { isBusy = false }

        if let session = activeConnectedSession {
            do {
                let path: String
                let bodyObj: [String: Any]
                if let regionID, !regionID.isEmpty {
                    path = "/v1/egresses/\(egressID)/select"
                    bodyObj = ["region": regionID, "reconnect": true]
                } else {
                    path = "/v1/egresses/\(egressID)/auto"
                    bodyObj = ["reconnect": true]
                }
                let body = try JSONSerialization.data(withJSONObject: bodyObj)
                let reply = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: path, body: body),
                    via: session
                )
                if let jetsam = reply.jetsam { latestJetsam = jetsam }
                lastError = nil
                await refreshLiveStatus()
                return
            } catch {
                lastError = error.localizedDescription
                return
            }
        }

        do {
            try LocalAppGroupProjector.applyOfflineEgressSelection(
                egressID: egressID,
                regionID: regionID,
                to: appGroupPaths
            )
            DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
            hydrateCachedSnapshotsFromAppGroup()
            lastError = nil
            bannerNotice = "已更新出口选路配置（当前隧道未激活，下次自动拉起时即刻生效）。"
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func mutateServiceCard(serviceID: String, payload: ServiceCardMutationPayload) async {
        isBusy = true
        defer { isBusy = false }

        if let session = activeConnectedSession {
            do {
                let body = try JSONEncoder().encode(payload)
                let reply = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(
                        command: .dispatchAPI,
                        method: "POST",
                        path: "/v1/service-cards/\(serviceID)",
                        body: body
                    ),
                    via: session
                )
                if let jetsam = reply.jetsam { latestJetsam = jetsam }
                lastError = nil
                bannerNotice = "业务分流卡片「\(serviceID)」已热更新生效。"
                await refreshLiveStatus()
                return
            } catch {
                lastError = error.localizedDescription
                return
            }
        }

        do {
            try LocalAppGroupProjector.applyOfflineServiceCardMutation(
                serviceID: serviceID,
                payload: payload,
                to: appGroupPaths
            )
            DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
            hydrateCachedSnapshotsFromAppGroup()
            lastError = nil
            bannerNotice = "业务分流卡片「\(serviceID)」已写入 App Group 共享策略。"
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func importMobileBundle(urlString: String) async {
        isBusy = true
        defer { isBusy = false }
        do {
            let receipt = try await MobileBundleImporter.importAndStageBundle(
                rawURLString: urlString,
                into: appGroupPaths
            )
            self.mobileBundleReceipt = receipt

            if !receipt.bypassSSIDs.isEmpty {
                var merged = onDemandSpec.normalizedTrustedSSIDs
                for ssid in receipt.bypassSSIDs where !merged.contains(ssid) {
                    merged.append(ssid)
                }
                if merged != onDemandSpec.trustedWiFiSSIDs {
                    onDemandSpec.trustedWiFiSSIDs = merged
                    try? OnDemandRuleBuilder.saveSpec(onDemandSpec, to: appGroupPaths)
                    if isInstalled {
                        await installOrUpdateConfiguration(preservePausedOnDemand: true)
                    }
                }
            }

            if let session = activeConnectedSession {
                let synthReq: [String: Any] = [
                    "provider_roles": receipt.providerRoles,
                    "provider_billing": receipt.providerBilling,
                    "allowed_ids": receipt.grantedProviders,
                    "authoritative": true,
                ]
                let body = try JSONSerialization.data(withJSONObject: synthReq)
                let reply = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/apple/synthesize", body: body),
                    via: session
                )
                if let jetsam = reply.jetsam { latestJetsam = jetsam }
                await refreshLiveStatus()
            } else {
                DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
                hydrateCachedSnapshotsFromAppGroup()
            }

            lastError = nil
            bannerNotice = "已导入「\(receipt.profileTitle)」：共 \(receipt.grantedProviders.count) 个授权源、\(receipt.totalNodeCount) 个节点。"
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func refreshImportedMobileBundle() async {
        guard let url = mobileBundleReceipt?.subscribedURL, !url.isEmpty else {
            lastError = "尚未导入 OPL Cloud 选择性移动合成订阅。"
            return
        }
        await importMobileBundle(urlString: url)
    }

    public func handleIncomingURL(_ url: URL) async {
        guard url.scheme?.lowercased() == NetFleetAppleConstants.urlScheme else { return }
        await importMobileBundle(urlString: url.absoluteString)
    }

    @discardableResult
    public func performCloudEnroll(
        origin: String? = nil,
        cloudOrigin: String? = nil,
        email: String? = nil,
        password: String? = nil,
        totpCode: String? = nil,
        grantToken: String? = nil,
        siteID: String? = nil,
        deviceName: String? = nil
    ) async throws -> OPLCloudEnrollResponse {
        isBusy = true
        defer { isBusy = false }
        let res = try await OPLCloudSyncClient.enroll(
            origin: origin,
            cloudOrigin: cloudOrigin,
            email: email,
            password: password,
            totpCode: totpCode,
            grantToken: grantToken,
            siteID: siteID,
            deviceName: deviceName,
            paths: appGroupPaths
        )
        onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroupPaths)
        if isInstalled && !res.trustedSSIDs.isEmpty {
            await installOrUpdateConfiguration(preservePausedOnDemand: true)
        }
        if let session = activeConnectedSession {
            _ = try? await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .reconcile),
                via: session
            )
            _ = try? await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/sync"),
                via: session
            )
            await refreshLiveStatus()
        } else {
            hydrateCachedSnapshotsFromAppGroup()
        }
        lastError = nil
        bannerNotice = "已接入 OPL Cloud（\(res.name)），同步 \(res.subscriptionCount) 份订阅。"
        return res
    }

    public func performCloudBind(origin: String, siteID: String, deviceName: String?, deviceToken: String) async throws -> OPLCloudSyncSummary {
        isBusy = true
        defer { isBusy = false }
        let summary = try await OPLCloudSyncClient.bind(
            origin: origin,
            siteID: siteID,
            name: deviceName,
            deviceToken: deviceToken,
            paths: appGroupPaths
        )
        onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroupPaths)
        if isInstalled && !summary.trustedSSIDs.isEmpty {
            await installOrUpdateConfiguration(preservePausedOnDemand: true)
        }
        if let session = activeConnectedSession {
            _ = try? await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .reconcile),
                via: session
            )
            _ = try? await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/sync"),
                via: session
            )
            await refreshLiveStatus()
        } else {
            hydrateCachedSnapshotsFromAppGroup()
        }
        lastError = nil
        bannerNotice = "已绑定 OPL Cloud 站点设备令牌。"
        return summary
    }

    public func performCloudSync() async throws -> OPLCloudSyncSummary {
        isBusy = true
        defer { isBusy = false }
        let summary = try await OPLCloudSyncClient.syncNow(paths: appGroupPaths, force: true)
        onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroupPaths)
        if isInstalled && !summary.trustedSSIDs.isEmpty {
            await installOrUpdateConfiguration(preservePausedOnDemand: true)
        }
        if let session = activeConnectedSession {
            _ = try? await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .reconcile),
                via: session
            )
            await refreshLiveStatus()
        } else {
            hydrateCachedSnapshotsFromAppGroup()
        }
        lastError = nil
        bannerNotice = "已完成 OPL Cloud 同步（\(summary.subscriptionCount) 份订阅）。"
        return summary
    }

    public func enrollCloudWithGrantToken(origin: String, grantToken: String, siteID: String, deviceName: String) async {
        do {
            _ = try await performCloudEnroll(
                origin: origin,
                grantToken: grantToken,
                siteID: siteID,
                deviceName: deviceName
            )
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func bindCloudDeviceToken(origin: String, siteID: String, deviceName: String, deviceToken: String) async {
        do {
            _ = try await performCloudBind(
                origin: origin,
                siteID: siteID,
                deviceName: deviceName,
                deviceToken: deviceToken
            )
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func syncCloudHeartbeatIfDisconnected(minInterval: TimeInterval = 50.0) async {
        guard activeConnectedSession == nil else { return }
        refreshFromAppGroup()
        guard cloudStatus.connected else { return }
        let now = Date()
        if let lastForegroundCloudSyncAt, now.timeIntervalSince(lastForegroundCloudSyncAt) < minInterval {
            return
        }
        lastForegroundCloudSyncAt = now
        _ = try? await OPLCloudSyncClient.syncNow(paths: appGroupPaths, force: false)
        hydrateCachedSnapshotsFromAppGroup()
    }

    public func refreshSubscriptionsLive() async throws -> String {
        if let session = activeConnectedSession {
            isBusy = true
            defer { isBusy = false }
            if cloudStatus.connected {
                let beforeAppliedRev = cloudStatus.appliedRevision
                let reply = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/sync"),
                    via: session
                )
                try validateDispatchEnvelope(reply.decodedPayload)
                lastForegroundCloudSyncAt = Date()
                await refreshLiveStatus()
                if cloudStatus.appliedRevision == beforeAppliedRev {
                    let forceBody = try JSONSerialization.data(withJSONObject: ["force": true])
                    let refreshReply = try await TunnelSessionIPCClient.send(
                        IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/subscriptions/refresh", body: forceBody),
                        via: session
                    )
                    try validateDispatchEnvelope(refreshReply.decodedPayload)
                    let synthReply = try await TunnelSessionIPCClient.send(
                        IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/apple/synthesize"),
                        via: session
                    )
                    try validateDispatchEnvelope(synthReply.decodedPayload)
                    await refreshLiveStatus()
                }
                lastError = nil
                let msg = "已通过运行中隧道同步 OPL Cloud 订阅与策略。"
                bannerNotice = msg
                return msg
            }
            let forceBody = try JSONSerialization.data(withJSONObject: ["force": true])
            let refreshReply = try await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/subscriptions/refresh", body: forceBody),
                via: session
            )
            try validateDispatchEnvelope(refreshReply.decodedPayload)
            let synthReply = try await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/apple/synthesize"),
                via: session
            )
            try validateDispatchEnvelope(synthReply.decodedPayload)
            await refreshLiveStatus()
            lastError = nil
            let msg = "已更新订阅并重新探测优选节点。"
            bannerNotice = msg
            return msg
        }
        if cloudStatus.connected {
            let summary = try await performCloudSync()
            return "已从 OPL Cloud 更新订阅与策略（\(summary.subscriptionCount) 份订阅）。"
        }
        try await OPLCloudSyncClient.refreshLocalSubscriptions(paths: appGroupPaths)
        refreshFromAppGroup()
        return "已更新本地订阅来源并刷新策略。"
    }

    private func validateDispatchEnvelope(_ data: Data) throws {
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            return
        }
        if let ok = obj["ok"] as? Bool, !ok {
            let errMsg = (obj["error"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines)
            throw NSError(
                domain: "OPLNetFleet",
                code: 2,
                userInfo: [NSLocalizedDescriptionKey: (errMsg?.isEmpty == false) ? errMsg! : "ipc_command_failed"]
            )
        }
    }

    public func syncCloudNow() async {
        if let session = activeConnectedSession {
            isBusy = true
            defer { isBusy = false }
            do {
                let reply = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/sync"),
                    via: session
                )
                try validateDispatchEnvelope(reply.decodedPayload)
                lastForegroundCloudSyncAt = Date()
                lastError = nil
                bannerNotice = "已完成 OPL Cloud 心跳与策略双向同步。"
                await refreshLiveStatus()
                return
            } catch {
                lastError = error.localizedDescription
                return
            }
        }
        do {
            _ = try await performCloudSync()
            lastForegroundCloudSyncAt = Date()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func adoptLocalSubscriptionsToCloud() async {
        guard let session = activeConnectedSession else {
            lastError = "请先启动隧道扩展，再将本地订阅纳管至 OPL Cloud。"
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            _ = try await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/adopt"),
                via: session
            )
            bannerNotice = "已将本地缓存订阅上传纳管至 OPL Cloud 资源池。"
            await refreshLiveStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func disconnectCloud() async {
        isBusy = true
        defer { isBusy = false }
        if let session = activeConnectedSession {
            do {
                _ = try await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .dispatchAPI, method: "POST", path: "/v1/cloud/disconnect"),
                    via: session
                )
                bannerNotice = "已解除当前设备与 OPL Cloud 站点的绑定。"
                await refreshLiveStatus()
                return
            } catch {
                lastError = error.localizedDescription
                return
            }
        }
        await OPLCloudSyncClient.disconnect(paths: appGroupPaths)
        hydrateCachedSnapshotsFromAppGroup()
        lastError = nil
        bannerNotice = "已清除本地 OPL Cloud 站点绑定凭证。"
    }

    public func triggerProbeAndSelect(targetEgress: String = "") async {
        guard let session = activeConnectedSession else {
            lastError = "隧道扩展未处于运行状态，无法执行实时节点延迟探测。"
            return
        }
        isBusy = true
        defer { isBusy = false }
        do {
            let reply = try await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .probeAndSelect, targetEgress: targetEgress),
                via: session
            )
            if let jetsam = reply.jetsam { latestJetsam = jetsam }
            bannerNotice = targetEgress.isEmpty ? "已完成全出口六桶延迟探测与自动选优。" : "已完成出口「\(targetEgress)」节点探测与优选。"
            await refreshLiveStatus()
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func triggerMemoryCompaction() async {
        guard let session = activeConnectedSession else { return }
        do {
            let reply = try await TunnelSessionIPCClient.send(
                IPCRequestEnvelope(command: .memoryWarning),
                via: session
            )
            if let jetsam = reply.jetsam { latestJetsam = jetsam }
            lastError = nil
            bannerNotice = "已触发扩展进程资格缓存折半紧缩与 XNU 物理页回收。"
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func refreshMacLegacyInspection() {
        macLegacyInspection = MacEngineConvergenceManager.inspectLegacyDesktopState()
    }

    public func applyMacConvergenceSettings() async {
        do {
            try MacEngineConvergenceManager.saveConfig(macConvergence, to: appGroupPaths)
            refreshMacLegacyInspection()
            if macConvergence.backendMode == .legacyHelperDaemon,
               connectionStatus == .connected || connectionStatus == .connecting {
                await stopTunnel()
            }
            if isInstalled {
                await installOrUpdateConfiguration()
            } else {
                bannerNotice = "已保存 macOS 架构收敛配置。"
            }
        } catch {
            lastError = error.localizedDescription
        }
    }

    public func migrateLegacyMacDesktopState() async {
        isBusy = true
        defer { isBusy = false }
        do {
            let summary = try MacEngineConvergenceManager.migrateLegacyStateToAppGroup(to: appGroupPaths)
            macConvergence = MacEngineConvergenceManager.loadConfig(from: appGroupPaths)
            refreshMacLegacyInspection()
            if let session = activeConnectedSession {
                _ = try? await TunnelSessionIPCClient.send(
                    IPCRequestEnvelope(command: .reconcile),
                    via: session
                )
                await refreshLiveStatus()
            } else {
                DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinPolicyChangedNotification)
                hydrateCachedSnapshotsFromAppGroup()
            }
            lastError = nil
            bannerNotice = "已无损迁移旧版配置：策略=\(summary.copiedPolicy ? "已导入" : "跳过")，订阅 YAML=\(summary.copiedSubscriptionCount) 份，云同步凭证=\(summary.copiedCloudBinding ? "已导入" : "无")。"
        } catch {
            lastError = error.localizedDescription
        }
    }

    private var activeConnectedSession: NETunnelProviderSession? {
        guard let session = manager?.connection as? NETunnelProviderSession,
              session.status == .connected
        else {
            return nil
        }
        return session
    }

    private func hydrateCachedSnapshotsFromAppGroup() {
        let offline = LocalAppGroupProjector.projectOfflineStatus(from: appGroupPaths)
        if let statusData = try? AppGroupPaths.readCoordinated(from: appGroupPaths.latestStatusSnapshotURL),
           let text = String(data: statusData, encoding: .utf8),
           !text.isEmpty {
            latestStatusJSON = text
            if connectionStatus == .connected,
               let cachedLive = LocalAppGroupProjector.decodeStatusPayload(statusData) {
                statusProjection = cachedLive
            } else {
                statusProjection = offline
            }
        } else {
            statusProjection = offline
        }

        cloudStatus = LocalAppGroupProjector.loadOfflineCloudStatus(from: appGroupPaths)
        recentEvents = LocalAppGroupProjector.loadOfflineEvents(from: appGroupPaths)
        mobileBundleReceipt = MobileBundleImporter.loadReceipt(from: appGroupPaths)

        if let jetsamData = try? AppGroupPaths.readCoordinated(from: appGroupPaths.jetsamLedgerURL),
           let snapshot = try? JSONDecoder().decode(JetsamSnapshot.self, from: jetsamData) {
            latestJetsam = snapshot
        }

        if connectionStatus != .connected,
           let errData = try? AppGroupPaths.readCoordinated(from: appGroupPaths.lastTunnelErrorURL),
           let errObj = try? JSONSerialization.jsonObject(with: errData) as? [String: Any],
           let errMsg = errObj["error"] as? String,
           !errMsg.isEmpty {
            let at = (errObj["at"] as? NSNumber)?.doubleValue ?? 0
            if at <= 0 || Date().timeIntervalSince1970 - at < 600 {
                if lastError == nil || lastError?.isEmpty == true {
                    lastError = "隧道扩展启动异常：\(errMsg)"
                }
            }
        }
        telemetryRevision &+= 1
    }

    private func installObservers() {
        vpnStatusObserver = NotificationCenter.default.addObserver(
            forName: .NEVPNStatusDidChange,
            object: nil,
            queue: .main
        ) { [weak self] notification in
            guard let self else { return }
            if let conn = notification.object as? NEVPNConnection {
                Task { @MainActor in
                    self.connectionStatus = conn.status
                    if conn.status == .connected {
                        await self.refreshLiveStatus()
                    } else {
                        self.hydrateCachedSnapshotsFromAppGroup()
                    }
                }
            }
        }

        darwinTelemetryToken = DarwinNotifyBus.shared.observe(
            NetFleetAppleConstants.darwinTelemetryUpdatedNotification
        ) { [weak self] in
            Task { @MainActor in
                self?.hydrateCachedSnapshotsFromAppGroup()
            }
        }
    }
}

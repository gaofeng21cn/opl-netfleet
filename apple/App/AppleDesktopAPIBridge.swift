import Combine
import Foundation
import NetworkExtension
import Security
import WebKit
#if os(iOS)
import UIKit
#endif

private final class SchemeTaskRegistry: @unchecked Sendable {
    private let lock = NSLock()
    private var cancelledTasks = Set<ObjectIdentifier>()

    nonisolated func register(_ task: WKURLSchemeTask) -> ObjectIdentifier {
        let oid = ObjectIdentifier(task)
        lock.lock()
        cancelledTasks.remove(oid)
        lock.unlock()
        return oid
    }

    nonisolated func markStopped(_ task: WKURLSchemeTask) {
        let oid = ObjectIdentifier(task)
        lock.lock()
        cancelledTasks.insert(oid)
        lock.unlock()
    }

    nonisolated func isStopped(_ oid: ObjectIdentifier) -> Bool {
        lock.lock()
        let stopped = cancelledTasks.contains(oid)
        lock.unlock()
        return stopped
    }

    nonisolated func clear(_ oid: ObjectIdentifier) {
        lock.lock()
        cancelledTasks.remove(oid)
        lock.unlock()
    }
}

@MainActor
public final class AppleDesktopAPIBridge: NSObject, ObservableObject {
    public static let appScheme = "netfleet-app"
    public static let baseURLString = "netfleet-app://localhost/desktop.html"

    public let sessionToken: String
    public let controller: TunnelManagerController

    @Published public var demoMode: Bool
    @Published public private(set) var reportedView: String = "overview"
    @Published public private(set) var reportedSummary: String = "隧道已停止"

    private var demoState: DemoSandboxState
    private nonisolated let taskRegistry = SchemeTaskRegistry()

    public init(controller: TunnelManagerController) {
        self.controller = controller
        var bytes = [UInt8](repeating: 0, count: 24)
        _ = SecRandomCopyBytes(kSecRandomDefault, bytes.count, &bytes)
        self.sessionToken = bytes.map { String(format: "%02x", $0) }.joined()
        self.demoMode = ProcessInfo.processInfo.environment["OPL_NETFLEET_DEMO_MODE"] == "1"
        self.demoState = DemoSandboxState.makeDefault()
        super.init()
    }

    public var launchURL: URL {
        var comps = URLComponents()
        comps.scheme = Self.appScheme
        comps.host = "localhost"
        comps.path = "/desktop.html"
        comps.queryItems = [URLQueryItem(name: "token", value: sessionToken)]
        return comps.url ?? URL(string: "\(Self.baseURLString)?token=\(sessionToken)")!
    }

    // MARK: - Task Tracking

    private func finishTask(
        _ task: WKURLSchemeTask,
        oid: ObjectIdentifier,
        statusCode: Int,
        headers: [String: String],
        body: Data
    ) {
        guard !taskRegistry.isStopped(oid) else {
            taskRegistry.clear(oid)
            return
        }
        guard let url = task.request.url,
              let response = HTTPURLResponse(
                  url: url,
                  statusCode: statusCode,
                  httpVersion: "HTTP/1.1",
                  headerFields: headers
              )
        else {
            taskRegistry.clear(oid)
            return
        }
        task.didReceive(response)
        if !taskRegistry.isStopped(oid) {
            task.didReceive(body)
        }
        if !taskRegistry.isStopped(oid) {
            task.didFinish()
        }
        taskRegistry.clear(oid)
    }

    // MARK: - Request Dispatch

    private func handleRequest(task: WKURLSchemeTask, oid: ObjectIdentifier) async {
        let request = task.request
        guard let url = request.url else {
            finishTask(task, oid: oid, statusCode: 400, headers: corsHeaders(mime: "application/json; charset=utf-8"), body: errorJSON("bad_request"))
            return
        }

        if request.httpMethod?.uppercased() == "OPTIONS" {
            finishTask(task, oid: oid, statusCode: 204, headers: corsHeaders(mime: "text/plain"), body: Data())
            return
        }

        let path = url.path
        if path == "/api/state" || path == "/api/action" {
            guard isAuthorized(request) else {
                finishTask(task, oid: oid, statusCode: 401, headers: corsHeaders(mime: "application/json; charset=utf-8"), body: errorJSON("unauthorized"))
                return
            }
            if path == "/api/state" {
                let data = await buildStateJSON()
                finishTask(task, oid: oid, statusCode: 200, headers: corsHeaders(mime: "application/json; charset=utf-8"), body: data)
                return
            }
            let bodyData = readHTTPBody(from: request)
            let result = await handleAction(bodyData: bodyData)
            finishTask(
                task,
                oid: oid,
                statusCode: result.statusCode,
                headers: corsHeaders(mime: "application/json; charset=utf-8"),
                body: result.data
            )
            return
        }

        serveStaticAsset(task: task, oid: oid, requestPath: path)
    }

    private func isAuthorized(_ request: URLRequest) -> Bool {
        for (k, v) in request.allHTTPHeaderFields ?? [:] {
            if k.caseInsensitiveCompare("Authorization") == .orderedSame {
                return v.trimmingCharacters(in: .whitespacesAndNewlines) == "Bearer \(sessionToken)"
            }
        }
        return false
    }

    private func readHTTPBody(from request: URLRequest) -> Data {
        if let body = request.httpBody, !body.isEmpty {
            return body
        }
        guard let stream = request.httpBodyStream else { return Data() }
        stream.open()
        defer { stream.close() }
        var out = Data()
        let bufferSize = 4096
        let buf = UnsafeMutablePointer<UInt8>.allocate(capacity: bufferSize)
        defer { buf.deallocate() }
        while stream.hasBytesAvailable {
            let read = stream.read(buf, maxLength: bufferSize)
            if read > 0 {
                out.append(buf, count: read)
            } else {
                break
            }
        }
        return out
    }

    private func corsHeaders(mime: String) -> [String: String] {
        [
            "Content-Type": mime,
            "Access-Control-Allow-Origin": "\(Self.appScheme)://localhost",
            "Access-Control-Allow-Headers": "Authorization, Content-Type",
            "Access-Control-Allow-Methods": "GET, POST, OPTIONS",
            "Cache-Control": "no-store",
        ]
    }

    private func serveStaticAsset(task: WKURLSchemeTask, oid: ObjectIdentifier, requestPath: String) {
        guard let webRoot = Bundle.main.resourceURL?.appendingPathComponent("web", isDirectory: true) else {
            finishTask(task, oid: oid, statusCode: 404, headers: corsHeaders(mime: "text/plain; charset=utf-8"), body: Data("Missing web bundle".utf8))
            return
        }
        var rel = requestPath.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        if rel.isEmpty || rel == "index.html" {
            rel = "desktop.html"
        }
        if rel.contains("..") {
            finishTask(task, oid: oid, statusCode: 403, headers: corsHeaders(mime: "text/plain; charset=utf-8"), body: Data("Forbidden".utf8))
            return
        }
        let candidate = webRoot.appendingPathComponent(rel, isDirectory: false).standardizedFileURL
        let rootPath = webRoot.standardizedFileURL.path
        guard candidate.path.hasPrefix(rootPath),
              FileManager.default.fileExists(atPath: candidate.path),
              let data = try? Data(contentsOf: candidate)
        else {
            finishTask(task, oid: oid, statusCode: 404, headers: corsHeaders(mime: "text/plain; charset=utf-8"), body: Data("Not found".utf8))
            return
        }
        finishTask(task, oid: oid, statusCode: 200, headers: corsHeaders(mime: mimeType(for: candidate.pathExtension)), body: data)
    }

    private func mimeType(for ext: String) -> String {
        switch ext.lowercased() {
        case "html": return "text/html; charset=utf-8"
        case "js", "mjs": return "application/javascript; charset=utf-8"
        case "css": return "text/css; charset=utf-8"
        case "svg": return "image/svg+xml"
        case "png": return "image/png"
        case "json": return "application/json; charset=utf-8"
        case "woff2": return "font/woff2"
        default: return "application/octet-stream"
        }
    }

    // MARK: - State Snapshot Assembly

    private func currentPlatformName() -> String {
        #if os(iOS)
        return UIDevice.current.userInterfaceIdiom == .pad ? "ipados" : "ios"
        #else
        return "macos"
        #endif
    }

    private func appVersionTuple() -> (short: String, build: String) {
        let info = Bundle.main.infoDictionary
        let short = (info?["CFBundleShortVersionString"] as? String) ?? "1.2.0"
        let build = (info?["CFBundleVersion"] as? String) ?? "78"
        return (short, build)
    }

    private func buildStateJSON() async -> Data {
        if !demoMode {
            if controller.connectionStatus == .connected {
                await controller.refreshLiveStatusIfStale(maxAge: 3.0)
            } else {
                controller.refreshFromAppGroup()
            }
        }

        let versions = appVersionTuple()
        let isRunning = demoMode || controller.connectionStatus == .connected || controller.connectionStatus == .reasserting
        let subscriptionsMap = demoMode ? demoState.subscriptionsMap : loadSubscriptionsMap()
        let hasPolicy = FileManager.default.fileExists(atPath: controller.appGroupPaths.policyURL.path)
        let isConfigured = demoMode || hasPolicy || !subscriptionsMap.isEmpty

        let statusValue: Any = {
            if demoMode {
                return demoState.statusObject()
            }
            if !isConfigured {
                return NSNull()
            }
            if controller.connectionStatus == .connected,
               let liveData = controller.latestStatusJSON.data(using: .utf8),
               let parsed = try? JSONSerialization.jsonObject(with: liveData) as? [String: Any] {
                if let envelopeResult = parsed["result"] as? [String: Any] {
                    return normalizeStatusDictionary(envelopeResult, active: true)
                }
                if parsed["egresses"] != nil {
                    return normalizeStatusDictionary(parsed, active: true)
                }
            }
            return projectStatusDictionary(from: controller.statusProjection)
        }()

        let eventsArray: [[String: Any]] = demoMode
            ? demoState.eventsArray
            : controller.recentEvents.map { ev in
                var obj: [String: Any] = [
                    "id": ev.id,
                    "at": ev.at,
                    "action": ev.action,
                    "message": ev.message,
                    "ok": ev.ok,
                ]
                if let eg = ev.egressID { obj["egress_id"] = eg }
                if let sv = ev.serviceID { obj["service_id"] = sv }
                if let rg = ev.regionID { obj["region_id"] = rg }
                if let pv = ev.providerID { obj["provider_id"] = pv }
                if let lf = ev.leaf { obj["leaf"] = lf }
                if let rs = ev.reason { obj["reason"] = rs }
                return obj
            }

        let cloudObj: [String: Any] = demoMode
            ? [
                "configured": true,
                "connected": true,
                "origin": "https://netfleet.medopl.com",
                "site_id": "demo-iphone-site",
                "name": "演示移动设备",
                "device_id": "demo-device-001",
                "applied_revision": 4,
                "applied_policy_revision": 2,
                "desired_revision": 4,
                "desired_policy_revision": 2,
                "managed_subscriptions_mode": "cloud",
                "local_subscription_count": subscriptionsMap.count,
                "poll_interval_seconds": 60,
                "last_attempted_at": Int64(Date().timeIntervalSince1970) - 42,
                "last_ok": true,
            ]
            : encodeDictionary(controller.cloudStatus)

        let appleObj: [String: Any] = {
            let jetsamSource = demoMode ? demoState.jetsam : controller.latestJetsam
            var out: [String: Any] = [
                "tunnelStatus": demoMode ? "connected" : tunnelStatusName(controller.connectionStatus),
                "installed": demoMode ? true : controller.isInstalled,
                "onDemandEnabled": demoMode ? demoState.onDemandEnabled : controller.onDemandSpec.enabled,
                "trustedSSIDs": demoMode ? demoState.trustedSSIDs : controller.onDemandSpec.normalizedTrustedSSIDs,
                "demoMode": demoMode,
            ]
            if let title = controller.mobileBundleReceipt?.profileTitle, !demoMode {
                out["mobileBundleTitle"] = title
            }
            if let j = jetsamSource {
                out["jetsam"] = [
                    "physFootprintBytes": j.physFootprintBytes,
                    "hardLimitBytes": j.hardLimitBytes,
                    "pressureLevel": j.pressureLevel,
                    "compactionCount": j.compactionCount,
                ]
            } else {
                out["jetsam"] = [
                    "physFootprintBytes": 0,
                    "hardLimitBytes": NetFleetAppleConstants.iOSJetsamHardLimitBytes,
                    "pressureLevel": "待机",
                    "compactionCount": 0,
                ]
            }
            return out
        }()

        let snapshot: [String: Any] = [
            "runtime": [
                "platform": currentPlatformName(),
                "running": isRunning,
                "configured": isConfigured,
                "mode": isRunning ? "netfleet" : "direct",
                "requestedMode": isRunning ? "netfleet" : "direct",
                "networkMode": "tun",
                "ports": [
                    "mixed": isRunning ? MacEngineConvergenceManager.effectiveDesktopMixedPort(from: controller.appGroupPaths) : 0,
                    "controller": 0,
                    "dns": 0,
                ],
                "controllerReady": isRunning,
                "clean": !isRunning,
                "pid": NSNull(),
                "version": isRunning ? "PacketTunnel · Mihomo" : NSNull(),
                "lastError": (controller.lastError as Any?) ?? NSNull(),
            ],
            "policy": NSNull(),
            "subscriptions": subscriptionsMap,
            "status": statusValue,
            "events": ["events": eventsArray],
            "config": NSNull(),
            "configError": NSNull(),
            "cloud": cloudObj,
            "apple": appleObj,
            "network": [
                "ready": isRunning,
                "clean": !isRunning,
                "authorized": demoMode || controller.isInstalled,
            ],
            "core": [
                "profile": isConfigured ? (demoMode ? "demo://AppGroup/policy.json" : "AppGroup/NetFleet/policy.json") : NSNull(),
                "mode": "tun",
                "running": isRunning,
                "overlay": isRunning,
                "rows": [Any](),
                "components": [
                    [
                        "id": "packet-tunnel",
                        "label": "OPL NetFleet PacketTunnel",
                        "version": versions.short,
                        "source": "package",
                    ],
                    [
                        "id": "netfleet-core",
                        "label": "NetFleet Go 控制面",
                        "version": versions.short,
                        "source": "package",
                    ],
                ],
                "identity": [
                    "version": versions.short,
                    "release": versions.build,
                    "channel": demoMode ? "demo" : "apple",
                    "source_commit": NSNull(),
                    "source_tree": NSNull(),
                    "working_tree_dirty": false,
                ],
            ],
            "dashboard": [
                "available": false,
                "version": NSNull(),
                "reason": isRunning ? "controller_unavailable" : "core_not_running",
            ],
            "error": NSNull(),
        ]

        return okEnvelope(snapshot)
    }

    private func loadSubscriptionsMap() -> [String: Any] {
        let url = controller.appGroupPaths.subscriptionsStateURL
        guard FileManager.default.fileExists(atPath: url.path),
              let raw = try? AppGroupPaths.readCoordinated(from: url),
              let obj = try? JSONSerialization.jsonObject(with: raw) as? [String: Any],
              let sources = obj["sources"] as? [[String: Any]]
        else {
            return [:]
        }
        var out: [String: Any] = [:]
        for src in sources {
            guard let id = (src["section"] as? String) ?? (src["id"] as? String), !id.isEmpty else { continue }
            var item: [String: Any] = [
                "name": (src["name"] as? String) ?? id,
                "enabled": (src["enabled"] as? Bool) ?? true,
                "imported": (src["imported"] as? Bool) ?? false,
                "hasUrl": ((src["url"] as? String)?.isEmpty == false),
                "hasInfoUrl": ((src["info_url"] as? String)?.isEmpty == false),
                "userAgent": (src["user_agent"] as? String) ?? "clash.meta",
            ]
            if let alias = src["alias"] as? String { item["alias"] = alias }
            if let quota = src["quota"] { item["quota"] = quota }
            if let resetDay = src["quota_reset_day"] as? Int { item["quotaResetDay"] = resetDay }
            if let nodeCount = src["node_count"] as? Int { item["nodeCount"] = nodeCount }
            if let lastSuccess = (src["last_success"] as? NSNumber)?.int64Value, lastSuccess > 0 {
                item["updatedAt"] = ISO8601DateFormatter().string(from: Date(timeIntervalSince1970: TimeInterval(lastSuccess)))
            }
            out[id] = item
        }
        return out
    }

    private func normalizeStatusDictionary(_ input: [String: Any], active: Bool) -> [String: Any] {
        var out = input
        out["active"] = active
        if out["egresses"] == nil { out["egresses"] = [Any]() }
        if out["route_units"] == nil { out["route_units"] = [Any]() }
        if out["services"] == nil { out["services"] = [Any]() }
        if out["business_groups"] == nil { out["business_groups"] = [Any]() }
        if out["providers"] == nil { out["providers"] = [Any]() }
        if out["regions"] == nil { out["regions"] = [Any]() }
        var runtimeDict = (out["runtime"] as? [String: Any]) ?? [:]
        runtimeDict["controller_available"] = true
        runtimeDict["netfleet_present"] = true
        if active {
            runtimeDict["mihomo_running"] = true
            runtimeDict["runtime_ok"] = true
        } else {
            if runtimeDict["mihomo_running"] == nil { runtimeDict["mihomo_running"] = false }
            if runtimeDict["runtime_ok"] == nil { runtimeDict["runtime_ok"] = false }
        }
        out["runtime"] = runtimeDict
        if out["selection"] == nil {
            out["selection"] = [
                "automation_paused": false,
                "automatic_egress_ids": ["overseas"],
                "paused_egress_ids": [String](),
            ]
        }
        return out
    }

    private func projectStatusDictionary(from projection: StatusProjection) -> [String: Any] {
        var dict = encodeDictionary(projection)
        dict["active"] = projection.active
        dict["route_units"] = [Any]()
        dict["services"] = projection.serviceCards.map { card in
            [
                "id": card.id,
                "display_name": card.displayName,
                "business_group": "streaming",
                "egress_id": card.egressID,
                "probe_ids": [String](),
                "state": card.state ?? "pending",
                "data_path": "app_group_cached",
                "qualification": ["state": "not_required", "probe_ids": [String](), "results": [Any]()],
            ] as [String: Any]
        }
        dict["runtime"] = [
            "controller_available": true,
            "netfleet_present": true,
            "mihomo_running": false,
            "runtime_ok": false,
            "running": false,
        ]
        dict["selection"] = [
            "automation_paused": false,
            "automatic_egress_ids": projection.egresses.filter { $0.enabled && $0.mode == "automatic" }.map(\.id),
            "paused_egress_ids": [String](),
        ]
        return normalizeStatusDictionary(dict, active: projection.active)
    }

    // MARK: - Action Handlers

    private func handleAction(bodyData: Data) async -> (statusCode: Int, data: Data) {
        guard let body = (try? JSONSerialization.jsonObject(with: bodyData)) as? [String: Any],
              let action = body["action"] as? String
        else {
            return (400, errorJSON("invalid_action"))
        }

        do {
            switch action {
            case "demo-mode":
                let enabled = (body["enabled"] as? Bool) ?? !demoMode
                demoMode = enabled
                if enabled { demoState = DemoSandboxState.makeDefault() }
                return (200, okEnvelope(["ok": true, "message": enabled ? "已进入离线演示模式。" : "已退出离线演示模式。"]))

            case "cloud-enroll":
                demoMode = false
                let res = try await controller.performCloudEnroll(
                    origin: body["origin"] as? String,
                    cloudOrigin: body["cloud_origin"] as? String,
                    email: body["email"] as? String,
                    password: body["password"] as? String,
                    totpCode: body["totp_code"] as? String,
                    grantToken: body["grant_token"] as? String,
                    siteID: body["site_id"] as? String,
                    deviceName: body["name"] as? String
                )
                return (200, okEnvelope(["ok": true, "ready": true, "message": "已登录 OPL Cloud（\(res.name)），同步 \(res.subscriptionCount) 份订阅。"]))

            case "cloud-bind":
                demoMode = false
                let origin = (body["origin"] as? String) ?? ""
                let siteID = (body["site_id"] as? String) ?? ""
                let devToken = (body["device_token"] as? String) ?? ""
                let summary = try await controller.performCloudBind(
                    origin: origin,
                    siteID: siteID,
                    deviceName: body["name"] as? String,
                    deviceToken: devToken
                )
                return (200, okEnvelope(["ok": true, "ready": true, "message": "已绑定设备并同步 \(summary.subscriptionCount) 份订阅。"]))

            case "cloud-sync":
                if demoMode {
                    return (200, okEnvelope(["ok": true, "message": "演示环境已刷新 OPL Cloud 同步快照。"]))
                }
                if controller.isTunnelConnected {
                    await controller.syncCloudNow()
                    if let err = controller.lastError, !err.isEmpty {
                        return (400, errorJSON(err))
                    }
                    let rev = controller.cloudStatus.desiredRevision ?? controller.cloudStatus.appliedRevision
                    return (200, okEnvelope(["ok": true, "message": "已完成 OPL Cloud 心跳与策略双向同步，rev \(rev)。"]))
                }
                let summary = try await controller.performCloudSync()
                return (200, okEnvelope(["ok": true, "message": "同步完成：\(summary.subscriptionCount) 份订阅，rev \(summary.desiredRevision)。"]))

            case "cloud-disconnect":
                if demoMode {
                    demoMode = false
                    return (200, okEnvelope(["ok": true, "message": "已退出演示环境。"]))
                }
                await controller.disconnectCloud()
                return (200, okEnvelope(["ok": true, "message": "已断开 OPL Cloud 同步连接。"]))

            case "mobile-bundle-import":
                demoMode = false
                guard let urlStr = body["url"] as? String, !urlStr.isEmpty else {
                    return (400, errorJSON("mobile_bundle_invalid"))
                }
                await controller.importMobileBundle(urlString: urlStr)
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": controller.bannerNotice ?? "已导入 OPL Cloud 移动合成订阅。"]))

            case "enable":
                if demoMode {
                    return (200, okEnvelope(["ok": true, "message": "演示环境隧道已处于运行状态。"]))
                }
                await controller.startTunnel()
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": "已发起系统网络隧道连接。"]))

            case "disable", "mode":
                if demoMode {
                    demoMode = false
                    return (200, okEnvelope(["ok": true, "message": "已退出离线演示模式。"]))
                }
                await controller.stopTunnel()
                return (200, okEnvelope(["ok": true, "message": controller.onDemandSpec.enabled ? "已停止网络隧道（已暂挂按需重连，下次启动时自动恢复）。" : "已请求停止网络隧道。"]))

            case "on-demand-set":
                let enabled = (body["enabled"] as? Bool) ?? false
                let ssids = (body["trusted_ssids"] as? [String]) ?? []
                if demoMode {
                    demoState.onDemandEnabled = enabled
                    demoState.trustedSSIDs = Array(Set(ssids.map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })).sorted()
                    return (200, okEnvelope(["ok": true, "message": "演示环境已更新可信 Wi-Fi 自动旁路规则。"]))
                }
                try await controller.updateOnDemandPolicy(enabled: enabled, trustedSSIDs: ssids)
                return (200, okEnvelope(["ok": true, "message": enabled ? "已保存可信 Wi-Fi 自动旁路策略。" : "已关闭可信 Wi-Fi 自动旁路。"]))

            case "wifi-current":
                if demoMode {
                    return (200, okEnvelope(["ok": true, "detected": true, "ssid": "Home-WiFi-5G", "message": "演示环境已读取当前 Wi-Fi：Home-WiFi-5G"]))
                }
                if let ssid = await controller.fetchCurrentWiFiSSID(), !ssid.isEmpty {
                    return (200, okEnvelope(["ok": true, "detected": true, "ssid": ssid, "message": "已读取当前 Wi-Fi：\(ssid)"]))
                }
                return (200, okEnvelope(["ok": true, "detected": false, "ssid": "", "message": "未能读取当前 Wi-Fi（请确认已连接 Wi-Fi 且隧道已启动，或直接手动输入名称）。"]))

            case "compact-memory":
                if demoMode {
                    demoState.jetsam.compactionCount += 1
                    demoState.jetsam.physFootprintBytes = max(14 * 1024 * 1024, demoState.jetsam.physFootprintBytes - 4 * 1024 * 1024)
                    return (200, okEnvelope(["ok": true, "message": "演示环境已完成内存紧缩与物理页回收。"]))
                }
                await controller.triggerMemoryCompaction()
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": controller.bannerNotice ?? "已触发扩展内存回收。"]))

            case "select-region":
                guard let egress = body["egress"] as? String, !egress.isEmpty else {
                    return (400, errorJSON("invalid_egress"))
                }
                let region = body["region"] as? String
                if demoMode {
                    demoState.selectRegion(egressID: egress, regionID: region)
                    return (200, okEnvelope(["ok": true, "message": "演示出口「\(egress)」已切换并锁定目标地区。"]))
                }
                await controller.selectEgressRegion(egressID: egress, regionID: region)
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": "已切换出口「\(egress)」选路策略。"]))

            case "select-auto":
                let egress = (body["egress"] as? String) ?? "overseas"
                if demoMode {
                    demoState.selectRegion(egressID: egress, regionID: nil)
                    return (200, okEnvelope(["ok": true, "message": "演示出口已恢复自动优选。"]))
                }
                await controller.selectEgressRegion(egressID: egress, regionID: nil)
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": "已恢复出口自动优选。"]))

            case "service-card-set":
                guard let id = body["id"] as? String,
                      let reqDict = body["request"] as? [String: Any]
                else {
                    return (400, errorJSON("invalid_service_card_request"))
                }
                if demoMode {
                    demoState.mutateServiceCard(id: id, request: reqDict)
                    return (200, okEnvelope(["ok": true, "message": "演示业务卡片「\(id)」已更新。"]))
                }
                let rawReq = try JSONSerialization.data(withJSONObject: reqDict)
                let payload = try JSONDecoder().decode(ServiceCardMutationPayload.self, from: rawReq)
                await controller.mutateServiceCard(serviceID: id, payload: payload)
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": controller.bannerNotice ?? "业务卡片策略已更新。"]))

            case "service-probe":
                if demoMode {
                    return (200, okEnvelope(["ok": true, "sampled_at": Int64(Date().timeIntervalSince1970), "required_ok": true, "degraded": false, "count": 4, "required_count": 3, "passed_count": 4, "failed_required_ids": [String](), "results": [Any](), "message": "演示业务健康探针全数通过。"]))
                }
                await controller.triggerProbeAndSelect(targetEgress: (body["service"] as? String) ?? "")
                if let err = controller.lastError, !err.isEmpty {
                    return (400, errorJSON(err))
                }
                return (200, okEnvelope(["ok": true, "message": controller.bannerNotice ?? "已完成服务实测与选优。"]))

            case "subscription-save":
                if demoMode {
                    return (400, errorJSON("demo_mode_readonly"))
                }
                let name = (body["name"] as? String) ?? ""
                let url = (body["url"] as? String) ?? ""
                if url.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    return (400, errorJSON("subscription_url_required"))
                }
                try await OPLCloudSyncClient.saveManualSubscription(
                    paths: controller.appGroupPaths,
                    id: body["id"] as? String,
                    name: name,
                    url: url,
                    userAgent: body["user_agent"] as? String,
                    quotaResetDay: body["quota_reset_day"] as? Int
                )
                controller.refreshFromAppGroup()
                return (200, okEnvelope(["ok": true, "message": "已保存订阅并重新合成分流策略。"]))

            case "subscription-delete":
                if demoMode {
                    return (400, errorJSON("demo_mode_readonly"))
                }
                guard let id = body["id"] as? String, !id.isEmpty else {
                    return (400, errorJSON("invalid_subscriptions"))
                }
                try OPLCloudSyncClient.deleteManualSubscription(paths: controller.appGroupPaths, id: id)
                controller.refreshFromAppGroup()
                return (200, okEnvelope(["ok": true, "message": "已移除订阅来源。"]))

            case "refresh":
                if demoMode {
                    return (200, okEnvelope(["ok": true, "message": "演示订阅与策略已刷新。"]))
                }
                let message = try await controller.refreshSubscriptionsLive()
                return (200, okEnvelope(["ok": true, "message": message]))

            case "connections":
                if demoMode {
                    return (200, okEnvelope([
                        "connections": [
                            [
                                "id": "demo-conn-yt",
                                "destination": "www.youtube.com",
                                "destination_port": "443",
                                "network": "tcp",
                                "chains": ["海外加速", "[cloud_primary] HK-IPLC-01"],
                                "rule": "RuleSet",
                                "rulePayload": "youtube-domain",
                                "upload": 4820,
                                "download": 124580,
                            ],
                            [
                                "id": "demo-conn-openai",
                                "destination": "api.openai.com",
                                "destination_port": "443",
                                "network": "tcp",
                                "chains": ["OpenAI", "[cloud_primary] US-SanJose-03"],
                                "rule": "RuleSet",
                                "rulePayload": "openai-domain",
                                "upload": 1920,
                                "download": 16480,
                            ],
                        ],
                        "count": 2,
                        "truncated": false,
                    ]))
                }
                guard controller.connectionStatus == .connected else {
                    return (200, okEnvelope(["connections": [Any](), "count": 0, "truncated": false]))
                }
                let rawConn = try await controller.dispatchTunnelAPI(method: "GET", path: "/v1/connections")
                if let env = try? JSONSerialization.jsonObject(with: rawConn) as? [String: Any],
                   let res = env["result"] as? [String: Any] {
                    return (200, okEnvelope(res))
                }
                return (200, okEnvelope(["connections": [Any](), "count": 0, "truncated": false]))

            case "logs":
                if demoMode {
                    return (200, okEnvelope([
                        "text": "[INFO] PacketTunnel NEPacketTunnelProvider ready (gVisor stack)\n[INFO] Sniffer loaded: HTTP/TLS/QUIC\n[INFO] Auto ProbeAndSelect completed (海外加速 -> HK-IPLC-01 38ms)",
                    ]))
                }
                guard controller.connectionStatus == .connected else {
                    return (200, okEnvelope(["text": "隧道未启动。开启隧道后将实时显示 Embedded Mihomo 内核日志。"]))
                }
                let rawLogs = try await controller.dispatchTunnelAPI(method: "GET", path: "/v1/logs?limit=120")
                if let env = try? JSONSerialization.jsonObject(with: rawLogs) as? [String: Any],
                   let res = env["result"] as? [String: Any],
                   let text = res["text"] as? String {
                    return (200, okEnvelope(["text": text.isEmpty ? "内核暂无新日志输出。" : text]))
                }
                return (200, okEnvelope(["text": "暂未读取到扩展内核日志。"]))

            default:
                return (400, errorJSON("unsupported_action"))
            }
        } catch let cloudErr as OPLCloudSyncError {
            return (400, errorJSON(cloudErr.code))
        } catch {
            return (400, errorJSON(error.localizedDescription))
        }
    }

    private func tunnelStatusName(_ status: NEVPNStatus) -> String {
        switch status {
        case .connected: return "connected"
        case .connecting: return "connecting"
        case .reasserting: return "reasserting"
        case .disconnecting: return "disconnecting"
        case .invalid: return "invalid"
        default: return "disconnected"
        }
    }

    private func encodeDictionary<T: Encodable>(_ value: T) -> [String: Any] {
        guard let data = try? JSONEncoder().encode(value),
              let dict = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
        else {
            return [:]
        }
        return dict
    }

    private func okEnvelope(_ result: Any) -> Data {
        (try? JSONSerialization.data(withJSONObject: ["ok": true, "result": result])) ?? Data("{\"ok\":true}".utf8)
    }

    private func errorJSON(_ error: String) -> Data {
        (try? JSONSerialization.data(withJSONObject: ["ok": false, "error": error])) ?? Data("{\"ok\":false,\"error\":\"error\"}".utf8)
    }
}

extension AppleDesktopAPIBridge: WKURLSchemeHandler {
    public nonisolated func webView(_ webView: WKWebView, start urlSchemeTask: WKURLSchemeTask) {
        let oid = taskRegistry.register(urlSchemeTask)
        Task { @MainActor in
            await self.handleRequest(task: urlSchemeTask, oid: oid)
        }
    }

    public nonisolated func webView(_ webView: WKWebView, stop urlSchemeTask: WKURLSchemeTask) {
        taskRegistry.markStopped(urlSchemeTask)
    }
}

extension AppleDesktopAPIBridge: WKScriptMessageHandler {
    public func userContentController(
        _ userContentController: WKUserContentController,
        didReceive message: WKScriptMessage
    ) {
        guard message.name == "netfleetState",
              let dict = message.body as? [String: Any]
        else { return }
        let view = dict["view"] as? String
        let summary = dict["summary"] as? String
        if let view, !view.isEmpty, self.reportedView != view {
            self.reportedView = view
        }
        if let summary, !summary.isEmpty {
            self.reportedSummary = summary
        }
    }
}

// MARK: - Offline Interactive Demo Mode Fixtures

private struct DemoSandboxState {
    var onDemandEnabled: Bool
    var trustedSSIDs: [String]
    var jetsam: JetsamSnapshot
    var selectedRegionByEgress: [String: String?]
    var cardTrunkOverrides: [String: String]
    var cardActivation: [String: String]

    static func makeDefault() -> DemoSandboxState {
        DemoSandboxState(
            onDemandEnabled: true,
            trustedSSIDs: ["Home-WiFi-5G", "Studio-Internal"],
            jetsam: JetsamSnapshot(
                timestampUnixMs: Int64(Date().timeIntervalSince1970 * 1000),
                physFootprintBytes: 21 * 1024 * 1024,
                residentBytes: 24 * 1024 * 1024,
                goHeapInuseBytes: 9 * 1024 * 1024,
                goSysBytes: 16 * 1024 * 1024,
                goroutines: 28,
                hardLimitBytes: NetFleetAppleConstants.iOSJetsamHardLimitBytes,
                pressureLevel: "正常",
                compactionCount: 1
            ),
            selectedRegionByEgress: [
                "overseas": nil,
                "gemini": "japan",
                "openai": "usa",
                "claude": nil,
                "gmail": nil,
                "disney": "singapore",
            ],
            cardTrunkOverrides: [:],
            cardActivation: [
                "gemini": "permanent",
                "openai": "permanent",
                "gmail": "permanent",
                "disney-plus": "permanent",
            ]
        )
    }

    mutating func selectRegion(egressID: String, regionID: String?) {
        selectedRegionByEgress[egressID] = regionID
    }

    mutating func mutateServiceCard(id: String, request: [String: Any]) {
        let egID = (id == "disney-plus") ? "disney" : id
        if let baseTrunk = request["base_trunk"] as? String {
            if baseTrunk == "preset" {
                cardTrunkOverrides.removeValue(forKey: id)
            } else {
                cardTrunkOverrides[id] = baseTrunk
            }
        }
        if let act = request["activation"] as? String {
            cardActivation[id] = act
            if act == "follow_trunk" {
                selectedRegionByEgress.removeValue(forKey: egID)
            } else if let reg = request["region"] as? String, !reg.isEmpty {
                selectedRegionByEgress[egID] = reg
            }
        }
    }

    var subscriptionsMap: [String: Any] {
        let nowIso = ISO8601DateFormatter().string(from: Date().addingTimeInterval(-3600))
        return [
            "cloud_primary": [
                "name": "云端主力节点池 · BGP",
                "enabled": true,
                "imported": false,
                "hasUrl": true,
                "hasInfoUrl": false,
                "userAgent": "clash.meta",
                "quotaResetDay": 15,
                "nodeCount": 42,
                "updatedAt": nowIso,
                "quota": [
                    "state": "available",
                    "remaining_bytes": Int64(340) * 1024 * 1024 * 1024,
                    "total_bytes": Int64(500) * 1024 * 1024 * 1024,
                ],
            ],
            "cloud_reserve": [
                "name": "云端灾备按量包 · 买断",
                "enabled": true,
                "imported": false,
                "hasUrl": true,
                "hasInfoUrl": false,
                "userAgent": "clash.meta",
                "nodeCount": 18,
                "updatedAt": nowIso,
                "quota": [
                    "state": "available",
                    "remaining_bytes": Int64(180) * 1024 * 1024 * 1024,
                    "total_bytes": Int64(200) * 1024 * 1024 * 1024,
                ],
            ],
        ]
    }

    var eventsArray: [[String: Any]] {
        let now = Int64(Date().timeIntervalSince1970)
        return [
            ["id": 1, "at": now - 30, "action": "cloud.sync", "message": "已从 OPL Cloud 自动下发 2 份授权订阅与 2 个可信 Wi-Fi", "ok": true],
            ["id": 2, "at": now - 95, "action": "egress.select", "message": "OpenAI 自动锁定最优美国低抖动节点 (US-SanJose-03)", "egress_id": "openai", "region_id": "usa", "leaf": "US-SanJose-03", "ok": true],
            ["id": 3, "at": now - 210, "action": "egress.auto", "message": "海外加速主干完成六桶延迟实测，优先香港专线 (38 ms)", "egress_id": "overseas", "region_id": "hong_kong", "leaf": "HK-IPLC-01", "ok": true],
        ]
    }

    func statusObject() -> [String: Any] {
        let services: [[String: Any]] = [
            ["id": "cn_services", "display_name": "国内常见站点", "business_group": "media", "egress_id": "direct", "state": "normal", "data_path": "direct", "qualification": ["state": "not_required", "probe_ids": [String](), "results": [Any]()]],
            ["id": "apple_cn", "display_name": "Apple 中国服务", "business_group": "media", "egress_id": "direct", "state": "normal", "data_path": "direct", "qualification": ["state": "not_required", "probe_ids": [String](), "results": [Any]()]],
            ["id": "gemini", "display_name": "Gemini", "business_group": "ai", "egress_id": "gemini", "state": "normal", "data_path": "preferred", "region_id": "japan", "provider_id": "cloud_primary", "selected_leaf": "JP-Tokyo-02", "qualification": ["state": "passed", "probe_ids": ["gemini_web"], "sampled_at": Int64(Date().timeIntervalSince1970) - 45, "results": [["id": "gemini_web", "label": "Gemini Web", "service": "gemini", "mode": "required", "kind": "http", "ok": true, "delay_ms": 62, "eligibility": "supported", "country": "JP"]]]],
            ["id": "openai", "display_name": "OpenAI", "business_group": "ai", "egress_id": "openai", "state": "normal", "data_path": "preferred", "region_id": "usa", "provider_id": "cloud_primary", "selected_leaf": "US-SanJose-03", "qualification": ["state": "passed", "probe_ids": ["openai_web"], "sampled_at": Int64(Date().timeIntervalSince1970) - 45, "results": [["id": "openai_web", "label": "ChatGPT / API", "service": "openai", "mode": "required", "kind": "http", "ok": true, "delay_ms": 148, "eligibility": "supported", "country": "US"]]]],
            ["id": "gmail", "display_name": "Gmail", "business_group": "media", "egress_id": "gmail", "state": "normal", "data_path": "preferred", "region_id": "singapore", "provider_id": "cloud_primary", "selected_leaf": "SG-Equinix-01", "qualification": ["state": "not_required", "probe_ids": [String](), "results": [Any]()]],
            ["id": "disney-plus", "display_name": "Disney+", "business_group": "media", "egress_id": "disney", "state": "normal", "data_path": "preferred", "region_id": "singapore", "provider_id": "cloud_primary", "selected_leaf": "SG-Equinix-01", "qualification": ["state": "passed", "probe_ids": ["disney_web"], "sampled_at": Int64(Date().timeIntervalSince1970) - 45, "results": [["id": "disney_web", "label": "Disney+ 解锁", "service": "disney-plus", "mode": "required", "kind": "http", "ok": true, "delay_ms": 54, "eligibility": "supported", "country": "SG"]]]],
            ["id": "github", "display_name": "GitHub", "business_group": "ai", "egress_id": "overseas", "state": "normal", "data_path": "preferred", "region_id": "hong_kong", "provider_id": "cloud_primary", "selected_leaf": "HK-IPLC-01", "qualification": ["state": "not_required", "probe_ids": [String](), "results": [Any]()]],
        ]

        let nowSec = Int64(Date().timeIntervalSince1970)
        func demoMeasurement(bestDelay: Int, entries: [(String, String, Int)]) -> [String: Any] {
            [
                "sampled_at": nowSec - 35,
                "best_delay_ms": bestDelay,
                "measured_count": entries.count,
                "exclusions": [String: Int](),
                "entries": entries.map { (prov, reg, ms) in
                    [
                        "provider_id": prov,
                        "region_id": reg,
                        "ok": true,
                        "delay_ms": ms,
                        "quota_state": "available",
                        "reason": NSNull(),
                        "measurement_reason": NSNull(),
                    ] as [String: Any]
                },
            ]
        }

        let regions: [[String: Any]] = [
            ["id": "hong_kong", "flag": "🇭🇰", "display_name": "香港", "mode": "automatic", "selected": true, "provider_count": 2, "available_provider_count": 2, "node_count": 18, "available_node_count": 18, "available_count": 18, "candidate_count": 18, "node_count_known": true, "last_best_delay_ms": 38, "delay_sample_count": 4, "average_best_delay_ms": 41, "delay_sampled_at": nowSec - 35, "measurement": demoMeasurement(bestDelay: 38, entries: [("cloud_primary", "hong_kong", 38), ("cloud_reserve", "hong_kong", 64)])],
            ["id": "japan", "flag": "🇯🇵", "display_name": "日本", "mode": "automatic", "selected": true, "provider_count": 2, "available_provider_count": 2, "node_count": 14, "available_node_count": 14, "available_count": 14, "candidate_count": 14, "node_count_known": true, "last_best_delay_ms": 62, "delay_sample_count": 4, "average_best_delay_ms": 65, "delay_sampled_at": nowSec - 35, "measurement": demoMeasurement(bestDelay: 62, entries: [("cloud_primary", "japan", 62), ("cloud_reserve", "japan", 79)])],
            ["id": "singapore", "flag": "🇸🇬", "display_name": "新加坡", "mode": "automatic", "selected": true, "provider_count": 2, "available_provider_count": 2, "node_count": 12, "available_node_count": 12, "available_count": 12, "candidate_count": 12, "node_count_known": true, "last_best_delay_ms": 54, "delay_sample_count": 4, "average_best_delay_ms": 57, "delay_sampled_at": nowSec - 35, "measurement": demoMeasurement(bestDelay: 54, entries: [("cloud_primary", "singapore", 54), ("cloud_reserve", "singapore", 72)])],
            ["id": "usa", "flag": "🇺🇸", "display_name": "美国", "mode": "automatic", "selected": true, "provider_count": 2, "available_provider_count": 2, "node_count": 16, "available_node_count": 16, "available_count": 16, "candidate_count": 16, "node_count_known": true, "last_best_delay_ms": 148, "delay_sample_count": 4, "average_best_delay_ms": 152, "delay_sampled_at": nowSec - 35, "measurement": demoMeasurement(bestDelay: 148, entries: [("cloud_primary", "usa", 148), ("cloud_reserve", "usa", 164)])],
        ]

        func egressItem(id: String, name: String, order: Int, defaultReg: String, leaf: String, delay: Int, fallback: String?) -> [String: Any] {
            let manualReg = selectedRegionByEgress[id] ?? nil
            let effectiveReg = manualReg ?? defaultReg
            return [
                "id": id,
                "display_name": name,
                "display_order": order,
                "enabled": true,
                "mode": manualReg != nil ? "manual" : "automatic",
                "user_mode": manualReg != nil ? "manual_region" : "automatic",
                "manual_region_id": manualReg as Any,
                "fallback_egress": fallback as Any,
                "route_unit_ids": [String](),
                "state": "normal",
                "data_path": "preferred",
                "selected_leaf": leaf,
                "provider_id": "cloud_primary",
                "region_id": effectiveReg,
                "role": "primary",
                "delay_ms": delay,
                "selectable_regions": ["hong_kong", "japan", "singapore", "usa"],
                "temporary": false,
                "qualification": ["state": "passed", "probe_ids": [String](), "results": [Any]()],
            ]
        }

        let egresses: [[String: Any]] = [
            egressItem(id: "overseas", name: "海外加速", order: 10, defaultReg: "hong_kong", leaf: "HK-IPLC-01", delay: 38, fallback: nil),
            egressItem(id: "gemini", name: "Gemini", order: 20, defaultReg: "japan", leaf: "JP-Tokyo-02", delay: 62, fallback: "overseas"),
            egressItem(id: "openai", name: "OpenAI", order: 25, defaultReg: "usa", leaf: "US-SanJose-03", delay: 148, fallback: "overseas"),
            egressItem(id: "gmail", name: "Gmail", order: 40, defaultReg: "singapore", leaf: "SG-Equinix-01", delay: 54, fallback: "overseas"),
            egressItem(id: "disney", name: "Disney+", order: 50, defaultReg: "singapore", leaf: "SG-Equinix-01", delay: 54, fallback: "overseas"),
        ]

        func card(id: String, name: String, preset: String, egress: String, cardEg: String) -> [String: Any] {
            let base = cardTrunkOverrides[id] ?? preset
            let act = cardActivation[id] ?? "follow_trunk"
            let manualReg = selectedRegionByEgress[cardEg] ?? nil
            return [
                "id": id,
                "display_name": name,
                "is_custom": false,
                "preset_trunk": preset,
                "base_trunk": base,
                "trunk_customized": base != preset,
                "activation": act,
                "temporary": act == "temporary",
                "egress_id": act == "follow_trunk" ? base : egress,
                "card_egress_id": cardEg,
                "target_mode": act == "follow_trunk" ? "follow_trunk" : (manualReg != nil ? "region" : "auto"),
                "manual_region_id": manualReg as Any,
                "allow_regions": [String](),
                "exclude_regions": [String](),
                "selectable_regions": ["hong_kong", "japan", "singapore", "usa"],
                "rules": [String](),
                "custom_rules": [Any](),
                "extra_rules": [Any](),
                "state": "normal",
                "region_id": manualReg as Any,
            ]
        }

        let serviceCards: [[String: Any]] = [
            card(id: "cn_services", name: "国内常见站点", preset: "direct", egress: "direct", cardEg: "cn_services"),
            card(id: "apple_cn", name: "Apple 中国服务", preset: "direct", egress: "direct", cardEg: "apple_cn"),
            card(id: "gemini", name: "Gemini", preset: "overseas", egress: "gemini", cardEg: "gemini"),
            card(id: "openai", name: "OpenAI", preset: "overseas", egress: "openai", cardEg: "openai"),
            card(id: "gmail", name: "Gmail", preset: "overseas", egress: "gmail", cardEg: "gmail"),
            card(id: "disney-plus", name: "Disney+", preset: "overseas", egress: "disney", cardEg: "disney"),
            card(id: "github", name: "GitHub", preset: "overseas", egress: "overseas", cardEg: "github"),
        ]

        let providers: [[String: Any]] = [
            [
                "id": "cloud_primary",
                "display_name": "云端主力节点池 · BGP",
                "subscription_section": "cloud_primary",
                "role": "primary",
                "billing": "subscription",
                "selected": true,
                "region_count": 4,
                "available_region_count": 4,
                "node_count": 42,
                "available_node_count": 40,
                "candidate_count": 42,
                "available_count": 40,
                "node_count_known": true,
                "best_delay_ms": 38,
                "last_best_delay_ms": 38,
                "delay_sample_count": 4,
                "average_best_delay_ms": 41,
                "delay_sampled_at": nowSec - 35,
                "measurement": demoMeasurement(bestDelay: 38, entries: [("cloud_primary", "hong_kong", 38), ("cloud_primary", "singapore", 54), ("cloud_primary", "japan", 62), ("cloud_primary", "usa", 148)]),
                "quota": subscriptionsMap["cloud_primary"].flatMap { ($0 as? [String: Any])?["quota"] } ?? ["state": "available"],
            ],
            [
                "id": "cloud_reserve",
                "display_name": "云端灾备按量包 · 买断",
                "subscription_section": "cloud_reserve",
                "role": "reserve",
                "billing": "buyout",
                "selected": false,
                "region_count": 4,
                "available_region_count": 4,
                "node_count": 18,
                "available_node_count": 17,
                "candidate_count": 18,
                "available_count": 17,
                "node_count_known": true,
                "best_delay_ms": 64,
                "last_best_delay_ms": 64,
                "delay_sample_count": 4,
                "average_best_delay_ms": 68,
                "delay_sampled_at": nowSec - 35,
                "measurement": demoMeasurement(bestDelay: 64, entries: [("cloud_reserve", "hong_kong", 64), ("cloud_reserve", "singapore", 72), ("cloud_reserve", "japan", 79), ("cloud_reserve", "usa", 164)]),
                "quota": subscriptionsMap["cloud_reserve"].flatMap { ($0 as? [String: Any])?["quota"] } ?? ["state": "available"],
            ],
        ]

        return [
            "revision": "demo",
            "operating_mode": "netfleet",
            "active": true,
            "egresses": egresses,
            "route_units": [Any](),
            "services": services,
            "service_cards": serviceCards,
            "business_groups": [
                ["id": "ai", "display_name": "AI 与开发", "display_order": 10, "service_ids": ["gemini", "openai", "github"]],
                ["id": "media", "display_name": "流媒体与日常", "display_order": 20, "service_ids": ["disney-plus", "gmail", "cn_services"]],
            ],
            "providers": providers,
            "regions": regions,
            "subscriptions": [
                [
                    "section": "cloud_primary",
                    "name": "云端主力节点池 · BGP",
                    "cache_present": true,
                    "node_count": 42,
                    "last_result": "updated",
                ],
                [
                    "section": "cloud_reserve",
                    "name": "云端灾备按量包 · 买断",
                    "cache_present": true,
                    "node_count": 18,
                    "last_result": "updated",
                ],
            ],
            "runtime": [
                "controller_available": true,
                "netfleet_present": true,
                "mihomo_running": true,
                "runtime_ok": true,
                "running": true,
            ],
            "selection": [
                "automation_paused": false,
                "automatic_egress_ids": ["overseas"],
                "paused_egress_ids": [String](),
            ],
        ]
    }
}

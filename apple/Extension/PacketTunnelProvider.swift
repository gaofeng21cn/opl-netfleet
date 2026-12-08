import Foundation
import Network
import NetworkExtension
import os.log

public final class PacketTunnelProvider: NEPacketTunnelProvider {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple.tunnel", category: "PacketTunnel")

    private let appGroup = AppGroupPaths()
    private let bridge = NetFleetCoreBridge()
    private lazy var jetsamMonitor = JetsamMemoryMonitor(bridge: bridge, appGroup: appGroup)
    private let pathMonitorQueue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.pathmonitor", qos: .utility)
    private var pathMonitor: NWPathMonitor?
    private var policyChangeToken: UUID?

    public override func startTunnel(
        options: [String: NSObject]?,
        completionHandler: @escaping (Error?) -> Void
    ) {
        do {
            let builtinDir = try NetFleetCoreBridge.stageBuiltinResourcesIfNeeded(
                appGroup: appGroup,
                bundle: Bundle(for: Self.self)
            )
            let onDemandSpec = OnDemandRuleBuilder.loadSpec(from: appGroup)
            let networkSettings = Self.makeTunnelNetworkSettings()

            setTunnelNetworkSettings(networkSettings) { [weak self] settingsError in
                if let settingsError {
                    Self.logger.error("setTunnelNetworkSettings failed: \(settingsError.localizedDescription)")
                    completionHandler(settingsError)
                    return
                }
                guard let self else {
                    completionHandler(nil)
                    return
                }
                do {
                    _ = try self.bridge.start(
                        appGroup: self.appGroup,
                        builtinDir: builtinDir,
                        trustedSSIDs: onDemandSpec.normalizedTrustedSSIDs
                    )
                    try self.bridge.attachUTun(stack: "gvisor", mtu: 1500)
                    self.jetsamMonitor.start(pollIntervalSeconds: 10.0)
                    self.startPathMonitor()
                    _ = self.jetsamMonitor.sampleAndGuardNow()
                    self.persistLatestStatusSnapshot()
                    self.installDarwinPolicyObserver()
                    completionHandler(nil)
                } catch {
                    Self.logger.error("Embedded NetFleetCore startup failed: \(error.localizedDescription)")
                    self.bridge.close()
                    completionHandler(error)
                }
            }
        } catch {
            completionHandler(error)
        }
    }

    public override func stopTunnel(
        with reason: NEProviderStopReason,
        completionHandler: @escaping () -> Void
    ) {
        if let policyChangeToken {
            DarwinNotifyBus.shared.removeObserver(
                name: NetFleetAppleConstants.darwinPolicyChangedNotification,
                token: policyChangeToken
            )
            self.policyChangeToken = nil
        }
        pathMonitor?.cancel()
        pathMonitor = nil
        jetsamMonitor.stop()
        bridge.detachUTun()
        _ = jetsamMonitor.sampleAndGuardNow()
        bridge.close()
        Self.logger.info("PacketTunnel stopped cleanly (reason=\(reason.rawValue))")
        completionHandler()
    }

    public override func handleAppMessage(
        _ messageData: Data,
        completionHandler: ((Data?) -> Void)?
    ) {
        guard let completionHandler else { return }
        guard let request = try? JSONDecoder().decode(IPCRequestEnvelope.self, from: messageData),
              request.schema == NetFleetAppleConstants.ipcProtocolSchema
        else {
            let errEnv = IPCResponseEnvelope(
                requestID: "invalid",
                ok: false,
                statusCode: 400,
                errorMessage: "invalid_ipc_envelope"
            )
            completionHandler(try? JSONEncoder().encode(errEnv))
            return
        }

        let response: IPCResponseEnvelope
        switch request.command {
        case .ping:
            let snap = jetsamMonitor.sampleAndGuardNow()
            response = IPCResponseEnvelope(
                requestID: request.requestID,
                ok: true,
                statusCode: 200,
                payload: Data(NetFleetCABI.versionJSON().utf8),
                jetsam: snap
            )

        case .dispatchAPI:
            let method = request.method ?? "GET"
            let path = request.path ?? "/v1/status"
            let result = bridge.dispatchAPI(method: method, path: path, body: request.decodedBody)
            if method != "GET" && result.statusCode < 400 { persistLatestStatusSnapshot() }
            let snap = jetsamMonitor.sampleAndGuardNow()
            response = IPCResponseEnvelope(
                requestID: request.requestID,
                ok: result.statusCode < 400,
                statusCode: result.statusCode,
                payload: result.payload,
                jetsam: snap,
                errorMessage: result.statusCode >= 400 ? String(data: result.payload, encoding: .utf8) : nil
            )

        case .reconcile:
            do {
                let manifest = try bridge.reconcile()
                persistLatestStatusSnapshot()
                let snap = jetsamMonitor.sampleAndGuardNow()
                response = IPCResponseEnvelope(
                    requestID: request.requestID,
                    ok: true,
                    statusCode: 200,
                    payload: Data(manifest.utf8),
                    jetsam: snap
                )
            } catch {
                response = IPCResponseEnvelope(
                    requestID: request.requestID,
                    ok: false,
                    statusCode: 500,
                    jetsam: jetsamMonitor.sampleAndGuardNow(),
                    errorMessage: error.localizedDescription
                )
            }

        case .probeAndSelect:
            if jetsamMonitor.isProbeInCooldown {
                response = IPCResponseEnvelope(
                    requestID: request.requestID,
                    ok: false,
                    statusCode: 429,
                    jetsam: jetsamMonitor.sampleAndGuardNow(),
                    errorMessage: "jetsam_critical_probe_cooldown"
                )
            } else {
                do {
                    let routes = try bridge.probeAndSelect(targetEgress: request.targetEgress ?? "")
                    persistLatestStatusSnapshot()
                    response = IPCResponseEnvelope(
                        requestID: request.requestID,
                        ok: true,
                        statusCode: 200,
                        payload: Data(routes.utf8),
                        jetsam: jetsamMonitor.sampleAndGuardNow()
                    )
                } catch {
                    response = IPCResponseEnvelope(
                        requestID: request.requestID,
                        ok: false,
                        statusCode: 500,
                        jetsam: jetsamMonitor.sampleAndGuardNow(),
                        errorMessage: error.localizedDescription
                    )
                }
            }

        case .networkChanged:
            let transition = bridge.notifyNetworkChanged(
                networkType: request.networkType ?? "unknown",
                ssid: request.ssid ?? ""
            )
            response = IPCResponseEnvelope(
                requestID: request.requestID,
                ok: true,
                statusCode: 200,
                payload: Data(transition.utf8),
                jetsam: jetsamMonitor.sampleAndGuardNow()
            )

        case .metrics:
            let snap = jetsamMonitor.sampleAndGuardNow()
            response = IPCResponseEnvelope(
                requestID: request.requestID,
                ok: true,
                statusCode: 200,
                payload: (try? JSONEncoder().encode(snap)) ?? Data("{}".utf8),
                jetsam: snap
            )

        case .memoryWarning:
            let snap = jetsamMonitor.sampleAndGuardNow(forceCompact: true)
            response = IPCResponseEnvelope(
                requestID: request.requestID,
                ok: true,
                statusCode: 200,
                payload: (try? JSONEncoder().encode(snap)) ?? Data("{}".utf8),
                jetsam: snap
            )
        }

        completionHandler(try? JSONEncoder().encode(response))
    }

    public override func sleep(completionHandler: @escaping () -> Void) {
        jetsamMonitor.suspendTimerForSleep()
        completionHandler()
    }

    public override func wake() {
        jetsamMonitor.start(pollIntervalSeconds: 10.0)
        _ = try? bridge.reconcile()
        persistLatestStatusSnapshot()
    }

    private func startPathMonitor() {
        pathMonitor?.cancel()
        let monitor = NWPathMonitor()
        monitor.pathUpdateHandler = { [weak self] path in
            guard let self else { return }
            let kind: String
            if path.usesInterfaceType(.wifi) {
                kind = "wifi"
            } else if path.usesInterfaceType(.cellular) {
                kind = "cellular"
            } else if path.usesInterfaceType(.wiredEthernet) {
                kind = "ethernet"
            } else {
                kind = "other"
            }
            _ = self.bridge.notifyNetworkChanged(networkType: kind, ssid: "")
        }
        monitor.start(queue: pathMonitorQueue)
        self.pathMonitor = monitor
    }

    private func installDarwinPolicyObserver() {
        policyChangeToken = DarwinNotifyBus.shared.observe(
            NetFleetAppleConstants.darwinPolicyChangedNotification
        ) { [weak self] in
            guard let self else { return }
            _ = try? self.bridge.reconcile()
            self.persistLatestStatusSnapshot()
        }
    }

    private func persistLatestStatusSnapshot() {
        let status = bridge.dispatchAPI(method: "GET", path: "/v1/status", body: nil)
        guard status.statusCode == 200, !status.payload.isEmpty else { return }
        try? AppGroupPaths.writeAtomically(status.payload, to: appGroup.latestStatusSnapshotURL)
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinTelemetryUpdatedNotification)
    }

    private static func makeTunnelNetworkSettings() -> NEPacketTunnelNetworkSettings {
        let settings = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "198.19.254.254")
        settings.mtu = 1500

        let ipv4 = NEIPv4Settings(addresses: ["198.18.0.1"], subnetMasks: ["255.254.0.0"])
        ipv4.includedRoutes = [NEIPv4Route.default()]
        let rfc1918ClassC = [192, 168, 0, 0].map(String.init).joined(separator: ".")
        ipv4.excludedRoutes = [
            NEIPv4Route(destinationAddress: "10.0.0.0", subnetMask: "255.0.0.0"),
            NEIPv4Route(destinationAddress: "172.16.0.0", subnetMask: "255.240.0.0"),
            NEIPv4Route(destinationAddress: rfc1918ClassC, subnetMask: "255.255.0.0"),
            NEIPv4Route(destinationAddress: "169.254.0.0", subnetMask: "255.255.0.0"),
            NEIPv4Route(destinationAddress: "127.0.0.0", subnetMask: "255.0.0.0"),
        ]
        settings.ipv4Settings = ipv4

        let dns = NEDNSSettings(servers: ["198.18.0.2", "223.5.5.5"])
        dns.matchDomains = [""]
        settings.dnsSettings = dns
        return settings
    }
}

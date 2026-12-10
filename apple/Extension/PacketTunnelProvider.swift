import Darwin
import Foundation
import Network
import NetworkExtension
import os.log

private final class PacketFlowSocketBridge: @unchecked Sendable {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple.tunnel", category: "PacketFlowBridge")

    private let lock = NSLock()
    private let ioQueue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.packetflow-io", qos: .userInitiated)
    private var fds: [Int32] = [-1, -1]
    private var readSource: DispatchSourceRead?
    private var stopped = false

    init() throws {
        var pair: [Int32] = [-1, -1]
        guard Darwin.socketpair(AF_UNIX, SOCK_DGRAM, 0, &pair) == 0 else {
            let code = errno
            throw NSError(
                domain: NSPOSIXErrorDomain,
                code: Int(code),
                userInfo: [NSLocalizedDescriptionKey: "socketpair failed: errno=\(code)"]
            )
        }
        var bufSize: Int32 = 262_144
        for fd in pair {
            _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_SNDBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
            _ = Darwin.setsockopt(fd, SOL_SOCKET, SO_RCVBUF, &bufSize, socklen_t(MemoryLayout<Int32>.size))
            let curFlags = Darwin.fcntl(fd, F_GETFL, 0)
            if curFlags >= 0 {
                _ = Darwin.fcntl(fd, F_SETFL, curFlags | FD_CLOEXEC)
            }
        }
        let bridgeFlags = Darwin.fcntl(pair[1], F_GETFL, 0)
        if bridgeFlags >= 0 {
            _ = Darwin.fcntl(pair[1], F_SETFL, bridgeFlags | O_NONBLOCK)
        }
        self.fds = pair
    }

    var coreFileDescriptor: Int32 {
        lock.lock()
        defer { lock.unlock() }
        return fds[0]
    }

    func start(packetFlow: NEPacketTunnelFlow) {
        lock.lock()
        guard !stopped, fds[1] >= 0 else {
            lock.unlock()
            return
        }
        let bridgeFD = fds[1]
        let source = DispatchSource.makeReadSource(fileDescriptor: bridgeFD, queue: ioQueue)
        source.setEventHandler { [weak self, weak packetFlow] in
            self?.drainCorePacketsToFlow(bridgeFD: bridgeFD, packetFlow: packetFlow)
        }
        self.readSource = source
        source.resume()
        lock.unlock()

        pumpFlowPacketsToCore(packetFlow: packetFlow, bridgeFD: bridgeFD)
    }

    func stop() {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        stopped = true
        let src = readSource
        readSource = nil
        let fd0 = fds[0]
        let fd1 = fds[1]
        fds = [-1, -1]
        lock.unlock()

        src?.cancel()
        if fd1 >= 0 { Darwin.close(fd1) }
        if fd0 >= 0 { Darwin.close(fd0) }
    }

    private func pumpFlowPacketsToCore(packetFlow: NEPacketTunnelFlow, bridgeFD: Int32) {
        packetFlow.readPackets { [weak self, weak packetFlow] packets, protocols in
            guard let self else { return }
            self.lock.lock()
            let active = !self.stopped && self.fds[1] == bridgeFD
            self.lock.unlock()
            guard active else { return }

            for (idx, packet) in packets.enumerated() where idx < protocols.count {
                var familyBE = UInt32(truncating: protocols[idx]).bigEndian
                var framed = Data(capacity: 4 + packet.count)
                withUnsafeBytes(of: &familyBE) { framed.append(contentsOf: $0) }
                framed.append(packet)

                framed.withUnsafeBytes { raw in
                    guard let base = raw.baseAddress else { return }
                    var rc = Darwin.send(bridgeFD, base, framed.count, 0)
                    if rc < 0 && (errno == EAGAIN || errno == ENOBUFS) {
                        var pfd = pollfd(fd: bridgeFD, events: Int16(POLLOUT), revents: 0)
                        if Darwin.poll(&pfd, 1, 20) > 0 {
                            rc = Darwin.send(bridgeFD, base, framed.count, 0)
                        }
                    }
                    if rc < 0 && errno != EAGAIN && errno != EBADF && errno != EPIPE {
                        Self.logger.debug("PacketFlowBridge send errno=\(errno)")
                    }
                }
            }

            if let packetFlow {
                self.pumpFlowPacketsToCore(packetFlow: packetFlow, bridgeFD: bridgeFD)
            }
        }
    }

    private func drainCorePacketsToFlow(bridgeFD: Int32, packetFlow: NEPacketTunnelFlow?) {
        guard let packetFlow else { return }
        lock.lock()
        let active = !stopped && fds[1] == bridgeFD
        lock.unlock()
        guard active else { return }

        var outPackets: [Data] = []
        var outProtocols: [NSNumber] = []
        var scratch = [UInt8](repeating: 0, count: 4096)

        while true {
            let n = scratch.withUnsafeMutableBytes { buf in
                Darwin.recv(bridgeFD, buf.baseAddress, buf.count, 0)
            }
            if n < 0 {
                if errno == EAGAIN || errno == EWOULDBLOCK || errno == EINTR {
                    break
                }
                break
            }
            if n <= 4 {
                if n == 0 { break }
                continue
            }
            let proto = (UInt32(scratch[0]) << 24)
                | (UInt32(scratch[1]) << 16)
                | (UInt32(scratch[2]) << 8)
                | UInt32(scratch[3])
            outPackets.append(Data(scratch[4..<n]))
            outProtocols.append(NSNumber(value: proto))
            if outPackets.count >= 64 {
                break
            }
        }

        if !outPackets.isEmpty {
            packetFlow.writePackets(outPackets, withProtocols: outProtocols)
        }
    }
}

public final class PacketTunnelProvider: NEPacketTunnelProvider {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple.tunnel", category: "PacketTunnel")

    private let appGroup = AppGroupPaths()
    private let bridge = NetFleetCoreBridge()
    private lazy var jetsamMonitor = JetsamMemoryMonitor(bridge: bridge, appGroup: appGroup)
    private let pathMonitorQueue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.pathmonitor", qos: .utility)
    private let probeQueue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.prober", qos: .utility)
    private let probeStateLock = NSLock()
    private var probeInFlight = false
    private var pendingProbeAfterFlight = false
    private var periodicProbeTimer: DispatchSourceTimer?
    private var packetFlowBridge: PacketFlowSocketBridge?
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
                    self?.persistStartupError(settingsError)
                    completionHandler(settingsError)
                    return
                }
                guard let self else {
                    completionHandler(nil)
                    return
                }
                do {
                    try? FileManager.default.removeItem(at: self.appGroup.lastTunnelErrorURL)
                    let directFD = NetFleetCABI.discoverUtunFD()
                    var startedWithDirectUtun = false
                    if directFD >= 0 {
                        do {
                            _ = try self.bridge.start(
                                appGroup: self.appGroup,
                                builtinDir: builtinDir,
                                trustedSSIDs: onDemandSpec.normalizedTrustedSSIDs,
                                tunFD: directFD,
                                stack: "gvisor",
                                mtu: 1500
                            )
                            startedWithDirectUtun = true
                            Self.logger.info("Attached direct NE utun FD \(directFD)")
                        } catch {
                            Self.logger.warning("Direct utun FD \(directFD) attach failed (\(error.localizedDescription)); falling back to PacketFlowSocketBridge")
                        }
                    } else {
                        Self.logger.notice("No kernel utun FD found; using PacketFlowSocketBridge")
                    }

                    if !startedWithDirectUtun {
                        let flowBridge = try PacketFlowSocketBridge()
                        do {
                            _ = try self.bridge.start(
                                appGroup: self.appGroup,
                                builtinDir: builtinDir,
                                trustedSSIDs: onDemandSpec.normalizedTrustedSSIDs,
                                tunFD: flowBridge.coreFileDescriptor,
                                stack: "gvisor",
                                mtu: 1500
                            )
                            self.packetFlowBridge = flowBridge
                            flowBridge.start(packetFlow: self.packetFlow)
                            Self.logger.info("Attached PacketFlowSocketBridge FD \(flowBridge.coreFileDescriptor)")
                        } catch {
                            flowBridge.stop()
                            throw error
                        }
                    }

                    self.jetsamMonitor.start(pollIntervalSeconds: 10.0)
                    self.startPathMonitor()
                    _ = self.jetsamMonitor.sampleAndGuardNow()
                    self.persistLatestStatusSnapshot()
                    self.installDarwinPolicyObserver()
                    self.startPeriodicProbeTimer()
                    completionHandler(nil)
                    self.scheduleProbeAndSelect(reason: "startup")
                } catch {
                    Self.logger.error("Embedded NetFleetCore startup failed: \(error.localizedDescription)")
                    self.persistStartupError(error)
                    self.packetFlowBridge?.stop()
                    self.packetFlowBridge = nil
                    self.bridge.close()
                    completionHandler(error)
                }
            }
        } catch {
            persistStartupError(error)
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
        stopPeriodicProbeTimer()
        pathMonitor?.cancel()
        pathMonitor = nil
        jetsamMonitor.stop()
        bridge.detachUTun()
        _ = jetsamMonitor.sampleAndGuardNow()
        bridge.close()
        packetFlowBridge?.stop()
        packetFlowBridge = nil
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
                scheduleProbeAndSelect(reason: "reconcile")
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
        stopPeriodicProbeTimer()
        completionHandler()
    }

    public override func wake() {
        jetsamMonitor.start(pollIntervalSeconds: 10.0)
        startPeriodicProbeTimer()
        _ = try? bridge.reconcile()
        persistLatestStatusSnapshot()
        scheduleProbeAndSelect(reason: "wake")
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
            self.scheduleProbeAndSelect(reason: "policy_changed")
        }
    }

    private func startPeriodicProbeTimer() {
        stopPeriodicProbeTimer()
        let timer = DispatchSource.makeTimerSource(queue: probeQueue)
        timer.schedule(deadline: .now() + 600.0, repeating: 600.0, leeway: .seconds(30))
        timer.setEventHandler { [weak self] in
            self?.scheduleProbeAndSelect(reason: "periodic")
        }
        timer.resume()
        periodicProbeTimer = timer
    }

    private func stopPeriodicProbeTimer() {
        periodicProbeTimer?.cancel()
        periodicProbeTimer = nil
    }

    private func scheduleProbeAndSelect(reason: String) {
        probeStateLock.lock()
        if probeInFlight {
            pendingProbeAfterFlight = true
            probeStateLock.unlock()
            return
        }
        probeInFlight = true
        probeStateLock.unlock()

        probeQueue.async { [weak self] in
            guard let self else { return }
            if !self.jetsamMonitor.isProbeInCooldown {
                do {
                    _ = try self.bridge.probeAndSelect(targetEgress: "")
                    self.persistLatestStatusSnapshot()
                    _ = self.jetsamMonitor.sampleAndGuardNow()
                    Self.logger.info("Auto ProbeAndSelect completed (reason=\(reason))")
                } catch {
                    Self.logger.warning("Auto ProbeAndSelect failed (reason=\(reason)): \(error.localizedDescription)")
                }
            }
            self.probeStateLock.lock()
            self.probeInFlight = false
            let shouldRerun = self.pendingProbeAfterFlight
            self.pendingProbeAfterFlight = false
            self.probeStateLock.unlock()

            if shouldRerun {
                self.scheduleProbeAndSelect(reason: "coalesced")
            }
        }
    }

    private func persistStartupError(_ error: Error) {
        let payload: [String: Any] = [
            "at": Int64(Date().timeIntervalSince1970),
            "error": error.localizedDescription,
        ]
        if let data = try? JSONSerialization.data(withJSONObject: payload) {
            try? AppGroupPaths.writeAtomically(data, to: appGroup.lastTunnelErrorURL)
        }
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinTelemetryUpdatedNotification)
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
            NEIPv4Route(destinationAddress: "224.0.0.0", subnetMask: "240.0.0.0"),
            NEIPv4Route(destinationAddress: "255.255.255.255", subnetMask: "255.255.255.255"),
        ]
        settings.ipv4Settings = ipv4

        let dns = NEDNSSettings(servers: ["198.19.0.2"])
        dns.matchDomains = [""]
        dns.matchDomainsNoSearch = true
        settings.dnsSettings = dns
        return settings
    }
}

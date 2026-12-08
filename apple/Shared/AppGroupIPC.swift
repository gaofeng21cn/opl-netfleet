import CoreFoundation
import Foundation
import NetworkExtension

public enum IPCCommandKind: String, Codable, Sendable {
    case ping
    case dispatchAPI = "dispatch_api"
    case reconcile
    case probeAndSelect = "probe_and_select"
    case networkChanged = "network_changed"
    case metrics
    case memoryWarning = "memory_warning"
}

public struct IPCRequestEnvelope: Codable, Sendable {
    public var schema: String
    public var requestID: String
    public var command: IPCCommandKind
    public var method: String?
    public var path: String?
    public var targetEgress: String?
    public var networkType: String?
    public var ssid: String?
    public var bodyBase64: String?

    public init(
        command: IPCCommandKind,
        method: String? = nil,
        path: String? = nil,
        targetEgress: String? = nil,
        networkType: String? = nil,
        ssid: String? = nil,
        body: Data? = nil,
        requestID: String = UUID().uuidString
    ) {
        self.schema = NetFleetAppleConstants.ipcProtocolSchema
        self.requestID = requestID
        self.command = command
        self.method = method
        self.path = path
        self.targetEgress = targetEgress
        self.networkType = networkType
        self.ssid = ssid
        self.bodyBase64 = body?.base64EncodedString()
    }

    public var decodedBody: Data? {
        guard let bodyBase64, !bodyBase64.isEmpty else { return nil }
        return Data(base64Encoded: bodyBase64)
    }
}

public struct JetsamSnapshot: Codable, Equatable, Sendable {
    public var timestampUnixMs: Int64
    public var physFootprintBytes: UInt64
    public var residentBytes: UInt64
    public var goHeapInuseBytes: UInt64
    public var goSysBytes: UInt64
    public var goroutines: Int
    public var hardLimitBytes: UInt64
    public var pressureLevel: String
    public var compactionCount: Int
    public var lastFreedBytes: Int64
    public var probeCooldownUntilUnixMs: Int64

    public init(
        timestampUnixMs: Int64,
        physFootprintBytes: UInt64,
        residentBytes: UInt64,
        goHeapInuseBytes: UInt64,
        goSysBytes: UInt64,
        goroutines: Int,
        hardLimitBytes: UInt64,
        pressureLevel: String,
        compactionCount: Int,
        lastFreedBytes: Int64 = 0,
        probeCooldownUntilUnixMs: Int64 = 0
    ) {
        self.timestampUnixMs = timestampUnixMs
        self.physFootprintBytes = physFootprintBytes
        self.residentBytes = residentBytes
        self.goHeapInuseBytes = goHeapInuseBytes
        self.goSysBytes = goSysBytes
        self.goroutines = goroutines
        self.hardLimitBytes = hardLimitBytes
        self.pressureLevel = pressureLevel
        self.compactionCount = compactionCount
        self.lastFreedBytes = lastFreedBytes
        self.probeCooldownUntilUnixMs = probeCooldownUntilUnixMs
    }

    public var footprintRatio: Double {
        guard hardLimitBytes > 0 else { return 0 }
        return Double(physFootprintBytes) / Double(hardLimitBytes)
    }
}

public struct IPCResponseEnvelope: Codable, Sendable {
    public var schema: String
    public var requestID: String
    public var ok: Bool
    public var statusCode: Int
    public var payloadBase64: String?
    public var jetsam: JetsamSnapshot?
    public var errorMessage: String?

    public init(
        requestID: String,
        ok: Bool,
        statusCode: Int = 200,
        payload: Data? = nil,
        jetsam: JetsamSnapshot? = nil,
        errorMessage: String? = nil
    ) {
        self.schema = NetFleetAppleConstants.ipcProtocolSchema
        self.requestID = requestID
        self.ok = ok
        self.statusCode = statusCode
        self.payloadBase64 = payload?.base64EncodedString()
        self.jetsam = jetsam
        self.errorMessage = errorMessage
    }

    public var decodedPayload: Data {
        guard let payloadBase64, let data = Data(base64Encoded: payloadBase64) else { return Data() }
        return data
    }

    public var decodedUTF8String: String {
        String(data: decodedPayload, encoding: .utf8) ?? ""
    }
}

public enum AppGroupIPCError: LocalizedError {
    case tunnelNotConnected
    case emptyProviderResponse
    case malformedEnvelope
    case remoteFailure(statusCode: Int, message: String)

    public var errorDescription: String? {
        switch self {
        case .tunnelNotConnected:
            return "隧道扩展当前未激活（可能处于可信 Wi-Fi 自动旁路或已停止状态）。"
        case .emptyProviderResponse:
            return "隧道扩展未返回有效的 IPC 响应帧。"
        case .malformedEnvelope:
            return "IPC 消息帧协议版本或结构不匹配。"
        case let .remoteFailure(code, message):
            return "隧道控制面调用失败 (HTTP \(code)): \(message)"
        }
    }
}

public final class DarwinNotifyBus: @unchecked Sendable {
    public static let shared = DarwinNotifyBus()

    private let lock = NSLock()
    private var handlers: [String: [UUID: @Sendable () -> Void]] = [:]

    private init() {}

    public func post(_ name: String) {
        let center = CFNotificationCenterGetDarwinNotifyCenter()
        CFNotificationCenterPostNotification(center, CFNotificationName(name as CFString), nil, nil, true)
    }

    @discardableResult
    public func observe(_ name: String, handler: @escaping @Sendable () -> Void) -> UUID {
        let token = UUID()
        lock.lock()
        let isFirstObserver = (handlers[name]?.isEmpty ?? true)
        handlers[name, default: [:]][token] = handler
        lock.unlock()

        if isFirstObserver {
            let center = CFNotificationCenterGetDarwinNotifyCenter()
            let observer = Unmanaged.passUnretained(self).toOpaque()
            CFNotificationCenterAddObserver(
                center,
                observer,
                { _, observerPtr, cfName, _, _ in
                    guard let observerPtr, let cfName else { return }
                    let bus = Unmanaged<DarwinNotifyBus>.fromOpaque(observerPtr).takeUnretainedValue()
                    bus.dispatch(name: cfName.rawValue as String)
                },
                name as CFString,
                nil,
                .deliverImmediately
            )
        }
        return token
    }

    public func removeObserver(name: String, token: UUID) {
        lock.lock()
        handlers[name]?.removeValue(forKey: token)
        let shouldUnregister = (handlers[name]?.isEmpty ?? true)
        if shouldUnregister {
            handlers.removeValue(forKey: name)
        }
        lock.unlock()

        if shouldUnregister {
            let center = CFNotificationCenterGetDarwinNotifyCenter()
            let observer = Unmanaged.passUnretained(self).toOpaque()
            CFNotificationCenterRemoveObserver(center, observer, CFNotificationName(name as CFString), nil)
        }
    }

    private func dispatch(name: String) {
        lock.lock()
        let callbacks = Array((handlers[name] ?? [:]).values)
        lock.unlock()
        for cb in callbacks { cb() }
    }
}

public enum TunnelSessionIPCClient {
    public static func send(
        _ request: IPCRequestEnvelope,
        via session: NETunnelProviderSession
    ) async throws -> IPCResponseEnvelope {
        guard session.status == .connected || session.status == .reasserting else {
            throw AppGroupIPCError.tunnelNotConnected
        }
        let encoded = try JSONEncoder().encode(request)
        let responseData: Data = try await withCheckedThrowingContinuation { continuation in
            do {
                try session.sendProviderMessage(encoded) { reply in
                    guard let reply, !reply.isEmpty else {
                        continuation.resume(throwing: AppGroupIPCError.emptyProviderResponse)
                        return
                    }
                    continuation.resume(returning: reply)
                }
            } catch {
                continuation.resume(throwing: error)
            }
        }
        guard let envelope = try? JSONDecoder().decode(IPCResponseEnvelope.self, from: responseData),
              envelope.schema == NetFleetAppleConstants.ipcProtocolSchema
        else {
            throw AppGroupIPCError.malformedEnvelope
        }
        if !envelope.ok {
            throw AppGroupIPCError.remoteFailure(
                statusCode: envelope.statusCode,
                message: envelope.errorMessage ?? envelope.decodedUTF8String
            )
        }
        return envelope
    }
}

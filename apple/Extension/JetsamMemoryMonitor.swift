import Darwin
import Foundation
import os.log

public final class JetsamMemoryMonitor: @unchecked Sendable {
    private static let logger = Logger(subsystem: "com.onepersonlab.netfleet.apple.tunnel", category: "JetsamGuard")

    private let bridge: NetFleetCoreBridge
    private let appGroup: AppGroupPaths
    private let queue = DispatchQueue(label: "com.onepersonlab.netfleet.apple.jetsam", qos: .utility)

    private var pressureSource: DispatchSourceMemoryPressure?
    private var timerSource: DispatchSourceTimer?
    private var compactionCount: Int = 0
    private var lastFreedBytes: Int64 = 0
    private var probeCooldownUntilUnixMs: Int64 = 0

    public init(bridge: NetFleetCoreBridge, appGroup: AppGroupPaths) {
        self.bridge = bridge
        self.appGroup = appGroup
    }

    deinit { stop() }

    public var isProbeInCooldown: Bool {
        queue.sync { Self.nowUnixMs() < probeCooldownUntilUnixMs }
    }

    public func start(pollIntervalSeconds: TimeInterval = 10.0) {
        queue.sync {
            stopLocked()
            let pressure = DispatchSource.makeMemoryPressureSource(eventMask: [.warning, .critical], queue: queue)
            pressure.setEventHandler { [weak self] in
                guard let self else { return }
                let forceCritical = pressure.data.contains(.critical)
                _ = self.evaluateLocked(kernelPressureOverride: forceCritical ? "critical" : "warning")
            }
            pressure.resume()
            self.pressureSource = pressure

            let timer = DispatchSource.makeTimerSource(queue: queue)
            timer.schedule(deadline: .now() + 2.0, repeating: pollIntervalSeconds, leeway: .seconds(2))
            timer.setEventHandler { [weak self] in
                _ = self?.evaluateLocked(kernelPressureOverride: nil)
            }
            timer.resume()
            self.timerSource = timer
        }
    }

    public func stop() { queue.sync { stopLocked() } }

    public func suspendTimerForSleep() {
        queue.sync {
            timerSource?.cancel()
            timerSource = nil
        }
    }

    @discardableResult
    public func sampleAndGuardNow(forceCompact: Bool = false) -> JetsamSnapshot {
        queue.sync { evaluateLocked(kernelPressureOverride: forceCompact ? "warning" : nil) }
    }

    private func stopLocked() {
        pressureSource?.cancel()
        pressureSource = nil
        timerSource?.cancel()
        timerSource = nil
    }

    private func evaluateLocked(kernelPressureOverride: String?) -> JetsamSnapshot {
        let beforeKernel = Self.currentKernelFootprint()
        let level = classifyPressure(physFootprint: beforeKernel.physFootprint, overrideLevel: kernelPressureOverride)

        var finalFootprint = beforeKernel.physFootprint
        var finalResident = beforeKernel.residentSize

        if level == "warning" || level == "critical" {
            _ = bridge.memoryWarning()
            compactionCount += 1
            if level == "critical" {
                probeCooldownUntilUnixMs = Self.nowUnixMs() + 60_000
            }
            let afterKernel = Self.currentKernelFootprint()
            lastFreedBytes = Int64(beforeKernel.physFootprint) - Int64(afterKernel.physFootprint)
            finalFootprint = afterKernel.physFootprint
            finalResident = afterKernel.residentSize
            Self.logger.notice("Jetsam compaction (\(level)): before=\(beforeKernel.physFootprint)B after=\(finalFootprint)B")
        }

        let goMetrics = bridge.runtimeMetrics()
        let snapshot = JetsamSnapshot(
            timestampUnixMs: Self.nowUnixMs(),
            physFootprintBytes: finalFootprint,
            residentBytes: finalResident,
            goHeapInuseBytes: goMetrics.heapInuseBytes,
            goSysBytes: goMetrics.sysBytes,
            goroutines: goMetrics.goroutines,
            hardLimitBytes: NetFleetAppleConstants.activeMemoryHardLimitBytes,
            pressureLevel: level,
            compactionCount: compactionCount,
            lastFreedBytes: lastFreedBytes,
            probeCooldownUntilUnixMs: probeCooldownUntilUnixMs
        )
        persistSnapshot(snapshot)
        return snapshot
    }

    private func classifyPressure(physFootprint: UInt64, overrideLevel: String?) -> String {
        if overrideLevel == "critical" { return "critical" }
        #if os(iOS)
        if physFootprint >= NetFleetAppleConstants.iOSJetsamCriticalThresholdBytes { return "critical" }
        if physFootprint >= NetFleetAppleConstants.iOSJetsamWarningThresholdBytes || overrideLevel == "warning" {
            return "warning"
        }
        return "nominal"
        #else
        let macWarn = (NetFleetAppleConstants.macOSExtensionBudgetBytes * 76) / 100
        let macCrit = (NetFleetAppleConstants.macOSExtensionBudgetBytes * 88) / 100
        if physFootprint >= macCrit { return "critical" }
        if physFootprint >= macWarn || overrideLevel == "warning" { return "warning" }
        return "nominal"
        #endif
    }

    private func persistSnapshot(_ snapshot: JetsamSnapshot) {
        guard let encoded = try? JSONEncoder().encode(snapshot) else { return }
        try? AppGroupPaths.writeAtomically(encoded, to: appGroup.jetsamLedgerURL)
        DarwinNotifyBus.shared.post(NetFleetAppleConstants.darwinTelemetryUpdatedNotification)
    }

    public static func currentKernelFootprint() -> (physFootprint: UInt64, residentSize: UInt64) {
        var info = task_vm_info_data_t()
        var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
        let kr: kern_return_t = withUnsafeMutablePointer(to: &info) { infoPtr in
            infoPtr.withMemoryRebound(to: integer_t.self, capacity: Int(count)) { intPtr in
                task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), intPtr, &count)
            }
        }
        guard kr == KERN_SUCCESS else { return (0, 0) }
        return (UInt64(info.phys_footprint), UInt64(info.resident_size))
    }

    private static func nowUnixMs() -> Int64 {
        Int64(Date().timeIntervalSince1970 * 1000.0)
    }
}

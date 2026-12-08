import SwiftUI

public struct NetworkSystemTabView: View {
    @ObservedObject var controller: TunnelManagerController
    @State private var draftSSID: String = ""
    @State private var draftMixedPortText: String = "7890"
    @State private var showRawStatusSnapshot: Bool = false

    public init(controller: TunnelManagerController) {
        self.controller = controller
    }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                trustedWiFiOnDemandSection
                #if os(macOS)
                macOSConvergenceSection
                #endif
                jetsamBudgetSection
                decisionEventsSection
                rawDiagnosticDisclosure
            }
            .padding(16)
        }
        .navigationTitle("网络与系统")
        .onAppear {
            draftMixedPortText = String(controller.macConvergence.mixedPort)
            controller.refreshMacLegacyInspection()
        }
    }

    private var trustedWiFiOnDemandSection: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Label("可信 Wi-Fi 硬件零开销旁路 (NEOnDemandRule)", systemImage: "wifi.router.fill")
                        .font(.headline)
                    Spacer()
                    Button("写入系统网络偏好") {
                        Task { await controller.installOrUpdateConfiguration() }
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)
                    .disabled(controller.isBusy)
                }

                Text("当连接至已部署 OPL NetFleet OpenWrt 透明网关的家庭或实验室 Wi-Fi 时，由 iOS / macOS 系统内核直接断开并卸载 PacketTunnel 扩展进程（0 MB 驻留、0 双重封装损耗）；离开可信 Wi-Fi 切入蜂窝或外部无线网时毫秒级自动接管。")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                Toggle("启用系统级按需网络接管与可信 SSID 自动旁路", isOn: $controller.onDemandSpec.enabled)
                Toggle("非可信 Wi-Fi 自动拉起隧道", isOn: $controller.onDemandSpec.connectOnUntrustedWiFi)
                    .disabled(!controller.onDemandSpec.enabled)
                #if os(iOS)
                Toggle("蜂窝移动数据自动拉起隧道", isOn: $controller.onDemandSpec.connectOnCellular)
                    .disabled(!controller.onDemandSpec.enabled)
                #endif

                Divider()

                if controller.onDemandSpec.normalizedTrustedSSIDs.isEmpty {
                    Text("当前未配置可信网关 SSID（所有网络下均保持本机隧道接管）。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                } else {
                    ForEach(controller.onDemandSpec.normalizedTrustedSSIDs, id: \.self) { ssid in
                        HStack {
                            Image(systemName: "checkmark.shield.fill")
                                .foregroundStyle(.green)
                            Text(ssid)
                                .font(.subheadline.weight(.medium))
                            Spacer()
                            Text("匹配时断开扩展 · 走网关直通")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                            Button(role: .destructive) {
                                controller.onDemandSpec.trustedWiFiSSIDs.removeAll {
                                    $0.trimmingCharacters(in: .whitespacesAndNewlines) == ssid
                                }
                            } label: {
                                Image(systemName: "minus.circle.fill")
                            }
                            .buttonStyle(.borderless)
                        }
                    }
                }

                HStack(spacing: 8) {
                    TextField("输入家庭或实验室 OpenWrt 网关 Wi-Fi SSID（区分大小写）", text: $draftSSID)
                        .textFieldStyle(.roundedBorder)
                    Button("添加 SSID") {
                        let clean = draftSSID.trimmingCharacters(in: .whitespacesAndNewlines)
                        guard !clean.isEmpty else { return }
                        if !controller.onDemandSpec.normalizedTrustedSSIDs.contains(clean) {
                            controller.onDemandSpec.trustedWiFiSSIDs.append(clean)
                        }
                        draftSSID = ""
                    }
                    .buttonStyle(.bordered)
                }
            }
        }
    }

    #if os(macOS)
    private var macOSConvergenceSection: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Label("macOS 向 NetworkExtension 统一架构渐进收敛", systemImage: "laptopcomputer.and.iphone")
                        .font(.headline)
                    Spacer()
                    NetFleetPillBadge(
                        controller.macConvergence.backendMode == .networkExtension ? "同构扩展模式" : "旧版守护兼容",
                        tint: controller.macConvergence.backendMode == .networkExtension ? .green : .orange
                    )
                }

                Text("将 macOS 桌面端从「特权 Helper 外部进程 + Unix Socket」渐进收敛至与 iOS 完全同构的「单进程 NEPacketTunnelProvider + Embedded Mihomo」，同时保留桌面命令行工具所需的本地 Mixed-Port 代理监听。")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                Picker("macOS 数据面承载模式", selection: $controller.macConvergence.backendMode) {
                    ForEach(MacEngineBackendMode.allCases) { mode in
                        Text(mode.displayTitle).tag(mode)
                    }
                }
                .pickerStyle(.radioGroup)

                Text(controller.macConvergence.backendMode.summaryText)
                    .font(.caption2)
                    .foregroundStyle(.secondary)

                if controller.macConvergence.backendMode == .networkExtension {
                    HStack(spacing: 12) {
                        Toggle(
                            "同时在本地监听 HTTP / SOCKS5 Mixed-Port 供终端 CLI 使用",
                            isOn: $controller.macConvergence.enableLocalMixedPortProxy
                        )
                        Spacer()
                        TextField("端口", text: $draftMixedPortText)
                            .textFieldStyle(.roundedBorder)
                            .frame(width: 84)
                            .disabled(!controller.macConvergence.enableLocalMixedPortProxy)
                    }
                }

                HStack(spacing: 10) {
                    Button("应用架构收敛设置") {
                        if let port = Int(draftMixedPortText), (1024...65535).contains(port) {
                            controller.macConvergence.mixedPort = port
                        }
                        Task { await controller.applyMacConvergenceSettings() }
                    }
                    .buttonStyle(.borderedProminent)
                    .controlSize(.small)

                    Button("重新检测旧版目录") {
                        controller.refreshMacLegacyInspection()
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }

                Divider()

                let legacy = controller.macLegacyInspection
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text("旧版状态目录检测：\(legacy.legacyDirectoryPath)")
                            .font(.caption.monospaced())
                            .foregroundStyle(.secondary)
                        Spacer()
                        if let pid = legacy.activeDaemonPID {
                            NetFleetPillBadge("检测到旧版进程运行中 PID \(pid)", tint: .red)
                        } else if legacy.directoryExists {
                            NetFleetPillBadge("旧版进程未运行 · 可安全接管", tint: .green)
                        }
                    }

                    if legacy.directoryExists && legacy.hasMigratableArtifacts {
                        HStack {
                            Text(
                                "发现可迁移资产：policy.json(\(legacy.hasLegacyPolicy ? "有" : "无")) · 订阅 YAML(\(legacy.legacySubscriptionFiles.count) 份) · 云同步绑定(\(legacy.hasLegacyCloudBinding ? "有" : "无"))"
                            )
                            .font(.caption)
                            .foregroundStyle(.secondary)

                            Spacer()

                            Button {
                                Task { await controller.migrateLegacyMacDesktopState() }
                            } label: {
                                Label("一键无损迁移至 App Group", systemImage: "arrow.right.doc.on.clipboard")
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .disabled(controller.isBusy)
                        }
                    } else {
                        Text("未检测到待迁移的旧版独立守护进程状态目录，当前已直接运行于统一 App Group 存储。")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                }
            }
        }
    }
    #endif

    private var jetsamBudgetSection: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 10) {
                HStack {
                    Label("内核 phys_footprint 水位与 Jetsam 内存纪律", systemImage: "memorychip.fill")
                        .font(.headline)
                    Spacer()
                    Button("立即紧缩内存") {
                        Task { await controller.triggerMemoryCompaction() }
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(!controller.isTunnelConnected)
                }

                if let jetsam = controller.latestJetsam {
                    let usedMiB = Double(jetsam.physFootprintBytes) / (1024.0 * 1024.0)
                    let capMiB = Double(jetsam.hardLimitBytes) / (1024.0 * 1024.0)
                    let heapMiB = Double(jetsam.goHeapInuseBytes) / (1024.0 * 1024.0)

                    HStack {
                        Text(String(format: "Darwin phys_footprint: %.2f / %.0f MiB", usedMiB, capMiB))
                            .font(.subheadline.monospacedDigit().weight(.medium))
                        Spacer()
                        NetFleetPillBadge(
                            jetsam.pressureLevel.uppercased(),
                            tint: jetsam.pressureLevel == "nominal" ? .green : .orange
                        )
                    }
                    ProgressView(value: min(1.0, jetsam.footprintRatio))
                    Text(String(
                        format: "Go HeapInuse: %.2f MiB · Goroutines: %d · 自动紧缩次数: %d",
                        heapMiB, jetsam.goroutines, jetsam.compactionCount
                    ))
                    .font(.caption)
                    .foregroundStyle(.secondary)
                } else {
                    Text("尚无扩展进程内存采样（首次启动单进程隧道后，每 10 秒向 App Group 同步一次内核 task_vm_info 账本）。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
            }
        }
    }

    private var decisionEventsSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("控制面决策与选路事件流 (/v1/events)")
                .font(.headline)

            if controller.recentEvents.isEmpty {
                NetFleetSurfaceCard {
                    Text("暂无策略或选路变更事件。")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                }
            } else {
                NetFleetSurfaceCard {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(controller.recentEvents.prefix(12)) { ev in
                            HStack(alignment: .top, spacing: 8) {
                                Circle()
                                    .fill(ev.ok ? Color.green : Color.red)
                                    .frame(width: 7, height: 7)
                                    .padding(.top, 5)
                                VStack(alignment: .leading, spacing: 2) {
                                    HStack {
                                        Text(ev.action)
                                            .font(.caption.monospaced().weight(.semibold))
                                        if let reason = ev.reason, !reason.isEmpty {
                                            Text("· \(reason)")
                                                .font(.caption)
                                                .foregroundStyle(.secondary)
                                        }
                                        Spacer()
                                        Text(NetFleetFormatters.formatTimestamp(ev.at))
                                            .font(.caption2.monospacedDigit())
                                            .foregroundStyle(.secondary)
                                    }
                                    if !ev.message.isEmpty && ev.message != ev.reason {
                                        Text(ev.message)
                                            .font(.caption2)
                                            .foregroundStyle(.secondary)
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    private var rawDiagnosticDisclosure: some View {
        NetFleetSurfaceCard {
            DisclosureGroup("原始 /v1/status JSON 诊断快照", isExpanded: $showRawStatusSnapshot) {
                Text(controller.latestStatusJSON)
                    .font(.system(.caption2, design: .monospaced))
                    .textSelection(.enabled)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.top, 8)
            }
            .font(.subheadline.weight(.medium))
        }
    }
}

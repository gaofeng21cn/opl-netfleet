import NetworkExtension
import SwiftUI

public struct OverviewTabView: View {
    @ObservedObject var controller: TunnelManagerController
    @Binding var selectedSection: AppNavigationSection

    public init(controller: TunnelManagerController, selectedSection: Binding<AppNavigationSection>) {
        self.controller = controller
        self._selectedSection = selectedSection
    }

    private var activeEgresses: [EgressStatusItem] {
        controller.statusProjection.egresses.filter(\.enabled)
    }

    private var customizedCards: [ServiceCardItem] {
        controller.statusProjection.serviceCards.filter(\.isOverriddenOrActive)
    }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                heroTunnelCard
                egressQuickGrid
                activeOverridesSection
                providerSeatAndQuotaSection
            }
            .padding(16)
        }
        .navigationTitle("OPL NetFleet")
    }

    private var heroTunnelCard: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 14) {
                HStack(alignment: .top) {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            Circle()
                                .fill(NetFleetFormatters.vpnStatusColor(controller.connectionStatus))
                                .frame(width: 10, height: 10)
                            Text(NetFleetFormatters.vpnStatusTitle(controller.connectionStatus))
                                .font(.headline)
                            if controller.statusProjection.isOfflineProjection {
                                NetFleetPillBadge("App Group 离线投影", tint: .secondary)
                            }
                        }

                        Text(heroSubtitle)
                            .font(.subheadline)
                            .foregroundStyle(.secondary)
                    }

                    Spacer()

                    NetFleetPillBadge(
                        NetFleetAppleConstants.runtimeProfileKind == "mobile_extension"
                            ? "iOS 50 MiB Jetsam 预算"
                            : "macOS Desktop 64 MiB 预算",
                        tint: .blue
                    )
                }

                HStack(spacing: 10) {
                    if controller.connectionStatus == .connected || controller.connectionStatus == .connecting {
                        Button(role: .destructive) {
                            controller.stopTunnel()
                        } label: {
                            Label("断开隧道", systemImage: "stop.fill")
                        }
                        .buttonStyle(.borderedProminent)
                    } else {
                        Button {
                            Task { await controller.startTunnel() }
                        } label: {
                            Label("启动单进程隧道", systemImage: "bolt.shield.fill")
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(controller.isBusy)
                    }

                    Button {
                        Task { await controller.triggerProbeAndSelect() }
                    } label: {
                        Label("六桶探测选优", systemImage: "waveform.path.ecg")
                    }
                    .buttonStyle(.bordered)
                    .disabled(!controller.isTunnelConnected || controller.isBusy)

                    if controller.mobileBundleReceipt == nil && controller.statusProjection.subscriptions.isEmpty {
                        Button {
                            selectedSection = .cloudSubscriptions
                        } label: {
                            Label("导入合成订阅", systemImage: "icloud.and.arrow.down")
                        }
                        .buttonStyle(.bordered)
                    }
                }

                Divider()

                HStack(spacing: 16) {
                    metricChip(
                        title: "可信 Wi-Fi 旁路",
                        value: controller.onDemandSpec.enabled
                            ? "\(controller.onDemandSpec.normalizedTrustedSSIDs.count) 个网关 SSID"
                            : "未启用",
                        icon: "wifi.router"
                    )
                    metricChip(
                        title: "活跃出口 / 卡片定制",
                        value: "\(activeEgresses.count) 出口 · \(customizedCards.count) 项定制",
                        icon: "arrow.triangle.branch"
                    )
                    if let jetsam = controller.latestJetsam {
                        let usedMiB = Double(jetsam.physFootprintBytes) / (1024.0 * 1024.0)
                        let capMiB = Double(jetsam.hardLimitBytes) / (1024.0 * 1024.0)
                        metricChip(
                            title: "扩展 phys_footprint",
                            value: String(format: "%.1f / %.0f MiB", usedMiB, capMiB),
                            icon: "memorychip"
                        )
                    }
                }
            }
        }
    }

    private var heroSubtitle: String {
        if let receipt = controller.mobileBundleReceipt {
            return "\(receipt.profileTitle) · 已授权 \(receipt.grantedProviders.count) 个订阅源 / \(receipt.totalNodeCount) 个节点"
        }
        #if os(macOS)
        if controller.macConvergence.backendMode == .networkExtension,
           controller.macConvergence.enableLocalMixedPortProxy {
            return "单进程 NetworkExtension + Embedded Mihomo · 本地代理 127.0.0.1:\(controller.macConvergence.mixedPort)"
        }
        #endif
        return "三端同构 Go 策略核心 + Embedded Mihomo · App Group 零端口 IPC"
    }

    private func metricChip(title: String, value: String, icon: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: icon)
                .foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 2) {
                Text(title)
                    .font(.caption2)
                    .foregroundStyle(.secondary)
                Text(value)
                    .font(.caption.weight(.semibold))
            }
        }
    }

    private var egressQuickGrid: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("核心出口实时选路")
                    .font(.headline)
                Spacer()
                Button("1:1 出口选路") {
                    selectedSection = .egressRouting
                }
                .font(.subheadline)
            }

            let columns = [GridItem(.adaptive(minimum: 220, maximum: 360), spacing: 12)]
            LazyVGrid(columns: columns, spacing: 12) {
                ForEach(activeEgresses.prefix(6)) { egress in
                    NetFleetSurfaceCard {
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text(egress.displayName)
                                    .font(.subheadline.weight(.semibold))
                                Spacer()
                                NetFleetPillBadge(
                                    egress.userMode == "manual_region" ? "手动锁定" : "自动六桶",
                                    tint: egress.userMode == "manual_region" ? .orange : .blue
                                )
                            }

                            let reg = controller.statusProjection.region(for: egress.regionID ?? egress.manualRegionID)
                            HStack(spacing: 6) {
                                Text(reg?.effectiveFlag ?? "🌐")
                                Text(reg?.displayName ?? (egress.manualRegionID ?? "自动优选地区"))
                                    .font(.callout.weight(.medium))
                                Spacer()
                                if let rtt = egress.delayMS, rtt > 0 {
                                    Text("\(rtt) ms")
                                        .font(.caption.monospacedDigit().weight(.semibold))
                                        .foregroundStyle(NetFleetFormatters.delayColor(rtt))
                                }
                            }

                            Text(egress.selectedLeaf ?? "待首次延迟探测选定节点")
                                .font(.caption)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                    }
                }
            }
        }
    }

    private var activeOverridesSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("当前独立分流与主干改写")
                    .font(.headline)
                Spacer()
                Button("管理全部卡片") {
                    selectedSection = .serviceCards
                }
                .font(.subheadline)
            }

            if customizedCards.isEmpty {
                NetFleetSurfaceCard {
                    HStack(spacing: 10) {
                        Image(systemName: "checkmark.circle")
                            .foregroundStyle(.secondary)
                        Text("所有业务均按默认主干（国内直连 / 海外加速 + AI 专有出口）运行，无临时独立覆盖。")
                            .font(.footnote)
                            .foregroundStyle(.secondary)
                    }
                }
            } else {
                ForEach(customizedCards) { card in
                    NetFleetSurfaceCard {
                        HStack {
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 8) {
                                    Text(card.displayName)
                                        .font(.subheadline.weight(.semibold))
                                    NetFleetPillBadge(
                                        NetFleetFormatters.activationBadgeText(for: card),
                                        tint: NetFleetFormatters.activationBadgeColor(for: card)
                                    )
                                    if card.isCustom {
                                        NetFleetPillBadge("自定义", tint: .purple)
                                    }
                                }
                                let reg = controller.statusProjection.region(for: card.regionID ?? card.manualRegionID)
                                Text(
                                    card.egressID == "direct"
                                        ? "目标：直连 Direct"
                                        : "目标：\(reg.map { "\($0.effectiveFlag) \($0.displayName)" } ?? card.egressID)"
                                )
                                .font(.caption)
                                .foregroundStyle(.secondary)
                            }
                            Spacer()
                            if card.activation != "follow_trunk" {
                                Button("恢复跟随") {
                                    Task {
                                        await controller.mutateServiceCard(
                                            serviceID: card.id,
                                            payload: ServiceCardMutationPayload(activation: "follow_trunk")
                                        )
                                    }
                                }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                            }
                        }
                    }
                }
            }
        }
    }

    private var providerSeatAndQuotaSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Text("已授权节点源与计费梯队")
                    .font(.headline)
                Spacer()
                Button("订阅与云同步") {
                    selectedSection = .cloudSubscriptions
                }
                .font(.subheadline)
            }

            if controller.statusProjection.providers.isEmpty {
                NetFleetSurfaceCard {
                    Text("尚未配置订阅源，前往「云端与订阅」一键导入 OPL Cloud 选择性移动合成订阅。")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                }
            } else {
                ForEach(controller.statusProjection.providers) { provider in
                    NetFleetSurfaceCard {
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text(provider.displayName)
                                    .font(.subheadline.weight(.semibold))
                                Spacer()
                                NetFleetPillBadge(
                                    provider.role == "reserve" ? "灾备兜底 Reserve" : "主力优先 Primary",
                                    tint: provider.role == "reserve" ? .orange : .green
                                )
                                NetFleetPillBadge(
                                    provider.billing == "buyout" ? "按量不限时 (+60ms 惜流)" : "周期订阅",
                                    tint: provider.billing == "buyout" ? .purple : .blue
                                )
                            }

                            HStack {
                                Text("节点 \(provider.nodeCount) 个 · 覆盖 \(provider.regionCount) 个地区")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                Spacer()
                                if let quota = provider.quota,
                                   let rem = quota.remainingBytes,
                                   let tot = quota.totalBytes,
                                   tot > 0 {
                                    Text("剩余 \(NetFleetFormatters.formatBytes(rem)) / \(NetFleetFormatters.formatBytes(tot))")
                                        .font(.caption.monospacedDigit())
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

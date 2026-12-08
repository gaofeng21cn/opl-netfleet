import SwiftUI

public struct EgressRoutingTabView: View {
    @ObservedObject var controller: TunnelManagerController

    public init(controller: TunnelManagerController) {
        self.controller = controller
    }

    private var visibleEgresses: [EgressStatusItem] {
        controller.statusProjection.egresses.filter { $0.enabled || $0.id == "overseas" }
    }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                headerBanner
                ForEach(visibleEgresses) { egress in
                    egressCard(egress)
                }
                regionMatrixSection
            }
            .padding(16)
        }
        .navigationTitle("1:1 出口选路")
    }

    private var headerBanner: some View {
        NetFleetSurfaceCard {
            HStack(alignment: .center, spacing: 12) {
                Image(systemName: "globe.asia.australia.fill")
                    .font(.title2)
                    .foregroundStyle(Color.accentColor)
                VStack(alignment: .leading, spacing: 4) {
                    Text("业务出口 1:1 地区选路与六桶防抖选优")
                        .font(.subheadline.weight(.semibold))
                    Text("默认由六桶算法按「健康度 → 主备梯队 → 地区粘性 → 按量惜流(+60ms)」自动优选；也可为任一出口一键锁定指定地区。AI 专有出口已自动排除香港/澳门/俄罗斯受限地区。")
                        .font(.caption)
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button {
                    Task { await controller.triggerProbeAndSelect() }
                } label: {
                    Label("全量测速优选", systemImage: "bolt.horizontal.circle")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)
                .disabled(!controller.isTunnelConnected || controller.isBusy)
            }
        }
    }

    private func egressCard(_ egress: EgressStatusItem) -> some View {
        let isManual = (egress.userMode == "manual_region") && ((egress.manualRegionID ?? "").isEmpty == false)
        let activeRegion = controller.statusProjection.region(for: egress.regionID ?? egress.manualRegionID)

        return NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .center) {
                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 8) {
                            Text(egress.displayName)
                                .font(.headline)
                            if egress.temporary {
                                NetFleetPillBadge("业务卡片独立出口", tint: .orange)
                            }
                            NetFleetPillBadge(
                                isManual ? "手动地区锁定" : "自动六桶选优",
                                tint: isManual ? .orange : .green
                            )
                        }

                        HStack(spacing: 8) {
                            if let activeRegion {
                                Text("当前生效：\(activeRegion.effectiveFlag) \(activeRegion.displayName)")
                                    .font(.caption.weight(.medium))
                            } else {
                                Text("当前生效：自动优选最优可用节点")
                                    .font(.caption)
                            }
                            if let leaf = egress.selectedLeaf, !leaf.isEmpty {
                                Text("· \(leaf)")
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                            }
                        }
                        .foregroundStyle(.secondary)
                    }

                    Spacer()

                    if let rtt = egress.delayMS, rtt > 0 {
                        Text("\(rtt) ms")
                            .font(.subheadline.monospacedDigit().weight(.bold))
                            .foregroundStyle(NetFleetFormatters.delayColor(rtt))
                    }

                    Button {
                        Task { await controller.triggerProbeAndSelect(targetEgress: egress.id) }
                    } label: {
                        Image(systemName: "waveform.path.ecg")
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                    .disabled(!controller.isTunnelConnected || controller.isBusy)
                    .help("仅对该出口执行测速与优选")
                }

                Divider()

                let pillColumns = [GridItem(.adaptive(minimum: 112, maximum: 170), spacing: 8)]
                LazyVGrid(columns: pillColumns, alignment: .leading, spacing: 8) {
                    regionSelectPill(
                        title: "✨ 自动最优",
                        subtitle: "六桶智能防抖",
                        isSelected: !isManual
                    ) {
                        Task {
                            await controller.selectEgressRegion(egressID: egress.id, regionID: nil)
                        }
                    }

                    ForEach(selectableRegions(for: egress)) { reg in
                        let selected = isManual && (egress.manualRegionID == reg.id)
                        let sub: String = {
                            if let best = reg.lastBestDelayMS, best > 0 {
                                return "\(best) ms · \(reg.nodeCount) 节点"
                            }
                            return reg.nodeCount > 0 ? "\(reg.nodeCount) 节点" : "可选地区"
                        }()
                        regionSelectPill(
                            title: "\(reg.effectiveFlag) \(reg.displayName)",
                            subtitle: sub,
                            isSelected: selected
                        ) {
                            Task {
                                await controller.selectEgressRegion(egressID: egress.id, regionID: reg.id)
                            }
                        }
                    }
                }
            }
        }
    }

    private func selectableRegions(for egress: EgressStatusItem) -> [RegionStatusItem] {
        let all = controller.statusProjection.regions
        guard !egress.selectableRegions.isEmpty else { return all }
        let allowed = Set(egress.selectableRegions)
        return all.filter { allowed.contains($0.id) }
    }

    private func regionSelectPill(
        title: String,
        subtitle: String,
        isSelected: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 4) {
                    Text(title)
                        .font(.caption.weight(.semibold))
                        .lineLimit(1)
                    Spacer(minLength: 2)
                    if isSelected {
                        Image(systemName: "checkmark.circle.fill")
                            .font(.caption)
                    }
                }
                Text(subtitle)
                    .font(.caption2)
                    .opacity(0.8)
                    .lineLimit(1)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                isSelected ? Color.accentColor.opacity(0.18) : Color.primary.opacity(0.05),
                in: RoundedRectangle(cornerRadius: 11, style: .continuous)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 11, style: .continuous)
                    .strokeBorder(
                        isSelected ? Color.accentColor : Color.primary.opacity(0.08),
                        lineWidth: isSelected ? 1.5 : 1
                    )
            )
        }
        .buttonStyle(.plain)
        .disabled(controller.isBusy)
    }

    private var regionMatrixSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("已发现地区节点矩阵")
                .font(.headline)

            if controller.statusProjection.regions.isEmpty {
                NetFleetSurfaceCard {
                    Text("尚未发现地区列表，请先导入订阅配置。")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                }
            } else {
                let cols = [GridItem(.adaptive(minimum: 155, maximum: 230), spacing: 10)]
                LazyVGrid(columns: cols, spacing: 10) {
                    ForEach(controller.statusProjection.regions) { reg in
                        NetFleetSurfaceCard {
                            HStack {
                                Text(reg.effectiveFlag)
                                    .font(.title3)
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(reg.displayName)
                                        .font(.subheadline.weight(.semibold))
                                    Text("\(reg.providerCount) 源 · \(reg.nodeCount) 节点")
                                        .font(.caption2)
                                        .foregroundStyle(.secondary)
                                }
                                Spacer()
                                if let rtt = reg.lastBestDelayMS, rtt > 0 {
                                    Text("\(rtt)ms")
                                        .font(.caption.monospacedDigit().weight(.semibold))
                                        .foregroundStyle(NetFleetFormatters.delayColor(rtt))
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

import SwiftUI

public struct CloudSubscriptionsTabView: View {
    @ObservedObject var controller: TunnelManagerController
    @Environment(\.openURL) private var openURL

    @State private var importURLDraft: String = ""
    @State private var cloudOriginDraft: String = ""
    @State private var siteIDDraft: String = ""
    @State private var deviceNameDraft: String = ""
    @State private var enrollmentMode: String = "grant"
    @State private var tokenDraft: String = ""

    public init(controller: TunnelManagerController) {
        self.controller = controller
    }

    public var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 18) {
                selectiveMobileBundleSection
                cloudSiteSyncSection
                cachedSubscriptionsSection
            }
            .padding(16)
        }
        .navigationTitle("云端与订阅")
        .onAppear {
            if cloudOriginDraft.isEmpty {
                cloudOriginDraft = controller.cloudStatus.origin
                    ?? controller.mobileBundleReceipt?.origin
                    ?? ""
            }
        }
    }

    private var selectiveMobileBundleSection: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Label("OPL Cloud 选择性移动合成订阅", systemImage: "sparkles.rectangle.stack.fill")
                        .font(.headline)
                    Spacer()
                    if let originStr = controller.mobileBundleReceipt?.origin ?? controller.cloudStatus.origin,
                       !originStr.isEmpty,
                       let consoleURL = URL(string: originStr) {
                        Button {
                            openURL(consoleURL)
                        } label: {
                            Label("打开云端席位台账", systemImage: "safari")
                                .font(.caption)
                        }
                        .buttonStyle(.bordered)
                        .controlSize(.small)
                    }
                }

                Text("按设备重要度只下发已授权的机场源与主备梯队（如普通设备单发按量包、主力设备双主用 + 按量灾备），严守并发 IP 席位上限，并自动同步家庭可信 Wi-Fi 旁路列表。")
                    .font(.caption)
                    .foregroundStyle(.secondary)

                if let receipt = controller.mobileBundleReceipt {
                    VStack(alignment: .leading, spacing: 8) {
                        HStack {
                            Text(receipt.profileTitle)
                                .font(.subheadline.weight(.semibold))
                            Spacer()
                            NetFleetPillBadge("\(receipt.grantedProviders.count) 授权源 · \(receipt.totalNodeCount) 节点", tint: .green)
                        }

                        Text(receipt.maskedSubscribedURL)
                            .font(.caption2.monospaced())
                            .foregroundStyle(.secondary)
                            .lineLimit(1)

                        HStack(spacing: 8) {
                            ForEach(receipt.grantedProviders, id: \.self) { pid in
                                let role = receipt.providerRoles[pid] ?? "primary"
                                let billing = receipt.providerBilling[pid] ?? "subscription"
                                NetFleetPillBadge(
                                    "\(pid) · \(role == "reserve" ? "灾备" : "主用")\(billing == "buyout" ? "/按量" : "")",
                                    tint: role == "reserve" ? .orange : .blue
                                )
                            }
                        }

                        if !receipt.bypassSSIDs.isEmpty {
                            Text("已联动可信 Wi-Fi 自动旁路：\(receipt.bypassSSIDs.joined(separator: "、"))")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                        }

                        HStack {
                            Text("上次拉取：\(NetFleetFormatters.formatTimestamp(receipt.lastSyncedUnixMs / 1000))")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                            Spacer()
                            Button {
                                Task { await controller.refreshImportedMobileBundle() }
                            } label: {
                                Label("立即增量同步", systemImage: "arrow.triangle.2.circlepath")
                            }
                            .buttonStyle(.borderedProminent)
                            .controlSize(.small)
                            .disabled(controller.isBusy)
                        }
                    }
                    .padding(12)
                    .background(Color.accentColor.opacity(0.06), in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                }

                HStack(spacing: 8) {
                    TextField("粘贴 OPL Cloud 移动合成订阅 (/api/v1/mobile/...) 或 opl-netfleet:// 深度链接", text: $importURLDraft)
                        #if os(iOS)
                        .textInputAutocapitalization(.never)
                        #endif
                        .autocorrectionDisabled()
                        .textFieldStyle(.roundedBorder)

                    Button {
                        if let clip = NetFleetFormatters.readClipboardString()?.trimmingCharacters(in: .whitespacesAndNewlines),
                           !clip.isEmpty {
                            importURLDraft = clip
                        }
                    } label: {
                        Label("粘贴", systemImage: "doc.on.clipboard")
                    }
                    .buttonStyle(.bordered)

                    Button {
                        let target = importURLDraft
                        Task {
                            await controller.importMobileBundle(urlString: target)
                            if controller.lastError == nil {
                                importURLDraft = ""
                                if cloudOriginDraft.isEmpty, let org = controller.mobileBundleReceipt?.origin {
                                    cloudOriginDraft = org
                                }
                            }
                        }
                    } label: {
                        Label("一键导入", systemImage: "arrow.down.doc.fill")
                    }
                    .buttonStyle(.borderedProminent)
                    .disabled(importURLDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || controller.isBusy)
                }
            }
        }
    }

    private var cloudSiteSyncSection: some View {
        NetFleetSurfaceCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack {
                    Label("OPL Cloud 站点双向同步 (Site-Sync)", systemImage: "arrow.left.arrow.right.circle.fill")
                        .font(.headline)
                    Spacer()
                    NetFleetPillBadge(
                        controller.cloudStatus.connected ? "已连接云端" : "未绑定站点",
                        tint: controller.cloudStatus.connected ? .green : .secondary
                    )
                }

                if controller.cloudStatus.configured {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack {
                            Text("站点 ID：\(controller.cloudStatus.siteID ?? "—")")
                                .font(.subheadline.weight(.medium))
                            if let name = controller.cloudStatus.name, !name.isEmpty {
                                Text("(\(name))")
                                    .font(.subheadline)
                                    .foregroundStyle(.secondary)
                            }
                            Spacer()
                            Text("订阅版本 r\(controller.cloudStatus.appliedRevision) · 策略版本 p\(controller.cloudStatus.appliedPolicyRevision)")
                                .font(.caption.monospacedDigit())
                                .foregroundStyle(.secondary)
                        }

                        if let err = controller.cloudStatus.lastError, !err.isEmpty {
                            Text("最近同步异常：\(err)")
                                .font(.caption)
                                .foregroundStyle(.red)
                        }

                        HStack(spacing: 10) {
                            Button {
                                Task { await controller.syncCloudNow() }
                            } label: {
                                Label("立即双向同步", systemImage: "arrow.clockwise.icloud")
                            }
                            .buttonStyle(.borderedProminent)
                            .controlSize(.small)
                            .disabled(!controller.isTunnelConnected || controller.isBusy)

                            Button {
                                Task { await controller.adoptLocalSubscriptionsToCloud() }
                            } label: {
                                Label("纳管本地订阅至云端", systemImage: "icloud.and.arrow.up")
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                            .disabled(!controller.isTunnelConnected || controller.isBusy)

                            Spacer()

                            Button(role: .destructive) {
                                Task { await controller.disconnectCloud() }
                            } label: {
                                Text("解除绑定")
                            }
                            .buttonStyle(.bordered)
                            .controlSize(.small)
                        }
                    }
                } else {
                    Text("如需让云端控制台实时查看本机心跳、远程下发业务分流卡片与签名规则包，可使用云端签发的短期注册令牌 (Grant Token) 或站点设备令牌完成绑定。")
                        .font(.caption)
                        .foregroundStyle(.secondary)

                    Picker("注册方式", selection: $enrollmentMode) {
                        Text("Ed25519 授权注册令牌 (Grant Token)").tag("grant")
                        Text("预置设备令牌 (Device Token)").tag("bind")
                    }
                    .pickerStyle(.segmented)

                    HStack(spacing: 8) {
                        TextField("Cloud 服务地址 (Origin)", text: $cloudOriginDraft)
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            #endif
                            .autocorrectionDisabled()
                            .textFieldStyle(.roundedBorder)

                        TextField("站点 ID (如 iphone-16-pro)", text: $siteIDDraft)
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            #endif
                            .autocorrectionDisabled()
                            .textFieldStyle(.roundedBorder)
                    }

                    HStack(spacing: 8) {
                        TextField("设备显示名 (可选)", text: $deviceNameDraft)
                            .textFieldStyle(.roundedBorder)

                        TextField(enrollmentMode == "grant" ? "粘贴短期 Grant Token" : "粘贴站点 Device Token", text: $tokenDraft)
                            #if os(iOS)
                            .textInputAutocapitalization(.never)
                            #endif
                            .autocorrectionDisabled()
                            .textFieldStyle(.roundedBorder)

                        Button("绑定站点") {
                            Task {
                                if enrollmentMode == "grant" {
                                    await controller.enrollCloudWithGrantToken(
                                        origin: cloudOriginDraft,
                                        grantToken: tokenDraft,
                                        siteID: siteIDDraft,
                                        deviceName: deviceNameDraft
                                    )
                                } else {
                                    await controller.bindCloudDeviceToken(
                                        origin: cloudOriginDraft,
                                        siteID: siteIDDraft,
                                        deviceName: deviceNameDraft,
                                        deviceToken: tokenDraft
                                    )
                                }
                                if controller.lastError == nil {
                                    tokenDraft = ""
                                }
                            }
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(
                            cloudOriginDraft.trimmingCharacters(in: .whitespaces).isEmpty
                                || tokenDraft.trimmingCharacters(in: .whitespaces).isEmpty
                                || !controller.isTunnelConnected
                                || controller.isBusy
                        )
                    }

                    if !controller.isTunnelConnected {
                        Text("提示：站点双向注册需在单进程隧道运行状态下通过零端口 IPC 执行。")
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                }
            }
        }
    }

    private var cachedSubscriptionsSection: some View {
        VStack(alignment: .leading, spacing: 10) {
            Text("App Group 已缓存订阅源 (\(controller.statusProjection.subscriptions.count))")
                .font(.headline)

            if controller.statusProjection.subscriptions.isEmpty {
                NetFleetSurfaceCard {
                    Text("App Group 容器中尚无已缓存的外部订阅源。")
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                }
            } else {
                ForEach(controller.statusProjection.subscriptions) { sub in
                    NetFleetSurfaceCard {
                        VStack(alignment: .leading, spacing: 6) {
                            HStack {
                                Text(sub.displayName)
                                    .font(.subheadline.weight(.semibold))
                                Spacer()
                                NetFleetPillBadge("\(sub.nodeCount) 节点", tint: .blue)
                                NetFleetPillBadge(
                                    sub.cachePresent ? "YAML 已就绪" : "待拉取",
                                    tint: sub.cachePresent ? .green : .orange
                                )
                            }

                            HStack {
                                Text("标识：\(sub.section) · 最近更新：\(NetFleetFormatters.formatTimestamp(sub.lastSuccess))")
                                    .font(.caption2)
                                    .foregroundStyle(.secondary)
                                Spacer()
                                if let q = sub.quota, let rem = q.remainingBytes, let tot = q.totalBytes, tot > 0 {
                                    Text("剩余 \(NetFleetFormatters.formatBytes(rem)) / \(NetFleetFormatters.formatBytes(tot))")
                                        .font(.caption2.monospacedDigit())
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

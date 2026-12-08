import NetworkExtension
import SwiftUI

public struct TunnelHostRootView: View {
    @ObservedObject var controller: TunnelManagerController
    @Binding var selectedSection: AppNavigationSection
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    #endif

    public init(
        controller: TunnelManagerController,
        selectedSection: Binding<AppNavigationSection> = .constant(.overview)
    ) {
        self.controller = controller
        self._selectedSection = selectedSection
    }

    public var body: some View {
        Group {
            #if os(macOS)
            splitNavigationBody
                .frame(minWidth: 920, minHeight: 620)
            #else
            if horizontalSizeClass == .regular {
                splitNavigationBody
            } else {
                compactTabNavigationBody
            }
            #endif
        }
        .safeAreaInset(edge: .top) {
            feedbackBannerOverlay
        }
    }

    private var splitNavigationBody: some View {
        NavigationSplitView {
            List(selection: Binding<AppNavigationSection?>(
                get: { selectedSection },
                set: { if let next = $0 { selectedSection = next } }
            )) {
                Section("OPL NetFleet") {
                    ForEach(AppNavigationSection.allCases) { section in
                        Label(section.title, systemImage: section.systemImage)
                            .tag(section)
                    }
                }

                Section("隧道状态") {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 6) {
                            Circle()
                                .fill(NetFleetFormatters.vpnStatusColor(controller.connectionStatus))
                                .frame(width: 8, height: 8)
                            Text(NetFleetFormatters.vpnStatusTitle(controller.connectionStatus))
                                .font(.caption.weight(.semibold))
                        }
                        if let receipt = controller.mobileBundleReceipt {
                            Text(receipt.profileTitle)
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                    }
                    .padding(.vertical, 4)
                }
            }
            .navigationTitle("OPL NetFleet")
            #if os(macOS)
            .navigationSplitViewColumnWidth(min: 205, ideal: 225, max: 260)
            #endif
        } detail: {
            NavigationStack {
                detailContent(for: selectedSection)
                    .toolbar {
                        sharedToolbarItems
                    }
            }
        }
    }

    private var compactTabNavigationBody: some View {
        TabView(selection: $selectedSection) {
            ForEach(AppNavigationSection.allCases) { section in
                NavigationStack {
                    detailContent(for: section)
                        .toolbar {
                            sharedToolbarItems
                        }
                }
                .tabItem {
                    Label(section.title, systemImage: section.systemImage)
                }
                .tag(section)
            }
        }
    }

    @ViewBuilder
    private func detailContent(for section: AppNavigationSection) -> some View {
        switch section {
        case .overview:
            OverviewTabView(controller: controller, selectedSection: $selectedSection)
        case .egressRouting:
            EgressRoutingTabView(controller: controller)
        case .serviceCards:
            ServiceCardsTabView(controller: controller)
        case .cloudSubscriptions:
            CloudSubscriptionsTabView(controller: controller)
        case .networkSystem:
            NetworkSystemTabView(controller: controller)
        }
    }

    @ToolbarContentBuilder
    private var sharedToolbarItems: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            HStack(spacing: 8) {
                Button {
                    Task { await controller.refreshLiveStatus() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .disabled(controller.isBusy)

                if controller.connectionStatus == .connected || controller.connectionStatus == .connecting {
                    Button(role: .destructive) {
                        controller.stopTunnel()
                    } label: {
                        Label("停止", systemImage: "stop.circle.fill")
                    }
                } else {
                    Button {
                        Task { await controller.startTunnel() }
                    } label: {
                        Label("连接", systemImage: "bolt.shield.fill")
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var feedbackBannerOverlay: some View {
        if let err = controller.lastError, !err.isEmpty {
            HStack(spacing: 10) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .foregroundStyle(.red)
                Text(err)
                    .font(.footnote)
                    .lineLimit(2)
                Spacer()
                Button {
                    controller.clearNotice()
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(.ultraThinMaterial)
        } else if let notice = controller.bannerNotice, !notice.isEmpty {
            HStack(spacing: 10) {
                Image(systemName: "checkmark.seal.fill")
                    .foregroundStyle(.green)
                Text(notice)
                    .font(.footnote)
                    .lineLimit(2)
                Spacer()
                Button {
                    controller.clearNotice()
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .foregroundStyle(.secondary)
                }
                .buttonStyle(.plain)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9)
            .background(.ultraThinMaterial)
        }
    }
}

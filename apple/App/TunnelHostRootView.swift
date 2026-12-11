import NetworkExtension
import SwiftUI

public struct TunnelHostRootView: View {
    @ObservedObject var controller: TunnelManagerController
    @ObservedObject var webSession: NetFleetWebSession
    @ObservedObject private var bridge: AppleDesktopAPIBridge
    @Binding var selectedSection: AppNavigationSection
    #if os(iOS)
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    #endif

    public init(
        controller: TunnelManagerController,
        webSession: NetFleetWebSession,
        selectedSection: Binding<AppNavigationSection> = .constant(.overview)
    ) {
        self.controller = controller
        self.webSession = webSession
        self.bridge = webSession.bridge
        self._selectedSection = selectedSection
    }

    private var isCompactLayout: Bool {
        #if os(iOS)
        return horizontalSizeClass != .regular
        #else
        return false
        #endif
    }

    public var body: some View {
        Group {
            #if os(macOS)
            splitNavigationBody
                .frame(minWidth: 960, minHeight: 640)
            #else
            if !isCompactLayout {
                splitNavigationBody
            } else {
                compactNavigationBody
            }
            #endif
        }
        .onAppear {
            webSession.updateSizeClass(isCompact: isCompactLayout)
        }
        #if os(iOS)
        .onChange(of: horizontalSizeClass) { _ in
            webSession.updateSizeClass(isCompact: isCompactLayout)
        }
        #endif
        .onReceive(bridge.$reportedView) { nextView in
            if let mapped = AppNavigationSection(rawValue: nextView), mapped != selectedSection {
                selectedSection = mapped
            }
        }
    }

    private var splitNavigationBody: some View {
        NavigationSplitView {
            List(selection: Binding<AppNavigationSection?>(
                get: { selectedSection },
                set: { next in
                    guard let next else { return }
                    selectSection(next)
                }
            )) {
                Section {
                    HStack(spacing: 10) {
                        Image("BrandIcon")
                            .resizable()
                            .interpolation(.high)
                            .scaledToFit()
                            .frame(width: 30, height: 30)
                            .clipShape(RoundedRectangle(cornerRadius: 7, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 7, style: .continuous)
                                    .stroke(Color.primary.opacity(0.12), lineWidth: 0.5)
                            )
                        Text("OPL NetFleet")
                            .font(.title3.weight(.bold))
                            .foregroundStyle(.primary)
                            .lineLimit(1)
                            .minimumScaleFactor(0.85)
                    }
                    .padding(.vertical, 2)
                    .accessibilityElement(children: .combine)
                    .accessibilityAddTraits(.isHeader)
                    .listRowBackground(Color.clear)
                    .listRowInsets(EdgeInsets(top: 2, leading: 4, bottom: 6, trailing: 4))
                    #if os(iOS)
                    .listRowSeparator(.hidden)
                    #endif
                }

                Section("策略与路由") {
                    ForEach(AppNavigationSection.primarySections) { section in
                        Label(section.title, systemImage: section.systemImage)
                            .tag(section)
                    }
                }

                Section("配置与诊断") {
                    ForEach(AppNavigationSection.secondarySections) { section in
                        Label(section.title, systemImage: section.systemImage)
                            .tag(section)
                    }
                }

                Section("运行状态") {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 6) {
                            Circle()
                                .fill(bridge.demoMode ? Color.green : NetFleetFormatters.vpnStatusColor(controller.connectionStatus))
                                .frame(width: 8, height: 8)
                            Text(bridge.demoMode ? "演示环境运行中" : NetFleetFormatters.vpnStatusTitle(controller.connectionStatus))
                                .font(.caption.weight(.semibold))
                        }
                        if controller.cloudStatus.connected {
                            Text("OPL Cloud · \(controller.cloudStatus.name ?? controller.cloudStatus.siteID ?? "已连接")")
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        } else if let receipt = controller.mobileBundleReceipt {
                            Text(receipt.profileTitle)
                                .font(.caption2)
                                .foregroundStyle(.secondary)
                                .lineLimit(1)
                        }
                    }
                    .padding(.vertical, 4)
                }
            }
            #if os(iOS)
            .navigationTitle("")
            .navigationBarTitleDisplayMode(.inline)
            #else
            .navigationTitle("OPL NetFleet")
            .navigationSplitViewColumnWidth(min: 205, ideal: 225, max: 260)
            #endif
        } detail: {
            NavigationStack {
                NetFleetWebViewContainer(session: webSession)
                    #if os(iOS)
                    .ignoresSafeArea(.container, edges: [.bottom, .horizontal])
                    .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
                    #endif
                    .navigationTitle(selectedSection.title)
                    #if os(iOS)
                    .navigationBarTitleDisplayMode(.inline)
                    #endif
                    .toolbar {
                        sharedToolbarItems
                    }
            }
        }
    }

    private var compactNavigationBody: some View {
        NavigationStack {
            NetFleetWebViewContainer(session: webSession)
                #if os(iOS)
                .ignoresSafeArea(.container, edges: .horizontal)
                .background(Color(uiColor: .systemGroupedBackground).ignoresSafeArea())
                #endif
                .navigationTitle(selectedSection.title)
                #if os(iOS)
                .navigationBarTitleDisplayMode(.inline)
                #endif
                .toolbar {
                    #if os(iOS)
                    ToolbarItem(placement: .topBarLeading) {
                        Button {
                            selectSection(selectedSection == .regions ? .overview : .regions)
                        } label: {
                            Label(selectedSection == .regions ? "返回概览" : "地区", systemImage: selectedSection == .regions ? "chevron.left" : "globe")
                        }
                    }
                    #endif
                    sharedToolbarItems
                }
                .safeAreaInset(edge: .bottom, spacing: 0) {
                    compactBottomTabBar
                }
        }
    }

    private var compactBottomTabBar: some View {
        VStack(spacing: 0) {
            Divider()
            HStack(spacing: 0) {
                ForEach(AppNavigationSection.compactPrimaryTabs) { tab in
                    let active = selectedSection == tab
                    Button {
                        selectSection(tab)
                    } label: {
                        VStack(spacing: 3) {
                            Image(systemName: tab.systemImage)
                                .font(.system(size: 18, weight: active ? .semibold : .regular))
                            Text(tab.title)
                                .font(.system(size: 10.5, weight: active ? .semibold : .medium))
                        }
                        .frame(maxWidth: .infinity, minHeight: 48)
                        .foregroundStyle(active ? Color.accentColor : Color.secondary)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(tab.title)
                    .accessibilityAddTraits(active ? [.isSelected] : [])
                }
            }
            .padding(.top, 4)
            .padding(.bottom, 2)
            .background(.ultraThinMaterial)
        }
    }

    @ToolbarContentBuilder
    private var sharedToolbarItems: some ToolbarContent {
        ToolbarItem(placement: .primaryAction) {
            HStack(spacing: 10) {
                Button {
                    webSession.sendCommand("refresh")
                    Task { await controller.refreshLiveStatus() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .disabled(controller.isBusy)

                if bridge.demoMode {
                    Button(role: .destructive) {
                        webSession.sendCommand("stop")
                    } label: {
                        Label("退出演示", systemImage: "xmark.circle")
                    }
                } else if controller.connectionStatus == .connected || controller.connectionStatus == .connecting {
                    Button(role: .destructive) {
                        Task { await controller.stopTunnel() }
                    } label: {
                        Label("停止", systemImage: "stop.circle.fill")
                    }
                } else if !controller.statusProjection.providers.isEmpty || controller.isInstalled {
                    Button {
                        Task { await controller.startTunnel() }
                    } label: {
                        Label("连接", systemImage: "bolt.shield.fill")
                    }
                }
            }
        }
    }

    private func selectSection(_ section: AppNavigationSection) {
        selectedSection = section
        webSession.sendCommand(section.rawValue)
    }
}

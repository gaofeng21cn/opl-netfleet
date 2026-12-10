#if os(iOS)
import UIKit
#endif
import SwiftUI

@MainActor
private final class AppSessionStore: ObservableObject {
    let controller: TunnelManagerController
    let webSession: NetFleetWebSession

    init() {
        let controller = TunnelManagerController()
        #if os(iOS)
        let initialCompact = UIDevice.current.userInterfaceIdiom != .pad
        #else
        let initialCompact = false
        #endif
        self.controller = controller
        self.webSession = NetFleetWebSession(controller: controller, initialCompact: initialCompact)
    }
}

@main
struct OPLNetFleetAppleApp: App {
    @Environment(\.scenePhase) private var scenePhase
    @StateObject private var store = AppSessionStore()
    @State private var selectedSection: AppNavigationSection = {
        let rawInitial = ProcessInfo.processInfo.environment["OPL_NETFLEET_INITIAL_VIEW"] ?? "overview"
        return AppNavigationSection(rawValue: rawInitial) ?? .overview
    }()

    var body: some Scene {
        WindowGroup {
            TunnelHostRootView(
                controller: store.controller,
                webSession: store.webSession,
                selectedSection: $selectedSection
            )
            .task {
                await store.controller.reloadFromPreferences()
                #if targetEnvironment(simulator)
                await store.controller.runSimulatorBootstrapIfConfigured()
                #endif
                await store.controller.syncCloudHeartbeatIfDisconnected(minInterval: 50.0)
                store.webSession.sendCommand("refresh")
            }
            .onChange(of: scenePhase) { newPhase in
                guard newPhase == .active else { return }
                Task {
                    await store.controller.reloadFromPreferences()
                    await store.controller.syncCloudHeartbeatIfDisconnected(minInterval: 50.0)
                    store.webSession.sendCommand("refresh")
                }
            }
            .onOpenURL { incomingURL in
                selectedSection = .providers
                store.webSession.sendCommand("providers")
                Task {
                    await store.controller.handleIncomingURL(incomingURL)
                    store.webSession.sendCommand("refresh")
                }
            }
        }
        #if os(macOS)
        .defaultSize(width: 1040, height: 720)
        #endif
    }
}

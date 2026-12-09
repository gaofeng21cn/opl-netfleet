#if os(iOS)
import UIKit
#endif
import SwiftUI

@main
struct OPLNetFleetAppleApp: App {
    @StateObject private var controller: TunnelManagerController
    @StateObject private var webSession: NetFleetWebSession
    @State private var selectedSection: AppNavigationSection

    init() {
        let controller = TunnelManagerController()
        #if os(iOS)
        let initialCompact = UIDevice.current.userInterfaceIdiom != .pad
        #else
        let initialCompact = false
        #endif
        let session = NetFleetWebSession(controller: controller, initialCompact: initialCompact)
        _controller = StateObject(wrappedValue: controller)
        _webSession = StateObject(wrappedValue: session)
        let rawInitial = ProcessInfo.processInfo.environment["OPL_NETFLEET_INITIAL_VIEW"] ?? "overview"
        _selectedSection = State(initialValue: AppNavigationSection(rawValue: rawInitial) ?? .overview)
    }

    var body: some Scene {
        WindowGroup {
            TunnelHostRootView(
                controller: controller,
                webSession: webSession,
                selectedSection: $selectedSection
            )
            .task {
                await controller.reloadFromPreferences()
                webSession.sendCommand("refresh")
            }
            .onOpenURL { incomingURL in
                selectedSection = .providers
                webSession.sendCommand("providers")
                Task {
                    await controller.handleIncomingURL(incomingURL)
                    webSession.sendCommand("refresh")
                }
            }
        }
        #if os(macOS)
        .defaultSize(width: 1040, height: 720)
        #endif
    }
}

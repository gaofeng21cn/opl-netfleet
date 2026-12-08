import SwiftUI

@main
struct OPLNetFleetAppleApp: App {
    @StateObject private var controller = TunnelManagerController()
    @State private var selectedSection: AppNavigationSection = .overview

    var body: some Scene {
        WindowGroup {
            TunnelHostRootView(controller: controller, selectedSection: $selectedSection)
                .task {
                    await controller.reloadFromPreferences()
                }
                .onOpenURL { incomingURL in
                    selectedSection = .cloudSubscriptions
                    Task {
                        await controller.handleIncomingURL(incomingURL)
                    }
                }
        }
        #if os(macOS)
        .defaultSize(width: 1040, height: 720)
        #endif
    }
}

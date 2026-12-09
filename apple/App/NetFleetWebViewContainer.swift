import Combine
import Foundation
import SwiftUI
import WebKit
#if os(iOS)
import UIKit
#elseif os(macOS)
import AppKit
#endif

@MainActor
public final class NetFleetWebSession: ObservableObject {
    public let bridge: AppleDesktopAPIBridge
    public let webView: WKWebView
    private var lastIsCompact: Bool = false

    public init(controller: TunnelManagerController, initialCompact: Bool = false) {
        let bridge = AppleDesktopAPIBridge(controller: controller)
        self.bridge = bridge
        self.lastIsCompact = initialCompact

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.setURLSchemeHandler(bridge, forURLScheme: AppleDesktopAPIBridge.appScheme)
        config.userContentController.add(bridge, name: "netfleetState")

        let initialView = ProcessInfo.processInfo.environment["OPL_NETFLEET_INITIAL_VIEW"]?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let validViews = ["overview", "exits", "providers", "regions", "config", "events"]
        var bootstrapLines = [
            "window.__netfleetNativeChrome = true;",
            "document.documentElement.dataset.nfSizeClass = '\(initialCompact ? "compact" : "regular")';",
        ]
        if validViews.contains(initialView) {
            bootstrapLines.append("if (!location.hash) { location.hash = '#\(initialView)'; }")
        }
        config.userContentController.addUserScript(WKUserScript(
            source: bootstrapLines.joined(separator: "\n"),
            injectionTime: .atDocumentStart,
            forMainFrameOnly: true
        ))

        let webView = WKWebView(frame: .zero, configuration: config)
        #if os(iOS)
        webView.isOpaque = false
        webView.backgroundColor = .systemGroupedBackground
        webView.scrollView.backgroundColor = .systemGroupedBackground
        webView.scrollView.contentInsetAdjustmentBehavior = .never
        #endif
        self.webView = webView
        webView.load(URLRequest(url: bridge.launchURL))
    }

    public func sendCommand(_ command: String) {
        guard let encoded = try? JSONEncoder().encode(command),
              let literal = String(data: encoded, encoding: .utf8)
        else { return }
        webView.evaluateJavaScript(
            "window.dispatchEvent(new CustomEvent('netfleet-command', { detail: \(literal) }));",
            completionHandler: nil
        )
    }

    public func updateSizeClass(isCompact: Bool) {
        guard isCompact != lastIsCompact else { return }
        lastIsCompact = isCompact
        let label = isCompact ? "compact" : "regular"
        webView.evaluateJavaScript(
            "document.documentElement.dataset.nfSizeClass = '\(label)'; window.dispatchEvent(new Event('netfleet-size-class'));",
            completionHandler: nil
        )
    }

    public func syncAccentIfNeeded() {
        #if os(iOS)
        let trait = webView.traitCollection
        if let resolved = UIColor.tintColor.resolvedColor(with: trait).cgColor.components, resolved.count >= 3 {
            let r = Int((resolved[0] * 255).rounded())
            let g = Int((resolved[1] * 255).rounded())
            let b = Int((resolved[2] * 255).rounded())
            let hex = String(format: "#%02x%02x%02x", min(255, max(0, r)), min(255, max(0, g)), min(255, max(0, b)))
            webView.evaluateJavaScript("window.__netfleetApplyHostAccent && window.__netfleetApplyHostAccent('\(hex)');", completionHandler: nil)
        }
        #endif
    }
}

#if os(iOS)
public struct NetFleetWebViewContainer: UIViewRepresentable {
    @ObservedObject var session: NetFleetWebSession

    public init(session: NetFleetWebSession) {
        self.session = session
    }

    public func makeUIView(context: Context) -> UIView {
        let host = UIView(frame: .zero)
        host.backgroundColor = .clear
        attachWebView(to: host)
        return host
    }

    public func updateUIView(_ uiView: UIView, context: Context) {
        attachWebView(to: uiView)
    }

    private func attachWebView(to container: UIView) {
        let wv = session.webView
        guard wv.superview !== container else { return }
        wv.removeFromSuperview()
        wv.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(wv)
        NSLayoutConstraint.activate([
            wv.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            wv.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            wv.topAnchor.constraint(equalTo: container.topAnchor),
            wv.bottomAnchor.constraint(equalTo: container.bottomAnchor),
        ])
    }
}
#elseif os(macOS)
public struct NetFleetWebViewContainer: NSViewRepresentable {
    @ObservedObject var session: NetFleetWebSession

    public init(session: NetFleetWebSession) {
        self.session = session
    }

    public func makeNSView(context: Context) -> NSView {
        let host = NSView(frame: .zero)
        attachWebView(to: host)
        return host
    }

    public func updateNSView(_ nsView: NSView, context: Context) {
        attachWebView(to: nsView)
    }

    private func attachWebView(to container: NSView) {
        let wv = session.webView
        guard wv.superview !== container else { return }
        wv.removeFromSuperview()
        wv.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(wv)
        NSLayoutConstraint.activate([
            wv.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            wv.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            wv.topAnchor.constraint(equalTo: container.topAnchor),
            wv.bottomAnchor.constraint(equalTo: container.bottomAnchor),
        ])
    }
}
#endif

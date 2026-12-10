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
    private var _webView: WKWebView?
    private var lastIsCompact: Bool = false
    private var pendingCommands: [String] = []
    private var hasStartedInitialLoad: Bool = false
    private var cancellables = Set<AnyCancellable>()

    public var existingWebView: WKWebView? {
        _webView
    }

    public var webView: WKWebView {
        ensureWebView()
    }

    public init(controller: TunnelManagerController, initialCompact: Bool = false) {
        self.bridge = AppleDesktopAPIBridge(controller: controller)
        self.lastIsCompact = initialCompact
        controller.$connectionStatus
            .removeDuplicates()
            .dropFirst()
            .map { _ in () }
            .merge(with: controller.$telemetryRevision.dropFirst().map { _ in () })
            .debounce(for: .milliseconds(250), scheduler: RunLoop.main)
            .receive(on: RunLoop.main)
            .sink { [weak self] _ in
                self?.sendCommand("refresh")
            }
            .store(in: &cancellables)
    }

    @discardableResult
    public func ensureWebView() -> WKWebView {
        if let existing = _webView {
            return existing
        }

        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        config.setURLSchemeHandler(bridge, forURLScheme: AppleDesktopAPIBridge.appScheme)
        config.userContentController.add(bridge, name: "netfleetState")

        let initialView = ProcessInfo.processInfo.environment["OPL_NETFLEET_INITIAL_VIEW"]?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let validViews = ["overview", "exits", "providers", "regions", "config", "events"]
        var bootstrapLines = [
            "window.__netfleetNativeChrome = true;",
            "document.documentElement.dataset.nfSizeClass = '\(lastIsCompact ? "compact" : "regular")';",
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
        self._webView = webView

        if !hasStartedInitialLoad {
            hasStartedInitialLoad = true
            webView.load(URLRequest(url: bridge.launchURL))
        }

        if !pendingCommands.isEmpty {
            let queued = pendingCommands
            pendingCommands.removeAll()
            for cmd in queued {
                dispatchCommand(cmd, to: webView)
            }
        }

        return webView
    }

    public func sendCommand(_ command: String) {
        guard let webView = _webView else {
            if pendingCommands.count < 16 {
                pendingCommands.append(command)
            }
            return
        }
        dispatchCommand(command, to: webView)
    }

    private func dispatchCommand(_ command: String, to webView: WKWebView) {
        guard let encoded = try? JSONSerialization.data(withJSONObject: [command], options: []),
              let arrayLiteral = String(data: encoded, encoding: .utf8)
        else { return }
        webView.evaluateJavaScript(
            "window.dispatchEvent(new CustomEvent('netfleet-command', { detail: (\(arrayLiteral))[0] }));",
            completionHandler: nil
        )
    }

    public func updateSizeClass(isCompact: Bool) {
        guard isCompact != lastIsCompact else { return }
        lastIsCompact = isCompact
        guard let webView = _webView else { return }
        let label = isCompact ? "compact" : "regular"
        webView.evaluateJavaScript(
            "document.documentElement.dataset.nfSizeClass = '\(label)'; window.dispatchEvent(new Event('netfleet-size-class'));",
            completionHandler: nil
        )
    }

    public func syncAccentIfNeeded() {
        #if os(iOS)
        guard let webView = _webView else { return }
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
private final class WebViewHostContainer: UIView {
    weak var session: NetFleetWebSession?

    override func didMoveToWindow() {
        super.didMoveToWindow()
        guard window != nil, let session else { return }
        attach(session.ensureWebView())
    }

    func attach(_ wv: WKWebView) {
        guard wv.superview !== self else { return }
        wv.removeFromSuperview()
        wv.translatesAutoresizingMaskIntoConstraints = false
        addSubview(wv)
        NSLayoutConstraint.activate([
            wv.leadingAnchor.constraint(equalTo: leadingAnchor),
            wv.trailingAnchor.constraint(equalTo: trailingAnchor),
            wv.topAnchor.constraint(equalTo: topAnchor),
            wv.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])
    }
}

public struct NetFleetWebViewContainer: UIViewRepresentable {
    let session: NetFleetWebSession

    public init(session: NetFleetWebSession) {
        self.session = session
    }

    public func makeUIView(context: Context) -> UIView {
        let host = WebViewHostContainer(frame: .zero)
        host.backgroundColor = .clear
        host.session = session
        let wv = session.ensureWebView()
        if wv.superview == nil {
            host.attach(wv)
        }
        return host
    }

    public func updateUIView(_ uiView: UIView, context: Context) {
        guard let host = uiView as? WebViewHostContainer else { return }
        host.session = session
        if host.window != nil || session.existingWebView?.superview == nil {
            host.attach(session.ensureWebView())
        }
    }
}
#elseif os(macOS)
private final class WebViewHostNSContainer: NSView {
    weak var session: NetFleetWebSession?

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        guard window != nil, let session else { return }
        attach(session.ensureWebView())
    }

    func attach(_ wv: WKWebView) {
        guard wv.superview !== self else { return }
        wv.removeFromSuperview()
        wv.translatesAutoresizingMaskIntoConstraints = false
        addSubview(wv)
        NSLayoutConstraint.activate([
            wv.leadingAnchor.constraint(equalTo: leadingAnchor),
            wv.trailingAnchor.constraint(equalTo: trailingAnchor),
            wv.topAnchor.constraint(equalTo: topAnchor),
            wv.bottomAnchor.constraint(equalTo: bottomAnchor),
        ])
    }
}

public struct NetFleetWebViewContainer: NSViewRepresentable {
    let session: NetFleetWebSession

    public init(session: NetFleetWebSession) {
        self.session = session
    }

    public func makeNSView(context: Context) -> NSView {
        let host = WebViewHostNSContainer(frame: .zero)
        host.session = session
        let wv = session.ensureWebView()
        if wv.superview == nil {
            host.attach(wv)
        }
        return host
    }

    public func updateNSView(_ nsView: NSView, context: Context) {
        guard let host = nsView as? WebViewHostNSContainer else { return }
        host.session = session
        if host.window != nil || session.existingWebView?.superview == nil {
            host.attach(session.ensureWebView())
        }
    }
}
#endif

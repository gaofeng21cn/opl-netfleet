import NetworkExtension
import SwiftUI
#if os(iOS)
import UIKit
#elseif os(macOS)
import AppKit
#endif

public enum AppNavigationSection: String, CaseIterable, Identifiable, Hashable {
    case overview
    case exits
    case providers
    case regions
    case config
    case events

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .overview: return "概览"
        case .exits: return "出口"
        case .providers: return "机场"
        case .regions: return "地区"
        case .config: return "配置"
        case .events: return "诊断"
        }
    }

    public var systemImage: String {
        switch self {
        case .overview: return "house.fill"
        case .exits: return "point.topleft.down.curvedto.point.bottomright.up"
        case .providers: return "airplane.departure"
        case .regions: return "globe"
        case .config: return "slider.horizontal.3"
        case .events: return "waveform.path.ecg"
        }
    }

    public static var primarySections: [AppNavigationSection] {
        [.overview, .exits, .providers, .regions]
    }

    public static var secondarySections: [AppNavigationSection] {
        [.config, .events]
    }

    public static var compactPrimaryTabs: [AppNavigationSection] {
        [.overview, .exits, .providers, .config, .events]
    }
}

public enum NetFleetFormatters {
    public static func vpnStatusTitle(_ status: NEVPNStatus) -> String {
        switch status {
        case .invalid: return "未安装系统配置"
        case .disconnected: return "已就绪 · 待机/旁路"
        case .connecting: return "隧道建立中…"
        case .connected: return "单进程隧道运行中"
        case .reasserting: return "网络切换重连中…"
        case .disconnecting: return "正在断开…"
        @unknown default: return "未知状态"
        }
    }

    public static func vpnStatusColor(_ status: NEVPNStatus) -> Color {
        switch status {
        case .connected: return .green
        case .connecting, .reasserting: return .orange
        case .invalid: return .secondary
        default: return .blue
        }
    }
}

public struct NetFleetSurfaceCard<Content: View>: View {
    private let title: String?
    private let subtitle: String?
    private let content: Content

    public init(
        title: String? = nil,
        subtitle: String? = nil,
        @ViewBuilder content: () -> Content
    ) {
        self.title = title
        self.subtitle = subtitle
        self.content = content()
    }

    public var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            if let title, !title.isEmpty {
                VStack(alignment: .leading, spacing: 3) {
                    Text(title)
                        .font(.headline)
                    if let subtitle, !subtitle.isEmpty {
                        Text(subtitle)
                            .font(.caption)
                            .foregroundStyle(.secondary)
                    }
                }
            }
            content
        }
        .padding(16)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(surfaceColor, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .stroke(Color.primary.opacity(0.08), lineWidth: 0.75)
        )
    }

    private var surfaceColor: Color {
        #if os(iOS)
        return Color(uiColor: .secondarySystemGroupedBackground)
        #elseif os(macOS)
        return Color(nsColor: .controlBackgroundColor)
        #else
        return Color.secondary.opacity(0.1)
        #endif
    }
}

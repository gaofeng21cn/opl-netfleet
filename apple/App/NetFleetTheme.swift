import NetworkExtension
import SwiftUI
#if os(iOS)
import UIKit
#elseif os(macOS)
import AppKit
#endif

public enum AppNavigationSection: String, CaseIterable, Identifiable, Hashable {
    case overview
    case egressRouting
    case serviceCards
    case cloudSubscriptions
    case networkSystem

    public var id: String { rawValue }

    public var title: String {
        switch self {
        case .overview: return "总览"
        case .egressRouting: return "出口选路"
        case .serviceCards: return "业务分流"
        case .cloudSubscriptions: return "云端与订阅"
        case .networkSystem: return "网络与系统"
        }
    }

    public var systemImage: String {
        switch self {
        case .overview: return "gauge.with.dots.needle.33percent"
        case .egressRouting: return "globe.asia.australia.fill"
        case .serviceCards: return "square.grid.2x2.fill"
        case .cloudSubscriptions: return "icloud.and.arrow.down.fill"
        case .networkSystem: return "network.badge.shield.half.filled"
        }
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

    public static func delayColor(_ delayMS: Int?) -> Color {
        guard let delayMS, delayMS > 0 else { return .secondary }
        if delayMS < 140 { return .green }
        if delayMS < 280 { return .orange }
        return .red
    }

    public static func formatBytes(_ bytes: Int64?) -> String {
        guard let bytes, bytes >= 0 else { return "—" }
        let gib = Double(bytes) / (1024.0 * 1024.0 * 1024.0)
        if gib >= 1024.0 {
            return String(format: "%.2f TiB", gib / 1024.0)
        }
        if gib >= 1.0 {
            return String(format: "%.1f GiB", gib)
        }
        let mib = Double(bytes) / (1024.0 * 1024.0)
        return String(format: "%.1f MiB", mib)
    }

    public static func formatRemainingTTL(_ seconds: Int64?) -> String {
        guard let seconds, seconds > 0 else { return "已到期" }
        let hours = seconds / 3600
        let minutes = (seconds % 3600) / 60
        if hours > 0 {
            return "\(hours)h \(minutes)m"
        }
        return "\(max(1, minutes))m"
    }

    public static func formatTimestamp(_ unixSec: Int64?) -> String {
        guard let unixSec, unixSec > 0 else { return "尚未同步" }
        let date = Date(timeIntervalSince1970: TimeInterval(unixSec))
        let formatter = DateFormatter()
        formatter.dateFormat = "MM-dd HH:mm:ss"
        return formatter.string(from: date)
    }

    public static func trunkLabel(_ trunk: String) -> String {
        switch trunk {
        case "direct": return "直连 Direct"
        case "overseas": return "海外加速"
        default: return trunk
        }
    }

    public static func activationBadgeText(for card: ServiceCardItem) -> String {
        switch card.activation {
        case "temporary":
            return "临时独立 · \(formatRemainingTTL(card.remainingSeconds))"
        case "permanent":
            return "常驻独立"
        default:
            if card.trunkCustomized {
                return "主干改写 · \(trunkLabel(card.baseTrunk))"
            }
            return "跟随主干"
        }
    }

    public static func activationBadgeColor(for card: ServiceCardItem) -> Color {
        switch card.activation {
        case "temporary": return .orange
        case "permanent": return .blue
        default:
            return card.trunkCustomized ? .teal : .secondary
        }
    }

    public static func readClipboardString() -> String? {
        #if os(iOS)
        return UIPasteboard.general.string
        #elseif os(macOS)
        return NSPasteboard.general.string(forType: .string)
        #else
        return nil
        #endif
    }
}

public struct NetFleetSurfaceCard<Content: View>: View {
    private let content: Content

    public init(@ViewBuilder content: () -> Content) {
        self.content = content()
    }

    public var body: some View {
        content
            .padding(14)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(.regularMaterial, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .strokeBorder(Color.primary.opacity(0.08), lineWidth: 1)
            )
    }
}

public struct NetFleetPillBadge: View {
    public let text: String
    public let tint: Color

    public init(_ text: String, tint: Color = .accentColor) {
        self.text = text
        self.tint = tint
    }

    public var body: some View {
        Text(text)
            .font(.caption.weight(.semibold))
            .padding(.horizontal, 9)
            .padding(.vertical, 4)
            .background(tint.opacity(0.14), in: Capsule())
            .foregroundStyle(tint)
    }
}

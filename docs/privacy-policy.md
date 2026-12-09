# OPL NetFleet Privacy Policy / 隐私政策

Last updated: December 9, 2026

**OPL NetFleet** is a native iOS, iPadOS, and macOS network policy and `NEPacketTunnelProvider` client designed to help users manage rule-based routing, service cards, and on-device tunnel preferences for their own endpoints and self-hosted gateways (such as OpenWrt routers or personal desktop/cloud instances). **OPL NetFleet does not provide built-in proxy servers, commercial VPN accounts, or traffic brokerage.**

**OPL NetFleet** 是一款面向个人设备与自托管网关（如 OpenWrt 路由器、个人桌面端或自建云端站点）的原生网络策略与分流客户端。**本应用不内置任何代理服务器、不提供商业 VPN 账号服务，也不经营流量中转服务。**

---

## 1. No Data Collected by Developer / 开发者不收集个人或流量数据

We respect your privacy and adhere strictly to a **zero data collection** model:

- **No Traffic Logging or Inspection（不采集任何网络流量）**：OPL NetFleet processes DNS and packet routing locally on your device inside Apple's `NEPacketTunnelProvider` sandbox according to your own local policy configuration. Browsing history, DNS queries, HTTP/TLS payloads, destination IPs, and connection logs are **never** collected, uploaded, inspected, analytics-tracked, sold, or shared with the developer or third parties.
- **No Account Required & Offline Demo Mode（无需注册账号与离线演示模式）**：All offline policy inspection, rule/card editing, local tunnel controls, and the built-in **离线体验（演示模式）** work directly on-device with zero network calls and without creating or signing into any developer account.
- **No Tracking or Ads（无广告与跨应用追踪）**：OPL NetFleet contains **no** third-party advertising SDKs, **no** third-party analytics SDKs, and **does not** track you across apps or websites.

---

## 2. On-Device Storage & Optional User-Configured Services / 本地存储与可选自建连接

- **On-Device App Group Storage（设备本地容器存储）**：Your routing rulesets (`.mrs`), service card overrides, tunnel parameters, and memory telemetry snapshots are stored locally in the iOS App Group container (`group.com.onepersonlab.netfleet`) protected by iOS Data Protection (`FileProtectionType.completeUntilFirstUserAuthentication`).
- **Wi-Fi SSID & Local Network Permissions（可信 Wi-Fi 与本地网络权限说明）**：
  - `Access Wi-Fi Information` is used strictly on-device by `NEOnDemandRule` so iOS can automatically disconnect the local tunnel when you join a trusted home or lab router Wi-Fi network you explicitly configured (eliminating double encapsulation). Your Wi-Fi SSIDs and BSSIDs remain strictly on your device and are never uploaded.
  - Local Network permission is requested only if you configure local-network gateways or LAN endpoints on your own private network.
- **Optional User-Configured Sync & Subscriptions（可选用户自配云端与订阅拉取）**：Only if you explicitly paste a subscription URL, deep link, or sign in / bind to **OPL Cloud** (for example `https://netfleet.medopl.com` or your own self-hosted server), OPL NetFleet connects directly to the user-specified endpoint to register your device seat, fetch your subscriptions and routing policy, and sync user-configured trusted Wi-Fi SSIDs. Credentials stored for user-configured endpoints remain strictly on your device until you disconnect.

---

## 3. Data Deletion & Permission Revocation / 数据删除与权限撤销

- Tap **「断开连接」** inside **配置** (`OPL Cloud 自动同步`) to immediately remove any saved OPL Cloud site credentials from your device.
- Remove trusted SSIDs in **配置 -> 可信 Wi-Fi 自动旁路**, edit or reset service rules in **出口** / **配置 -> 业务规则**, or remove the VPN configuration in **iOS Settings -> General -> VPN & Device Management**.
- Uninstalling **OPL NetFleet** permanently deletes all locally stored policies, rulesets, cached telemetry snapshots, and preferences.

---

## 4. Contact / 联系方式

If you have questions about privacy, App Review compliance, or security issues, please open an issue at:

https://github.com/gaofeng21cn/opl-netfleet/issues

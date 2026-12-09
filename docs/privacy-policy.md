# OPL NetFleet Privacy Policy / 隐私政策

Last updated: December 9, 2026

**OPL NetFleet** is a native iOS, iPadOS, and macOS network policy and `NEPacketTunnelProvider` client designed to help users manage rule-based routing, service cards, and on-device tunnel preferences for their own endpoints and self-hosted gateways (such as OpenWrt routers or personal desktop/cloud instances). **OPL NetFleet does not provide built-in proxy servers, commercial VPN accounts, or traffic brokerage.**

**OPL NetFleet** 是一款面向个人设备与自托管网关（如 OpenWrt 路由器、个人桌面端或自建云端站点）的原生网络策略与分流客户端。**本应用不内置任何代理服务器、不提供商业 VPN 账号服务，也不经营流量中转服务。**

---

## 1. No Data Collected by Developer / 开发者不收集个人或流量数据

We respect your privacy and adhere strictly to a **zero data collection** model:

- **No Traffic Logging or Inspection（不采集任何网络流量）**：OPL NetFleet processes DNS and packet routing locally on your device inside Apple's `NEPacketTunnelProvider` sandbox according to your own local policy configuration. Browsing history, DNS queries, HTTP/TLS payloads, destination IPs, and connection logs are **never** collected, uploaded, inspected, analytics-tracked, sold, or shared with the developer or third parties.
- **No Account Required（无需注册账号）**：All offline policy inspection, custom service routing card configuration, rule editing, and local tunnel controls work directly on-device without creating or signing into any developer account.
- **No Tracking or Ads（无广告与跨应用追踪）**：OPL NetFleet contains **no** third-party advertising SDKs, **no** third-party analytics SDKs, and **does not** track you across apps or websites.

---

## 2. On-Device Storage & Optional User-Configured Services / 本地存储与可选自建连接

- **On-Device App Group Storage（设备本地容器存储）**：Your routing rulesets (`.mrs`), service card overrides, tunnel parameters, and memory telemetry snapshots are stored locally in the iOS App Group container (`group.com.onepersonlab.netfleet`) protected by iOS Data Protection (`FileProtectionType.completeUntilFirstUserAuthentication`).
- **Wi-Fi SSID & Local Network Permissions（可信 Wi-Fi 与本地网络权限说明）**：
  - `Access Wi-Fi Information` is used strictly on-device by `NEOnDemandRule` so iOS can automatically disconnect the local tunnel when you join a trusted home or lab router Wi-Fi network you explicitly configured (eliminating double encapsulation). Your Wi-Fi SSIDs and BSSIDs remain strictly on your device and are never uploaded.
  - Local Network permission is requested only if you configure local-network gateways or LAN endpoints on your own private network.
- **Optional User-Configured Sync & Subscriptions（可选用户自配云端与订阅拉取）**：Only if you explicitly paste a subscription URL, deep link, or self-hosted **OPL Cloud** (for example `https://netfleet.medopl.com` or your own self-hosted server) grant/device token, OPL NetFleet connects directly to the user-specified endpoint to fetch your configuration or synchronize your own device policy state. Credentials stored for user-configured endpoints remain on your device until you clear or unbind them.

---

## 3. Data Deletion & Permission Revocation / 数据删除与权限撤销

- Tap **「解除绑定」** inside **云端与订阅** to immediately remove any saved OPL Cloud site credentials from your device.
- Remove trusted SSIDs in **网络与系统**, reset customized cards to defaults in **业务分流卡片**, or remove the VPN configuration in **iOS Settings -> General -> VPN & Device Management**.
- Uninstalling **OPL NetFleet** permanently deletes all locally stored policies, rulesets, cached telemetry snapshots, and preferences.

---

## 4. Contact / 联系方式

If you have questions about privacy, App Review compliance, or security issues, please open an issue at:

https://github.com/gaofeng21cn/opl-netfleet/issues

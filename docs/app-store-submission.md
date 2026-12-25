# OPL NetFleet App Store Submission Metadata

This document owns the editable App Store listing copy, review guidance, and App Privacy mapping for the native iOS / iPadOS client (`OPLNetFleetHost`). It is not a live status report; verify the live record with `node scripts/apple/asc-appstore.mjs status --version 1.2.1`.

The App Store script uses a local copy of the shared `opl-release/scripts/asc/asc-client.mjs` module. Pass `--timeout-sec` to change the default 15-minute build wait or 3-minute budget per screenshot. After a timeout, check the remote result before repeating a write, especially with `--replace`.

## Distribution Policy & Guideline 5.4 Status

On 2026-12-14, Apple App Review rejected iOS `1.2.1 (83)` (submission `8916a909-b802-404b-a87b-2f4aeb861efb`) with two issues:

- **Guideline 5.4 - Legal - VPN Apps**: All VPN apps (`NEPacketTunnelProvider`) must be submitted from a Company / Organization Apple Developer Program account. Apple attached an **Extended Review** warning noting that repeated Individual-account submissions risk extended review times and removal from the Apple Developer Program.
- **Guideline 2.1(a) - Information Needed**: Review requested either a demo account (username and password in App Review Information) or a full-functionality demonstration mode to verify all features and account types.

Active distribution policy:

- **Current iOS channel (Individual account)**: Distribute strictly via **Internal TestFlight** (`OPL NetFleet Internal Auto`, automatic internal team access, zero App Review and zero External Beta Review):
  - `OPL_APPLE_TEAM_ID=<TEAM_ID> node scripts/apple/distribute-ios.mjs archive /tmp/out`
  - `OPL_APPLE_TEAM_ID=<TEAM_ID> node scripts/apple/distribute-ios.mjs upload /tmp/out --timeout-sec 900`
  - Do **not** run `node scripts/apple/asc-appstore.mjs submit` or `node scripts/apple/distribute-ios.mjs upload --external` under an Individual account. `asc-appstore.mjs submit` now fails closed unless `--confirm-organization-account` is explicitly passed.
- **Future App Store prerequisite**: Resume App Store submission only after transferring app `6844974313` to a Company / Organization Apple Developer Program account **and** resolving Guideline 2.1(a) (dedicated OPL Cloud review demo credentials in App Review Information plus an interactive, bilingual full-feature demo mode).

## Submission Identity

- App name: `OPL NetFleet`
- App Store Connect ID: `6844974313`
- Bundle IDs: `com.onepersonlab.netfleet.apple` (`OPLNetFleetHost`), `com.onepersonlab.netfleet.apple.tunnel` (`OPLNetFleetTunnel`)
- SKU: `opl-netfleet-ios`
- Primary category: `Utilities` (`UTILITIES`)
- Secondary category: `Developer Tools` (`DEVELOPER_TOOLS`)
- Age rating: `4+`
- Copyright: `2026 Feng Gao`
- Availability: Global excluding France (`FRA`) and China mainland (`CHN`).

## Store Copy (`zh-Hans`)

Subtitle (14 chars, max 30):

> 多端网络策略与规则路由客户端

Promotional text:

> 在 iPhone 与 iPad 上统一管理个人多端网络策略、业务分流规则与可信 Wi-Fi 自动旁路，与 macOS 桌面端及自托管 OpenWrt 网关保持一致体验。

Description:

> OPL NetFleet 是面向个人多端环境的原生网络策略客户端，用于在 iPhone、iPad、macOS 与自托管 OpenWrt 网关间保持一致的规则与路由体验，并针对 iPhone、折叠屏及 iPad 做了自适应分栏布局。
>
> 本应用不内置任何远程服务器，不提供商业 VPN 或公共代理服务，仅作为面向用户自有配置与自托管网关的本地策略引擎运行。
>
> 核心功能：
>
> • 多端一致工作台：完整承接「概览 / 出口 / 来源 / 地区 / 配置 / 事件」六大功能模块，在 iPhone 紧凑标签栏与 iPad / 折叠屏分栏侧边栏间自然适配。
> • 业务出口与质量探测：按业务用途独立管理出口策略，支持多源健康探测自动优选或手动指定目标地区，清晰展示当前活跃状态与延迟指标。
> • 规则分流与配置管理：统一管理个人配置来源、自定义业务规则、地区映射与配置备份恢复，并在本地实时呈现运行状态与内存占用。
> • 可信 Wi-Fi 自动旁路：连接至已部署个人网关的家庭或实验室可信 Wi-Fi 时由系统原生自动断开隧道直连放行；离开可信 Wi-Fi 切换至蜂窝或外部网络时自动恢复接管。
> • OPL Cloud 自动同步（可选）：支持登录个人或自托管 OPL Cloud 控制台，自动同步配置来源、分流策略与可信 Wi-Fi 列表；不登录账号也可通过本地模式独立使用。
>
> 内置离线演示模式：无需账号或外部服务器，点击概览页「离线体验（演示模式）」即可体验完整界面与交互。

Keywords (`<= 100` chars):

> `网络工具,规则路由,分流策略,OpenWrt,WiFi旁路,自托管,网络诊断,效率工具,开发者`

## Public URLs

- Privacy Policy URL: `https://github.com/gaofeng21cn/opl-netfleet/blob/main/docs/privacy-policy.md`
- Support URL: `https://github.com/gaofeng21cn/opl-netfleet/blob/main/docs/ios-support.md`
- Marketing URL: `https://netfleet.medopl.com`

## App Review Notes

> OPL NetFleet 1.2.1 is a native iOS/iPadOS rule-based network policy client for users managing their own network configurations and self-hosted OpenWrt or macOS gateways. It is strictly a personal network management utility—not a commercial VPN or public proxy service.
>
> **App Store Guideline 5.4 & Privacy Compliance:**
> - OPL NetFleet contains NO built-in remote servers and provides NO commercial VPN or public proxy service. Users bring their own local configurations or personal self-hosted gateways.
> - OPL Cloud sign-in is completely optional for syncing user-owned self-hosted configurations across devices; the app works standalone in local mode or Demo Mode with no account.
> - All packet routing and DNS evaluation run strictly on-device inside `NEPacketTunnelProvider`. No browsing history, DNS queries, or user traffic are collected or transmitted to developer servers.
> - China mainland (`CHN`) and France (`FRA`) are excluded from App Store distribution availability.
> - There are no in-app purchases, no ads, and no third-party analytics SDKs.
>
> **VPN Functionality & Data Disclosure (Guideline 2.1.0):**
> - **What user information is the app collecting using VPN?** None. OPL NetFleet does not collect any user information through its `NEPacketTunnelProvider` (VPN) functionality. All packet routing, DNS resolution, rule matching, and egress health checks execute strictly on-device based on the user's own local configuration or self-hosted gateway rules. Browsing history, DNS queries, HTTP/TLS payloads, destination IPs, connection logs, and personal identifiers are never collected, logged remotely, or transmitted to the developer.
> - **For what purposes are you collecting this information?** Not applicable—no user information is collected via VPN. `NEPacketTunnelProvider` is used solely on-device to apply user-configured rule-based routing for the user's own endpoints and self-hosted gateways (OpenWrt routers or macOS), display local diagnostics, and support on-device `NEOnDemandRule` trusted Wi-Fi auto-bypass (SSIDs stay on-device and are never collected for analytics or tracking). Optional OPL Cloud sign-in only syncs user-owned routing policies across personal devices and never receives VPN traffic or browsing data.
> - **Will the data be shared with any third parties, and where is it stored?** No. Because no user data is collected via VPN, none is sold, shared, or stored on developer or third-party servers. User-created routing rulesets and preferences are stored strictly on-device inside the iOS App Group container (`group.com.onepersonlab.netfleet`, protected by iOS Data Protection) and are permanently deleted upon uninstall. Privacy Policy: https://github.com/gaofeng21cn/opl-netfleet/blob/main/docs/privacy-policy.md
>
> **Offline Demo Mode (No account, server, or credentials required for review):**
> 1. Launch OPL NetFleet and tap **"离线体验（演示模式）"** on the **概览** (Overview) tab to explore the complete offline simulation with no sign-in required.
> 2. Inspect runtime status, memory indicator, trusted Wi-Fi quick toggle, and egress status cards on **概览**.
> 3. Switch to **出口** (Egresses) to test automatic vs. manual region selection and per-service routing policies.
> 4. Switch to **来源 / 机场** (Sources) and **地区** (Regions) to inspect configuration sources, health probing, and optional BYO configuration import or self-hosted OPL Cloud sync.
> 5. Switch to **配置** (Configuration) to inspect routing rule groups, optional OPL Cloud self-hosted sync, and **可信 Wi-Fi 自动旁路** (Trusted Wi-Fi auto-bypass via `NEOnDemandRule`, e.g., adding `Home-WiFi`).
> 6. Switch to **诊断** (Diagnostics) to inspect operational event filtering.

## App Privacy Questionnaire Checklist (ASC Web UI)

1. Navigate to App Store Connect -> **App Privacy**.
2. Click **Get Started** -> select **No, we do not collect data from this app** -> Save -> Publish.

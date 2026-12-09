# OPL NetFleet App Store Submission Metadata

This document owns the editable App Store listing copy, review guidance, and App Privacy mapping for the native iOS / iPadOS client (`OPLNetFleetHost`). It is not a live status report; verify the live record with `node scripts/apple/asc-appstore.mjs status --version 1.1.1`.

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

> 多端网络策略与按需分流客户端

Promotional text:

> 在 iPhone 与 iPad 上统一管理个人多端网络策略、业务分流卡片与可信 Wi-Fi 自动旁路，配合自托管 OpenWrt 网关与桌面端保持一致体验。

Description:

> OPL NetFleet 是一款专为自托管网络运维与多端统一策略管理设计的原生 iOS / iPadOS 客户端，与桌面端及自托管 OpenWrt 透明网关共享同一套业务分流语义模型。
>
> 本应用不内置任何公共代理服务器或商业节点，仅作为面向用户自有配置与受控终端的本地网络策略引擎运行。
>
> 核心功能：
>
> • 单进程 NetworkExtension 引擎：基于系统原生 NEPacketTunnelProvider 与 App Group 零端口 IPC 架构运行，实时呈现扩展进程 phys_footprint 内存水位，兼顾高稳定性与低资源占用。
> • 业务出口 1:1 选路：按业务用途独立管理海外加速与专有出口策略，支持自动多源健康探测选优或手动锁定目标地区，清晰展示活跃节点与延迟状态。
> • 可定制业务分流卡片：内置分类筛选与关键词检索，支持将常用服务设置为跟随默认主干、临时独立分流（到期自动归位）或常驻独立策略，并支持新增自定义域名后缀与 IP CIDR 规则。
> • 可信 Wi-Fi 自动旁路：利用系统 NEOnDemandRule 能力，在连接至已部署个人网关的家庭或实验室 Wi-Fi 时自动旁路扩展以消除双重封装；离开可信 Wi-Fi 切入蜂窝或外部网络时毫秒级自动接管。
> • 可选 OPL Cloud 同步：支持按需粘贴用户自有的订阅配置或深度链接，并支持配合自托管 OPL Cloud 控制台双向同步站点策略（可选功能，无需账号即可离线浏览与编辑本地策略）。

Keywords (`<= 100` chars):

> `网络工具,分流规则,策略路由,OpenWrt,WiFi旁路,自托管,网络诊断,效率工具,开发者`

## Public URLs

- Privacy Policy URL: `https://github.com/gaofeng21cn/opl-netfleet/blob/main/docs/privacy-policy.md`
- Support URL: `https://github.com/gaofeng21cn/opl-netfleet/blob/main/docs/ios-support.md`
- Marketing URL: `https://netfleet.medopl.com`

## App Review Notes

> OPL NetFleet 1.1.1 is a native iOS/iPadOS network utility and `NEPacketTunnelProvider` policy client for users managing their own network configurations and self-hosted OpenWrt / desktop gateways.
>
> **App Store Guideline 5.4 & Privacy Compliance:**
> - OPL NetFleet contains NO built-in proxy/VPN servers and provides NO commercial VPN service. Users bring their own local policy rules, configurations, or self-hosted endpoints.
> - All packet routing and DNS evaluation stay strictly on-device inside the user's local `NEPacketTunnelProvider` sandbox. No user traffic, DNS queries, browsing history, or Wi-Fi SSIDs are collected, logged, or sent to developer servers.
> - China mainland (`CHN`) and France (`FRA`) are excluded from App Store distribution availability.
> - There is no mandatory account login, no in-app purchase, and no third-party advertising or analytics SDKs.
>
> **How to Review Offline Without Any External Account or Server:**
> 1. Launch OPL NetFleet (no sign-in required).
> 2. Open **总览** (Overview) to inspect the tunnel status card, 50 MiB Jetsam budget badge, and quick egress overview.
> 3. Switch to **出口选路** (1:1 Egress Routing) to review automatic vs. manual region selection controls and offline App Group persistence.
> 4. Switch to **业务分流卡片** (Service Cards), use the search bar or category chips, tap any service card to adjust trunk/override/TTL settings, or tap `+` ("新建业务卡片") to create a custom domain suffix / IP CIDR rule card locally.
> 5. Switch to **云端与订阅** (Cloud & Subscriptions) to view the optional BYO subscription import & self-hosted OPL Cloud Site-Sync controls.
> 6. Switch to **网络与系统** (Network & System) to add a trusted Wi-Fi SSID (e.g., `Home-WiFi`), toggle `NEOnDemandRule` connect/bypass rules, and tap **"写入系统网络偏好"** to install and verify the native `NETunnelProviderManager` configuration prompt on iOS.

## App Privacy Questionnaire Checklist (ASC Web UI)

1. Navigate to App Store Connect -> **App Privacy**.
2. Click **Get Started** -> select **No, we do not collect data from this app** -> Save -> Publish.

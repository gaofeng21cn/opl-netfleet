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

> OPL NetFleet 是一款专为自托管网络运维与多端同源策略管理设计的原生 iOS / iPadOS 客户端，与 macOS 桌面端及 OpenWrt 透明网关共享同一套控制面体验、业务分流模型与 OPL Cloud 自动下发体系，并针对 iPhone、折叠屏及 iPad 做了原生自适应布局。
>
> 本应用不内置任何公共代理服务器或商业节点，仅作为面向用户自有配置与受控终端的本地网络策略引擎运行，同时提供一键「离线体验（演示模式）」供零账号快速预览。
>
> 核心功能：
>
> • 多端同源自适应控制面：在 iPhone 紧凑标签页与 iPad / 折叠屏分栏侧边栏间无缝切换，完整承接桌面端「概览 / 出口 / 来源 / 地区 / 配置 / 事件」六大工作台能力。
> • 单进程 NetworkExtension 引擎：基于系统原生 NEPacketTunnelProvider 与 App Group 零端口 IPC 架构运行，实时呈现扩展进程 phys_footprint 内存水位，兼顾高稳定性与低资源占用。
> • 业务出口 1:1 选路：按业务用途独立管理海外加速与专有出口策略，支持自动多源健康探测选优或手动锁定目标地区，清晰展示活跃节点与延迟状态。
> • 可定制业务分流与来源管理：统一管理本地订阅、节点质量、自定义业务规则、地区映射与策略备份恢复。
> • 可信 Wi-Fi 自动旁路：利用系统 NEOnDemandRule 能力，在连接至已部署个人网关的家庭或实验室 Wi-Fi 时自动旁路扩展以消除双重封装；离开可信 Wi-Fi 切入蜂窝或外部网络时毫秒级自动接管。
> • 可选 OPL Cloud 一键接入与自动下发：支持用户在端内直接登录个人或自托管 OPL Cloud 控制台，自动完成设备席位分配、订阅拉取、策略下发与可信 Wi-Fi 同步（可选功能，无需账号即可通过本地模式或演示模式离线体验）。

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
> 1. Launch OPL NetFleet (no sign-in required). On **概览** (Overview), tap **「离线体验（演示模式）」** to inspect a complete interactive local simulation with simulated egresses, providers, routing rules, and `NEPacketTunnelProvider` metrics (or leave Demo Mode off to browse the empty/local configuration directly).
> 2. Review **概览** to inspect runtime status, Jetsam 50 MiB memory meter, trusted Wi-Fi quick toggle, and egress status cards.
> 3. Switch to **出口** (1:1 Egress Routing) to review automatic vs. manual region selection controls, pinned/excluded node overrides, and mapped service chips.
> 4. Switch to **来源** (Providers & Subscriptions) and **地区** (Regions & Health) to inspect subscription status, node quality, and optional BYO URL import / self-hosted OPL Cloud connection controls.
> 5. Switch to **配置** (Configuration) to review segmented rule sections (**基础接入**, **订阅与机场**, **地区映射**, **出口策略**, **业务规则**, **自动运行**, **安全与恢复**, **核心与网络**, **配置文件与备份**, **高级 JSON**), add a trusted Wi-Fi SSID (e.g., `Home-WiFi`) in **可信 Wi-Fi 自动旁路**, and inspect local diagnostics & Jetsam controls.
> 6. Switch to **事件** (Events) to view live operational timeline filtering.

## App Privacy Questionnaire Checklist (ASC Web UI)

1. Navigate to App Store Connect -> **App Privacy**.
2. Click **Get Started** -> select **No, we do not collect data from this app** -> Save -> Publish.

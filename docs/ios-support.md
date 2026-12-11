# OPL NetFleet iOS & iPadOS Support / 技术支持

**OPL NetFleet** 是面向个人多端环境的原生 iOS / iPadOS 网络策略客户端，与 macOS 桌面端及自托管 OpenWrt 网关保持一致的规则与路由体验，并针对 iPhone、折叠屏及 iPad 做了自适应分栏布局。

For installation help, bug reports, connectivity questions, or privacy inquiries, please open an issue at:

https://github.com/gaofeng21cn/opl-netfleet/issues

---

## 常见问题排查（Troubleshooting）

- **首次打开未导入配置或未登录账号能否体验完整界面？**
  - 可以。打开应用后可直接浏览 **概览**、**出口**、**来源**、**地区**、**配置** 与 **事件** 六大功能模块；也可以在 **概览** 页点击 **「离线体验（演示模式）」**，无需账号或外部服务器即可预览完整的本地模拟分流、连接探测与策略配置交互。
- **如何接入 OPL Cloud 或导入个人配置？**
  - OPL NetFleet 不内置任何远程服务器，也不提供商业 VPN 或公共代理服务。你既可在 **概览**、**来源** 或 **配置** 中登录个人或自托管的 `OPL Cloud` 账号一键接入（自动同步配置来源、分流策略与可信 Wi-Fi 列表），也可以在 **来源** 页导入个人持有的配置链接，随后点击 **「启动隧道」** 授权系统创建按需 VPN 配置。
- **接入家庭或实验室的 OpenWrt 路由器 Wi-Fi 后如何自动旁路？**
  - 前往 **概览 -> 配置 SSID** 或 **配置 -> 核心与网络 -> 可信 Wi-Fi 自动旁路**，添加对应家庭或实验室 Wi-Fi 的精确名称（SSID，区分大小写）并保存（若 OPL Cloud 账号已配置可信 Wi-Fi 列表也会自动合并）；系统会在连入该 Wi-Fi 时通过系统级 `NEOnDemandRule` 自动断开 VPN 隧道直连放行，切换至蜂窝网络或外部 Wi-Fi 时自动恢复连接。
- **反馈问题时请附带信息**
  - 提交 GitHub Issue 时请说明设备机型与 iOS / iPadOS 版本、应用版本号（如 `1.2.1 (83)`）、所处的网络环境与复现步骤。**请勿**在公开 Issue 中粘贴任何私有配置链接、认证 Token 或个人身份信息。

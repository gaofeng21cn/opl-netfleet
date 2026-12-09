# OPL NetFleet iOS & iPadOS Support / 技术支持

**OPL NetFleet** 是多端同源控制面与统一策略引擎的原生 iOS / iPadOS 客户端（与 macOS 桌面端、OpenWrt 透明网关共用同一套控制面交互、业务分流卡片与 `1:1` 出口选路模型，并在 iPhone、iPhone Duo 与 iPad 间自适应布局）。

For installation help, bug reports, connectivity questions, or privacy inquiries, please open an issue at:

https://github.com/gaofeng21cn/opl-netfleet/issues

---

## 常见问题排查（Troubleshooting）

- **首次打开未导入节点能否体验完整策略界面？**
  - 可以。打开应用后可直接浏览 **概览**、**出口**、**来源**、**地区**、**配置** 与 **事件** 六大视图；也可以在 **概览** 页点击 **「离线体验（演示模式）」**，零账号预览完整的本地模拟分流、测速探测与策略配置交互。
- **如何接入 OPL Cloud 或导入本地订阅？**
  - OPL NetFleet 不内置公共代理或商业节点。你既可在 **概览**、**来源** 或 **配置** 中直接登录自托管或 `OPL Cloud` 账号一键接入（自动分配席位、下发订阅与同步可信 Wi-Fi SSID），也可以在 **来源** 页粘贴个人持有的订阅链接，随后点击 **「启动隧道」** 授权系统创建 VPN 配置。
- **回家连上 OpenWrt 路由器 Wi-Fi 后如何自动旁路？**
  - 前往 **概览 -> 配置 SSID** 或 **配置 -> 可信 Wi-Fi 自动旁路**，添加家庭或实验室网关的精确 Wi-Fi SSID（区分大小写）并保存 `NEOnDemandRule` 规则（若云端账号已配置可信 Wi-Fi 列表也会自动合并）；系统会在连接该 SSID 时自动旁路扩展，切换至蜂窝或外部 Wi-Fi 时自动恢复接管。
- **反馈问题时请附带信息**
  - 提交 GitHub Issue 时请说明设备机型与 iOS / iPadOS 版本、应用版本号（如 `1.1.1 (78)`）、所处的网络环境与复现步骤。**请勿**在公开 Issue 中粘贴任何私有订阅链接、认证 Token 或个人身份信息。

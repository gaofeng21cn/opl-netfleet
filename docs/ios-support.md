# OPL NetFleet iOS & iPadOS Support / 技术支持

**OPL NetFleet** 是三端同构策略引擎的原生 iOS 与 iPadOS 客户端（与 OpenWrt 透明网关、macOS 桌面端共用统一业务卡片与 `1:1` 出口选路模型）。

For installation help, bug reports, connectivity questions, or privacy inquiries, please open an issue at:

https://github.com/gaofeng21cn/opl-netfleet/issues

---

## 常见问题排查（Troubleshooting）

- **首次打开未导入节点能否体验完整策略界面？**
  - 可以。打开应用后可直接浏览 **总览**、**出口选路**、**业务分流卡片**（支持搜索与新建自定义域名后缀 / IP CIDR 规则）及 **网络与系统**（可信 Wi-Fi 旁路策略配置），所有策略调整均可离线写入本地 App Group。
- **使用本机隧道需要准备什么？**
  - OPL NetFleet 不内置公共代理或商业节点。请在 **云端与订阅** 中导入你本人持有的合法配置文件或自托管 OPL Cloud 移动合成订阅链接，然后点击顶部 **「连接」** 授权系统创建 VPN 配置。
- **回家连上 OpenWrt 路由器 Wi-Fi 后如何自动旁路？**
  - 前往 **网络与系统 -> 可信 Wi-Fi 硬件零开销旁路**，添加家庭或实验室网关的精确 Wi-Fi SSID（区分大小写）并点击 **「写入系统网络偏好」**；系统内核会在连接该 SSID 时自动休眠/断开本机扩展，切换至蜂窝或外部 Wi-Fi 时自动恢复接管。
- **反馈问题时请附带信息**
  - 提交 GitHub Issue 时请说明 iOS / iPadOS 版本、应用版本号（如 `1.1.1 (77)`）、所处的网络环境与复现步骤。**请勿**在公开 Issue 中粘贴任何私有订阅链接、认证 Token 或个人身份信息。

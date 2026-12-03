<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/branding/opl-netfleet-logo-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="assets/branding/opl-netfleet-logo.png" />
    <img src="assets/branding/opl-netfleet-logo.png" alt="OPL NetFleet 标志" width="136" />
  </picture>
</p>

<p align="center">
  <strong>中文</strong> | <a href="./README.en.md">English</a>
</p>

<h1 align="center">OPL NetFleet</h1>

<p align="center"><strong>跨 OpenWrt、macOS 与多站点云端的统一代理网络控制面</strong></p>
<p align="center">单二进制 netfleetd · 双主干与特殊规则子集 · 隔离业务资格批探针 · 无中断热重载 · 多站点云管</p>

<p align="center">
  <a href="https://github.com/gaofeng21cn/opl-netfleet/actions"><img src="https://img.shields.io/github/actions/workflow/status/gaofeng21cn/opl-netfleet/netfleet-check.yml?label=checks" alt="Checks" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/latest"><img src="https://img.shields.io/github/v/release/gaofeng21cn/opl-netfleet" alt="最新版本" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0 许可证" /></a>
  <img src="https://img.shields.io/badge/platforms-OpenWrt%20%7C%20macOS%20%7C%20Cloud-blue.svg" alt="支持平台" />
</p>

<p align="center">
  <img src="./docs/assets/readme-gallery/cloud-overview-hero.png" alt="OPL NetFleet Cloud 多站点运行总览与滑出出口检查器" width="100%" />
</p>

<p align="center"><sub>NetFleet Cloud 多站点总览与右侧滑出式出口检查器（脱敏演示环境渲染）</sub></p>

<table>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-fleet-policy.png" alt="NetFleet Cloud 统一策略与特殊规则子集" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/cloud-subscriptions.png" alt="NetFleet Cloud 加密订阅库与站点授权矩阵" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>统一策略控制面</strong> · 双主干与特殊规则子集、业务探针门禁</sub></td>
    <td align="center"><sub><strong>加密订阅库与站点矩阵</strong> · AES-256-GCM 密文保管与最小权限分发</sub></td>
  </tr>
  <tr>
    <td width="50%"><img src="./docs/assets/readme-gallery/openwrt-luci-overview.png" alt="OpenWrt 原生 LuCI 双主干运行总览" /></td>
    <td width="50%"><img src="./docs/assets/readme-gallery/macos-desktop-providers.png" alt="macOS 原生桌面端多机场实时测速与配额管理" /></td>
  </tr>
  <tr>
    <td align="center"><sub><strong>OpenWrt 原生 LuCI</strong> · 网关本地双主干态势与三态运行模式</sub></td>
    <td align="center"><sub><strong>macOS 原生桌面端</strong> · 同源多机场测速、配额进度与资源检查</sub></td>
  </tr>
</table>

<table>
  <tr>
    <td width="33%" valign="top">
      <strong>双主干与 1:1 业务选优</strong><br/>
      围绕「固定直连」与「海外加速」两大主干组织网络，Gemini、OpenAI、Claude、Disney+、Netflix 等特殊规则按需 1:1 剥离独立选优，关闭即自动折叠回海外加速。
    </td>
    <td width="33%" valign="top">
      <strong>单二进制自治与无中断热重载</strong><br/>
      静态编译 Go 控制面 <code>netfleetd</code> 驱动并发令牌桶测速、隔离批探针与 <code>PUT /configs?force=true</code> 原地热重载；Mihomo 专注纯数据面转发，断云不掉网。
    </td>
    <td width="33%" valign="top">
      <strong>UniFi 风格多站点云端纳管</strong><br/>
      设备主动 HTTPS 出站穿透严格 NAT，支持多租户隔离、统一策略下发、加密订阅按站勾选、存量订阅一键收编，以及远程切模式 15 秒防失联自动回滚。
    </td>
  </tr>
</table>

## 产品概览

NetFleet 将多机场订阅管理、业务级资格分流、并发测速选优、DNS 与透明代理、安全恢复以及跨站点云端运维整合到同一套声明式模型中：

- **统一控制引擎，三端一致体验**：OpenWrt 路由器、macOS 桌面端与多站点同步共用 `core/` 下的 `netfleetd` 控制面与强类型 **Control API v1**（`/v1/*`），彻底移除运行时 `yq`、Node.js 或多插件微内核依赖。
- **按业务可用性而非节点名字选路**：规则只绑定稳定服务能力，机场主备与节点作为可替换资源参与实时测速；地区切换设置防抖门槛，避免细小延迟波动引发频繁跳线。
- **开箱即用，兼容演进**：OpenWrt 原生模式可直接接管 Mihomo（无需预装运行 Nikki）；已有稳定 Nikki 环境也可平滑接入多机场选优，或经预检事务一键迁移至原生后端。

## 核心设计亮点

### 1. 双主干架构、1:1 扁平路由与隔离业务探针

NetFleet 将全网流量收敛为直观的三大分组，编译时对每个已启用出口生成 1:1 扁平策略组与路由单元，不套多层冗余包装组：

- **主干 1 · 固定直连（DIRECT）**：国内域名/IP、Apple / Microsoft / 主机游戏下载生态默认直连不耗配额；开启 `tailscale_bypass` 时同步将直连 CIDR、`UDP 3478`、Tailscale Peer Relay `UDP 40000` 与 WireGuard `UDP 41641` 写入内核级路由与 nftables 旁路。
- **主干 2 · 海外加速（默认总兜底）**：承接 Google、GitHub、YouTube 等常规海外访问，并作为所有特殊规则分组候选耗尽时的自动回退底座（`特殊出口 → 海外加速 → 直连`）。
- **按需剥离 · 特殊规则子集**：支持独立开关 `gemini`、`openai`（含 Copilot 与 Apple Intelligence）、`claude`、`gmail`、`disney`、`netflix`；内置 HTTP 状态/正文断言、TLS 握手校验、原生 SSH 横幅探针与三步 Disney+ / Netflix 地区解锁探针，通过独立回环槽位按 `(provider, node)` 合批并发核验，关闭分组时对应探针自动休眠。

### 2. `netfleetd` 控制面与跨平台形态分工

`netfleetd` 收敛为六个单职责 Go 包（`policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`api`），扩展面严格限定为三类纯数据/静态叶子资源（`probes.v1`、`base-v2`/MRS 分流规则集、Zashboard 实时连接面板，详见[模块与叶子扩展](docs/architecture/extensions.md)）：

| 组成表面 | 核心职责 | 交付与运行方式 |
| --- | --- | --- |
| **`netfleetd` 本地控制面** | 策略校验、1:1 编译、令牌桶并发测速、批探针、原子调谐、自治自更新与站点同步 | OpenWrt 静态二进制包 `opl-netfleet` / macOS `.app` 内置同源核心 |
| **极薄平台网关适配层** | OpenWrt TProxy/DNS 与 LAN throw 路由（复用固定版本 Nikki GPLv3 `hijack.ut`/`mixin.uc`）、薄 `rpcd`、macOS 系统代理/TUN | 各端原生系统原语，不复制选路或编译逻辑 |
| **本地管理界面与面板** | OpenWrt 版本化原生 LuCI 前端、macOS React 桌面客户端、随包 Zashboard 实时连接观察面板 | 消费本机 Control API v1 与核心控制器 |
| **`opl-netfleet-cloud` 云管** | 多站点在线/RTT/吞吐监视、租户级统一策略（Fleet Policy）、AES-256-GCM 加密订阅池与远程指令队列 | 无状态容器镜像（支持 `SQLite` 自托管与 `Firestore` 无服务器托管） |

### 3. 本地 Fail-Open 自治与两种 OpenWrt 后端接入

网关本地运行与恢复不依赖浏览器常开或云端在线。配置先校验编译、再无中断热重载并回读运行态；退出增强或故障恢复优先切回独立的 `Recovery Profile`，主动切至 OpenWrt 原生直连则彻底清理接管规则（详见[运行模式与恢复](docs/architecture/runtime-and-recovery.md#用户运行模式)）。

| 接入方式 | 适用场景 | 管理分工 |
| --- | --- | --- |
| **NetFleet + Mihomo（原生推荐）** | 全新安装，或希望由 NetFleet 一站式托管 | NetFleet 统一管理订阅、配置、核心进程、DNS、TProxy 与备份恢复，无需运行 Nikki |
| **Nikki + Mihomo（兼容接入）** | 已有稳定 Nikki 环境，叠加多机场选优与恢复 | Nikki 保留底层数据面管理，NetFleet 提供策略编译、并发选优与恢复事务；后续可一键迁移至原生后端 |

## 快速开始

### 1. OpenWrt 路由器接入与升级

在 OpenWrt 25.12+（`apk`，默认签名源覆盖 ARM64 `aarch64_generic` 与 `aarch64_cortex-a53`；其他架构参见[软件包合同](docs/architecture/packaging.md)）执行一键安装脚本，写入验签公钥与软件源并安装 `opl-netfleet`、`luci-app-netfleet`（按需自动补齐 `mihomo-meta`）：

```sh
uclient-fetch -q -O /tmp/install-netfleet.sh https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download/install-netfleet.sh && sh /tmp/install-netfleet.sh
```

安装过程不会自动改写现有网络或接管流量。完成后打开 LuCI **服务 → OPL NetFleet**：

1. 空白设备选择「首次接入 Mihomo」并添加订阅（已有 Nikki 环境直接进入自动发现）；
2. 预览识别出的机场、地区与推荐出口配置；
3. 确认接管后由设备在本地完成编译、启动与保护探针回读。

日常组件检查、自治更新策略（`notify_only` / `auto_patch` / `manual`）与回滚可在 LuCI **系统与更新** 页或 `/usr/bin/netfleetd upgrade` 完成；固件跨版本升级支持原生 Attended Sysupgrade 保留第三方源与配置，详见[OpenWrt 平台实现](docs/platform/openwrt.md)与[设备独立管理](docs/architecture/management.md)。

### 2. macOS 原生桌面端

macOS 客户端复用同一 `netfleetd` 控制面与前端业务语义，提供原生 AppKit 窗口、菜单栏快捷控制、Sparkle 应用签名自更新、独立 Zashboard 观察窗口，以及支持显式端口、系统代理与特权 TUN 三种流量接入方式（可选配 [OPL NetFleet Connector](integrations/opl-netfleet-connector/README.md) 接入 OPL Mini App）。本机构建、签名公证与 DMG 验收流程见[macOS 开发指南](docs/development/macos.md)与[双平台交付](docs/development/delivery.md)。

### 3. NetFleet Cloud 多站点同步与自托管

已安装 NetFleet 的路由器默认内置 `site-sync` 能力（未配对前保持静默，零外联）：

- **路由器一键配对**：在 LuCI **系统与更新 → 云端多站点同步** 或命令行执行 `/usr/bin/netfleetd cloud enroll`，输入账号凭证即可自动发现控制面地址并换取单站独立 43 位设备令牌（密码用后即焚、绝不落盘）；若本地已有订阅，可在云端控制台一键加密收编入库。
- **Docker 自托管云管服务端**：公开仓库 `cloud/` 提供完整的无状态多租户容器源码，单机挂载 SQLite 卷与 32 字节密钥即可自托管运行（架构与安全边界见[多站点云端控制面](docs/architecture/cloud.md)与[跨站点接口契约](docs/architecture/interfaces.md#跨站点控制面)）：

```bash
docker build -t opl-netfleet-cloud ./cloud
docker run -d --name netfleet-cloud -p 8788:8788 \
  -v netfleet-cloud-data:/data \
  -v /path/to/secrets:/run/secrets:ro \
  -e OPL_NETFLEET_CLOUD_SQLITE_FILE=/data/store.sqlite \
  -e OPL_NETFLEET_CLOUD_MASTER_KEY_FILE=/run/secrets/master.key \
  -e OPL_NETFLEET_CLOUD_SESSION_KEY_FILE=/run/secrets/session.key \
  opl-netfleet-cloud
```

### 4. 多设备声明式部署与交付 Skill

除使用 NetFleet Cloud 同步租户级统一策略外，需要在多台 Nikki 设备间离线精确复现四文件 deployment bundle 时，可使用声明式部署入口（推广流程见[部署操作](docs/operations/deployment.md)与[Canary 推广与复原](docs/operations/canary-promotion.md)）：

```bash
scripts/deploy-openwrt.sh <ssh-target> --ref <release-or-commit> \
  --packages /private/path/netfleet-packages \
  --instance /private/path/deployment-bundle
```

仓库同时维护 [netfleet-delivery](skills/netfleet-delivery/SKILL.md) 技能包，可通过原生 Skill 安装器从 `skills/netfleet-delivery` 安装以辅助版本预检与交付核验。

## 开发与验证

```bash
# Go 控制面契约与并发竞态测试
(cd core && go test -race ./...)

# 快速全栈门禁（Go + React UI + Cloud + Python 布局与脚本校验）
scripts/check-fast.sh

# 完整模拟设备与部署验证矩阵
scripts/check-full.sh
```

单独构建与测试桌面端前端（`ui/`）或云管控制面（`cloud/`）：

```bash
(cd ui && bun install --frozen-lockfile && bun run test && bun run build)
(cd cloud && npm test && npm run build)
```

## 文档导航

- [文档总索引](docs/README.md) · [产品设计白皮书](docs/product/whitepaper.md) · [能力与平台归属](docs/product/capabilities.md)
- [架构总览](docs/architecture/overview.md) · [领域模型](docs/architecture/domain-model.md) · [选路与探针](docs/architecture/selection.md) · [运行与恢复](docs/architecture/runtime-and-recovery.md)
- [公开接口与跨站点契约](docs/architecture/interfaces.md) · [多站点云端与同步边界](docs/architecture/cloud.md) · [模块与叶子扩展](docs/architecture/extensions.md)
- [OpenWrt 平台实现](docs/platform/openwrt.md) · [macOS 平台实现](docs/platform/macos.md) · [UI 视觉设计合同](docs/design/ui.md)
- [架构决策记录（ADR）](docs/decisions/README.md) · [开发与设备操作规则](AGENTS.md)

## 许可证

OPL NetFleet 默认采用 [Apache License 2.0](./LICENSE)，另有明确许可声明的文件除外。LuCI 等文件保留其 MIT 声明。包含 Nikki 派生模块的组合分发仍须遵循 [GNU GPL 3.0](openwrt/files/usr/share/opl-netfleet/nikki/LICENSE)；复用的 Nikki 模块保留其 GPL-3.0 许可证、版权、固定上游版本和[修改说明](openwrt/files/usr/share/opl-netfleet/nikki/NOTICE)，第三方原始声明不因组合分发而移除。

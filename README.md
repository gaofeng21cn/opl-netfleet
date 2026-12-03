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

<p align="center"><strong>统一 Go 控制面驱动的 OpenWrt 与 macOS 代理网络管理平台</strong></p>
<p align="center">单二进制 netfleetd · 并发节点测速与隔离批探针 · 无中断热重载 · 独立安全退出</p>

<p align="center">
  <a href="https://github.com/gaofeng21cn/opl-netfleet/actions"><img src="https://img.shields.io/github/actions/workflow/status/gaofeng21cn/opl-netfleet/netfleet-check.yml?label=checks" alt="Checks" /></a>
  <a href="https://github.com/gaofeng21cn/opl-netfleet/releases/latest"><img src="https://img.shields.io/github/v/release/gaofeng21cn/opl-netfleet" alt="最新版本" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="Apache-2.0 许可证" /></a>
</p>

NetFleet 将订阅管理、业务分流、并发测速选优、DNS、透明代理和运行维护整合到同一套声明式策略与控制面。原生模式直接管理 Mihomo，可在没有运行 Nikki 的 OpenWrt 设备上完成首次接入；已有 Nikki 用户也可以沿用现有环境，或通过迁移入口转到 NetFleet 原生后端。

它围绕“服务目录 → 出口策略 → 去重路由单元 → 共享节点池与批探针”四层收敛模型组织网络：以常驻 Go 守护进程 `netfleetd` 作为跨平台唯一控制面与 Control API v1 提供方，让 Mihomo 专注做纯数据面转发，单台设备配置、macOS 桌面端和多设备声明式部署共用同一套核心逻辑。

## 你会得到什么

- **独立完成代理管理。** 原生模式覆盖订阅、配置文件、DNS、透明代理、核心维护和备份恢复。
- **统一组织多个机场。** 查看地区、节点、延迟与用量，设置主用和备用，让局部线路故障有替代路径。
- **按业务自动选择出口。** 常规外网与有地区要求的服务（如 Gemini、OpenAI、Disney+、Netflix、Gmail）各自使用独立路由单元与隔离批探针，三层回退至海外加速后再直连降级。
- **极简可维护底座。** 核心收敛为单一静态编译 Go 二进制 `netfleetd`（OpenWrt 与 macOS 共享）+ 三类纯数据叶子扩展（`probes.v1`、`base-v2`/MRS、Zashboard 面板），彻底取消多插件微内核与运行时 `yq`/Node.js 依赖。
- **明确切换网络运行模式。** 在 OpenWrt 原生直连、Mihomo 原生代理和 NetFleet 增强代理间切换，分别控制核心、网络接管与增强调度；实际行为见[运行模式](docs/architecture/runtime-and-recovery.md#用户运行模式)。
- **复现多设备配置。** Fleet 入口按明确版本部署，在设备端校验、编译并回读结果。

## 两种接入方式

| 方式 | 适用场景 | 管理分工 |
| --- | --- | --- |
| **NetFleet + Mihomo（原生）** | 从零配置，或希望由 NetFleet 统一管理 | NetFleet 管理订阅、配置、核心服务、DNS 和透明代理，无需运行 Nikki 服务 |
| **Nikki + Mihomo** | 已有稳定 Nikki 环境，希望加入多机场选优与恢复 | Nikki 保留订阅和数据面管理，NetFleet 提供共享策略、选优与恢复事务 |

两种后端明确选择、互斥运行，迁移有独立预检和失败恢复。原生后端复用固定版本 Nikki 的配置投影与 nft 模板，保留上游来源与许可证；当前网络接入采用 TProxy。

## 设计亮点

### 声明式策略与分层选路

NetFleet 把“访问需求”和“具体节点”分开管理。规则只需要选择稳定的能力，例如常规网络或具有地区要求的服务；机场和节点则作为可替换资源参与实时选择。这样一来，新增机场、节点改名或局部故障都不会迫使用户重写整套规则。

自动选择分为三层：

1. **地区**决定网络距离、内容可用性和连接体验；
2. **机场**代表相对独立的线路和额度，用于隔离故障；
3. **节点**由 Mihomo URLTest 在同一地区内完成快速切换。

每一轮都使用最新测量结果，并设置切换门槛，避免线路在细小延迟波动中来回跳动。历史数据用于帮助用户理解运行情况，当前选择始终以当轮可用性和实时测量为准。

### 统一 Go 控制面与纯数据面设计

`netfleetd`（源码位于 `core/`）替代了历史 UCode 微内核与多运行时脚手架，将内部职责收敛为六个单一边界的 Go 包（`policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`api`），对外提供强类型 Control API v1（`/v1/*`）：

- **并发节点采样与独立槽位批探针**：`prober` 对非耗尽订阅执行令牌桶限流并发单节点 `GET /proxies/{name}/delay` 并实时写入内存节点池（支持 `Early Commit`），同时通过固定 `K` 个（默认 2 个）独立回环槽位并发执行按 `(provider, node)` 合批的业务资格探针。
- **原子热重载与四级故障隔离**：策略或订阅变更经 `reconciler` 在内存中编译并通过 `PUT /configs?force=true` 热重载，紧接从内存健康表原地恢复各路由单元选择，全程不撤销 TProxy/TUN 接管。
- **三类纯数据叶子扩展**：扩展面收敛为 `probes.v1` 探针声明、`base-v2`/MRS 分流规则集以及 LuCI/Zashboard 观测静态资源，详见[模块与叶子扩展](docs/architecture/extensions.md)。

| 组件层级 | 核心职责 | 交付与运行方式 |
| --- | --- | --- |
| **`netfleetd` 控制面** | 模型校验、去重编译、限流测速、批探针、调度、调谐与 Control API v1 | OpenWrt 静态二进制包 `opl-netfleet` / macOS `.app` 内置同源核心 |
| **极薄平台适配层** | OpenWrt TProxy/DNS（复用 Nikki GPLv3 `hijack.ut`/`mixin.uc`）、薄 `rpcd`、macOS 系统代理/TUN helper | 各端原生系统接口，不复制选择或编译算法 |
| **产品 UI 与 Zashboard** | OpenWrt 版本化 LuCI 前端、macOS React 桌面端、Zashboard 实时连接观测面板 | 通过 Control API v1 / 核心控制器交互 |

### 设备本地运行，恢复优先

`netfleetd` 在 OpenWrt 本地常驻运行，Mihomo 专注规则匹配、节点连接与主干原生容灾，LuCI 通过薄 `rpcd` 代理展示状态并提交受限操作。运行和恢复不依赖浏览器持续打开，也不要求云端控制器、Node.js 或 `yq`。

配置先校验、生成候选，再显式启用或无中断热重载，并检查真实运行结果。退出增强或故障恢复时优先切回可独立运行的 Recovery Profile；主动选择 OpenWrt 原生直连则直接清理自身网络接管、停止代理。完整设计理念见[产品白皮书](docs/product/whitepaper.md)，当前实现与运行行为见[架构总览](docs/architecture/overview.md)。

NetFleet OpenWrt 安装包随 `netfleetd` 主二进制按 CPU 架构封装；当前签名 Feed 默认覆盖 ARM64 `aarch64_generic`（与官方 `mihomo-meta` 匹配）。其他架构可经同源 `CGO_ENABLED=0` Go 交叉编译并配合兼容核心部署，具体边界以所选 Release 和[软件包合同](docs/architecture/packaging.md)为准。

## 安装

macOS 本机 MVP 的构建、使用和验证见[macOS 开发指南](docs/development/macos.md)。
它复用 NetFleet 核心业务与 React 界面组件，提供原生桌面窗口、菜单和快捷键；系统代理与 TUN 需要本机管理员授权。
可选 [OPL NetFleet Connector](integrations/opl-netfleet-connector/README.md) 向 OPL Mini App 提供本机摘要和打开入口；专业 App 独立安装与运行。
提供本地 `.app` 和需 Developer ID 签名、公证及 VM 验收的 DMG 构建入口；
下述软件源安装命令仅适用于 OpenWrt。
两端共享检查、独立交付；版本与源码身份、候选构建及发布入口见[双平台交付](docs/development/delivery.md)。

### 准备工作

开始前，目标设备需要：

- 可用的 OpenWrt 软件包管理器；
- Mihomo 及该发布包要求的 OpenWrt 依赖；
- 原生接入：包含原生后端支持的包、可用上游 DNS 和一个有效机场订阅；接入前不得有其他代理核心占用网络；
- Nikki 接入：已正常运行的 Nikki、一份可独立使用的原生配置，以及至少一个有效订阅缓存。

在 OpenWrt 25.12+（`apk`）上，用统一安装入口写入可信验签公钥与软件源，并安装 `opl-netfleet`、`luci-app-netfleet`（空白架构按需自动补齐 `mihomo-meta`）：

```sh
uclient-fetch -q -O /tmp/install-netfleet.sh https://github.com/gaofeng21cn/opl-netfleet/releases/latest/download/install-netfleet.sh && sh /tmp/install-netfleet.sh
```


该命令只安装 APK 公钥、软件源和程序文件，不写入 policy、订阅或 Nikki mixin，也不自动接管网络。

安装完成后，打开 LuCI 的“服务 -> NetFleet”。空白设备先选择“首次接入 Mihomo”，明确确认下载订阅及网络接管；使用已运行 Nikki 时直接进入发现。随后进入共享首次设置：

1. 发现当前原生 Profile、机场缓存、地区和 `MATCH` 主入口组；
2. 检查当前环境并展示推荐配置；
3. 在用户确认后生成策略、编译配置并启动 NetFleet；
4. 回读运行状态和保护探针结果。

整个过程由设备本地完成。订阅 URL 和令牌保存在所选后端的私有配置中，不进入 policy 或公开状态。接管后可维护机场角色、地区映射、出口能力、业务绑定、域名与网段规则、自动周期和保护探针。原生订阅地址由独立“管理订阅”入口保存；修改来源不会自动停网，更新成功前继续使用上次可用缓存。

已有 Nikki 设备需要切换后端时，在“配置 -> 基础接入”选择“迁移到 NetFleet 原生后端”。迁移前检查真实资源和业务；成功后只运行原生后端，失败恢复旧后端，不长期双写。后端迁移与普通软件升级不是同一操作。

## 升级

OpenWrt 固件更新使用 LuCI“系统 → Attended Sysupgrade”的原生流程。APK 设备的 NetFleet
扩展沿用同一页面补齐第三方 Feed，并由设备下载、校验和安装镜像，保留配置、订阅缓存、
独立核心资源及服务开关。安装需明确确认，设备随后重启；不依赖操作电脑或虚拟化宿主。
适用条件、第三方包信任和恢复边界见[OpenWrt 平台实现](docs/platform/openwrt.md#原生固件更新)。

LuCI 的“插件与更新”页显示组件安装版本、Mihomo 运行版本及关键依赖，可手动检查软件源。日常软件包升级由 `scripts/install-netfleet.sh` 或 `apk upgrade` 执行，保留已有策略、订阅缓存与系统服务启停意图，升级后轮询确认 `/usr/bin/netfleetd` 控制面就绪后再提交。三类纯数据叶子扩展（`probes.v1`、`base-v2`/MRS、Zashboard 静态资源）在校验摘要后生效，无需重启数据面或重新接管网络。

升级后在组件页和状态页检查版本及运行结果；具体交付与升级境界见[OpenWrt 平台实现](docs/platform/openwrt.md#设备端组件维护)与[打包合同](docs/architecture/packaging.md)。

## 日常使用

### 配置与维护

“配置 -> 网络接入”管理原生后端的 DNS、代理范围、设备规则、监听和认证，应用前校验，失败恢复原配置；不修改 OpenWrt 的 WAN/LAN 地址或默认路由。业务流量的域名与网段分流在“业务规则”中配置。

“配置 -> 配置文件与备份”用于导入、下载和编辑本地配置，以及导出或恢复 NetFleet 备份。使用中的文件不能直接覆盖或删除。备份包含订阅地址、服务组合、实例配置和插件私有持久数据；恢复前检查所需插件与接口兼容性，插件程序仍由签名包安装。备份含私有数据，不是系统固件备份，应妥善保管。

“诊断”提供核心重启、重载及按需读取的启动日志；即使 Mihomo 控制接口不可用，仍可排查启动错误。管理范围与恢复规则见[设备独立管理](docs/architecture/management.md)。

### 自动选优

启用后，NetFleet 会按设定周期刷新订阅并运行一轮有界健康检查。根能力先选择地区；有额外地区要求的能力会在允许时跟随该地区，否则选择自己的最快合格地区。地区内的具体节点继续由 Mihomo URLTest 维护。

切换顺序固定为：

```text
当前优选 -> 其他主用机场 -> 备用机场 -> DIRECT
```

这套顺序把日常性能和故障恢复放在同一条可见路径中。用户可以从 LuCI 看到当前能力、地区、机场、节点、选择原因和回退状态。

### 模式切换与恢复

选择 Mihomo 原生代理会退出增强调度、保留原生代理；选择 OpenWrt 原生直连则停止代理并撤销网络接管。切换后回读实际运行状态，业务是否可达仍以真实探针为准，不把模式切换成功当成网络恢复。模式定义与恢复规则统一见[运行模式](docs/architecture/runtime-and-recovery.md#用户运行模式)。

## 面向多设备部署

个人使用可以直接通过 LuCI 完成首次设置。日常软件更新使用“插件与更新”，原生接入和 Nikki 迁移使用各自设备端入口。需要在多台设备上精确复现 **Nikki 环境**时，可使用 Fleet 声明式部署入口：

```bash
scripts/deploy-openwrt.sh <ssh-target> --ref <release-or-commit> \
  --packages /private/path/netfleet-packages \
  --instance /private/path/deployment-bundle
```

deployment bundle 由私有 OPL Instance 生成，包含策略、订阅引用、后端 mixin 和平台声明。默认部署会完成安装、编译和 staged 回读；增加 `--activate` 后，部署器会先确认同一源码已经通过 OpenWrt QEMU qualification，再启用并回读目标设备。该四文件投影用于 Nikki 环境；原生设备更新不应用 Nikki bundle 或启动 Nikki。各入口的适用状态见[部署操作](docs/operations/deployment.md#按设备当前状态选择入口)。

多设备推广建议先在可本地恢复的 canary 完成一次“编译、启用、回读、关闭”全流程，再把同一发布包和配置推广到其他设备。完整步骤见[Canary 推广与复原](docs/operations/canary-promotion.md)。


### Codex 交付入口

[netfleet-delivery](skills/netfleet-delivery/SKILL.md) 由本仓维护，引用当前交付与验证文档。安装到 Codex 时使用原生 Skill 安装器，从本仓的 `skills/netfleet-delivery` 路径安装；更新先保留本地修改，再从所选源码版本重新安装。Skill 安装不执行设备更新。

## 开发

运行离线契约与拓扑自检：

```bash
(cd core && go test -race ./...)
```

快速跨栈检查（Go + UI + Cloud + Python）：

```bash
scripts/check-fast.sh
```

完整部署与扩展验证矩阵：

```bash
scripts/check-full.sh
```

设备端 LuCI 资源由 `openwrt/luci-app-netfleet` 随包构建；macOS 桌面端 UI 位于 `ui/`，通过 `bun run test` 与 `bun run build` 验证与构建桌面产物：

```bash
cd ui
bun install --frozen-lockfile
bun run test
bun run build
```

## 文档

- [文档索引](docs/README.md)
- [架构总览](docs/architecture/overview.md)
- [设备独立管理](docs/architecture/management.md)
- [模块与叶子扩展](docs/architecture/extensions.md)
- [macOS 开发](docs/development/macos.md)
- [UI 设计](docs/design/ui.md)
- [能力与平台归属](docs/product/capabilities.md)
- [平台实现层](docs/platform/README.md)
- [OpenWrt 平台实现](docs/platform/openwrt.md)：宿主、网关、管理与包更新机制。
- [macOS 平台实现](docs/platform/macos.md)
- [产品白皮书](docs/product/whitepaper.md)
- [开发与设备操作规则](AGENTS.md)

## 许可证

OPL NetFleet 默认采用 [Apache License 2.0](./LICENSE)，另有明确许可声明的文件除外。LuCI 等文件保留其 MIT 声明。包含 Nikki 派生模块的组合分发仍须遵循 [GNU GPL 3.0](openwrt/files/usr/share/opl-netfleet/nikki/LICENSE)。原有 NetFleet 文件的 Apache-2.0 声明继续保留，许可正文见 [Apache-2.0](./LICENSE)；复用的 Nikki 模块保留其 GPL-3.0 许可证、版权、固定上游版本和[修改说明](openwrt/files/usr/share/opl-netfleet/nikki/NOTICE)。第三方原始声明不因组合分发而移除。

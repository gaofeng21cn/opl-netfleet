# 模块与叶子扩展

NetFleet 核心控制面已收敛为单一静态编译 Go 常驻进程 `netfleetd`（包含 `policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`directcdn`、`rulebundle`、`sitesync`、`api` 等内部包），不再运行可编程微内核或第三方外部进程插件体系。

所有外部可热更与可配置扩展面严格收敛为**纯声明式数据与静态资源叶子扩展**，不执行任何外部扩展代码。

## 纯声明式叶子扩展与签名规则包

| 扩展类型 | 载体与校验格式 | 唯一职责 | 生效方式 |
| --- | --- | --- | --- |
| **业务资格探针包** | JSON（`probes.v1` / `core/contracts/probes-v1.schema.json`，路径 `etc/opl-netfleet/probes.v1.json`） | 声明各服务的 HTTP/TLS/SSH/流媒体地区实测端点与断言判据 | 保存或包更新校验通过后，由 `netfleetd` 即时重新装载，不触发核心重启 |
| **服务目录与分流规则集** | `base-v2.json` 服务目录与 `rulesets.lock.json` 锁定 MRS / CN CIDR 数据 | 定义内置通用业务卡片归属、首条命中规则顺序及锁定的上游 `.mrs` 规则二进制块 | 校验完整大小与 SHA-256 后原子切换并由 `reconciler` 热重载 |
| **直连下载 CDN 优选声明** | JSON（`direct-cdn.v1` / `core/contracts/direct-cdn-v1.schema.json`，路径 `etc/opl-netfleet/direct-cdn.v1.json`） | 声明本地 VIP `198.19.254.254` 无状态 HTTP `302` 降级映射与直连 CDN 候选池/WAN 探测参数 | 校验通过后更新内存态响应器与探测池，经 Mihomo `hosts` / DNS 规则热重载 |
| **签名规则包（合集分发）** | JSON + Ed25519 `usign`（`rule-bundle.v1` / `core/contracts/rule-bundle-v1.schema.json`） | 将 `base-v2`、`rulesets.lock`、`probes.v1` 与 `direct-cdn.v1` 组合为单一可验签热更单元（支持 `rule_bundle_pin` 锁版本） | 校验 `usign` 签名、`min_netfleet_version` 与各载荷 SHA-256 后原子激活，失败保留内置或既有生效版本 |
| **观测与交互静态资源** | OpenWrt 版本化 LuCI JS/CSS 模块及随包/独立更新的 Zashboard `dist/` 静态面板资产 | 提供只读观测页与专业诊断控制台静态页面，不拥有策略或订阅 | 校验与部署通过后原子刷新资源，无需重启 Mihomo 数据面 |

## 分工边界

| 层次 | 责任 |
| --- | --- |
| `netfleetd` 控制面 | 通用业务卡片与配置校验、1:1 扁平策略编译、限流单节点测速、K 槽位隔离批探针、直连下载 CDN 优选、签名规则包校验装载、调谐器热重载与旧连接清理、故障恢复、Control API v1（`/v1/*`） |
| 极薄平台适配层 | OpenWrt 的 `procd` / UCI / `rpcd` / fwmark 旁路 / 守护进程 HA 自愈 / Nikki GPLv3 `mixin.uc` 与 `hijack.ut` 网关模板；macOS AppKit 窗口 / 菜单 / Sparkle 2 / `netfleet-network-helper` |
| 纯数据叶子扩展 | 声明式探针判据、服务目录与锁定 MRS、直连 CDN 优选声明、Ed25519 签名规则包与静态观测面板资源 |
| 组件与状态投影 | 投影 `netfleetd` 构建身份、Mihomo 运行版本、生效 `rule_bundle` 版本/来源、`direct_cdn` 池状态与 Zashboard 资源版本 |

所有状态与写操作统一经过 `netfleetd` 的全局写队列与 Control API v1；不存在插件目录热脚本执行、插件互调图或通用插件市场。Nikki 与原生 Mihomo 继续是明确选择、互斥运行的后端。

## 组件投影与 Dashboard

组件与诊断入口投影实际运行的控制面二进制版本、Mihomo 核心版本、当前生效签名规则包（或内置基线）身份、直连 CDN 优选池状态以及独立安装的 Zashboard 静态资源身份。Dashboard 资源仍通过所选后端的 controller 地址与认证打开独立页面，可单独更新前端静态资源，不拥有持久策略或订阅凭据；其管理契约与[设备独立管理](management.md)保持一致。

若未来确有必要重新引入可编程第三方扩展，必须明确给出真实 caller 并重新评估进程隔离、签名与安全边界（见 [ADR 0008](../decisions/0008-core-consolidation-and-leaf-plugins.md) 重审条件）。

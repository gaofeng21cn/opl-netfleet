# OPL NetFleet 当前架构

本文是 NetFleet 当前架构的入口，面向需要理解产品边界、运行链和修改影响的维护者。
具体合同分别由本目录中的主题文档负责；本文只保留跨主题不变量和导航，不复制细节。

设计动机和长期目标见[设计白皮书](../product/whitepaper.md)。尚未成为当前能力的方案见
[`proposals/`](../proposals/README.md)，它们不能改变本文和当前实现定义的行为。

## 当前产品边界

NetFleet 是跨平台的代理资源与业务出口管理产品，按“**固定直连 / 海外加速双主干 + 通用业务卡片（临时 TTL 接管 / 常驻独立选路）**”与「服务目录与规则 → 出口分组 → 1:1 扁平路由单元 → 共享节点池与批探针」收敛模型组织机场、地区、出口、直连下载 CDN 优选与服务资格，以统一的静态编译 Go 常驻控制面 `netfleetd` 承担订阅语义、策略编译、并发节点测速、批探针、直连 CDN 探测响应、签名规则包校验、原子调谐、状态证据与安全恢复；Mihomo 退化为纯哑数据面，只负责规则匹配、订阅级节点加载与实际连接转发。NetFleet 不维护第二个转发核心。

`core/` 目录下的 `netfleetd` 控制面拆分为职责清晰的内部 Go 包（`policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`directcdn`、`rulebundle`、`sitesync`、`api`），并通过 Control API v1（`/v1/*`）向 OpenWrt LuCI、macOS App 与跨站点云端客户端提供强类型契约。OpenWrt 与 macOS 复用同一套 Go 核心与前端业务语义，各自经极薄平台适配层承载系统存储、进程监督与网络接管（OpenWrt 侧继续通过进程边界复用上游 Nikki `hijack.ut`/`mixin.uc`）。当前平台支持范围归[能力表](../product/capabilities.md)，系统机制与专属交互归[平台实现](../platform/README.md)。代码所在目录不授予业务所有权，界面或平台适配器不能另写编译、排序与策略合并规则。

UI 统一业务词汇、页面职责和交互语义，具体渲染按平台实现。状态由 `netfleetd` 统一投影，界面只提交受限操作，不解释节点、重做规则匹配或持有第二份可写策略。扩展面严格收敛为纯声明式数据与静态叶子扩展（业务资格探针包 `probes.v1`、服务目录与规则集 `base-v2`/MRS、直连下载 CDN 声明 `direct-cdn.v1`、组合签名规则包 `rule-bundle.v1` 以及独立前端与 Zashboard 观测面板），各端按真实平台支持范围呈现。

## 当前纵向链

各平台通过常驻 `netfleetd` 控制面（单写入锁 + 内存态健康缓存）执行控制闭环。对外统一通过 Control API v1（Unix Socket `/v1/*`）及 CLI 动作入口（如 `netfleetd check`、`netfleetd action`）路由到 `status`、`events`、`probe`、`service-probe`、`validate`、`compile`、`enable`、`disable`、`select`、`refresh` 与恢复/云同步事务；`refresh` 与策略变更复用同一调谐写队列，通过 `PUT /configs?force=true` 热重载并原地恢复选路，不撤销网络接管。管理与接口动作由[接口合同](interfaces.md)统一列出。

```text
target-local policy + PolicySource (base-v2 / MRS) + probes.v1 + subscription caches
    -> netfleetd policy & compiler
    -> staged Profile + manifest
    -> reconciler hot-reload / enable (PUT /configs?force=true + restore)
    -> Mihomo pure-dumb dataplane state

RecoveryProfileRef
    -> rollback / disable / recover
    -> selected backend Profile switch/restart
    -> selected backend cleanup / network passthrough
```

`validate` 可以只读校验显式 policy 路径；`netfleetd check` 支持离线预检策略与扩展契约；运行动作只读取 canonical target-local policy。
`compile` 只生成 staged，不改变数据面。首次启用、显式自动选优、热重载选路恢复与调度到期轮次复用同一个 `prober`/`reconciler` 流水线。传输适配器、宿主及业务界面只通过 Control API v1 投影 owner 状态并转发有限操作，不拥有候选资格、排序、探测、回滚或配置事实。

## 跨主题硬下限

1. 安装、发现、校验和编译不隐式改变数据面；接入、迁移和启用由明确操作触发。
2. 启用前确认平台上游就绪，失败保持原 Profile；具体网络证据归平台实现。
3. 基础联网与安全退出可以解除对失败增强层的依赖。
4. 退出增强优先恢复独立 Recovery Profile；原生 runtime 仍失败才清理接管进入直通。
5. 每项状态、核心和网络资源只有一个 owner；只清理自身持有的对象。
6. UI、缓存和生成投影不能反向成为配置或运行事实源。
7. 设备不可逆操作边界见[AGENTS.md](../../AGENTS.md)，软件恢复不能扩张为物理恢复授权。
8. 源码、平台构建、安装与实际网络分别验证，不相互替代。

## 文档地图

| 当前主题 | 唯一 owner | 主要内容 |
| --- | --- | --- |
| 产品对象和 owner | [domain-model.md](domain-model.md) | Policy Source（`base-v2`）、Recovery Profile、provider、三大业务分组、1:1 出口与路由单元、6 个 Go 核心包与依赖方向 |
| 测量和选择 | [selection.md](selection.md) | 限流单节点 `/delay` 采样、`EffectiveDelayMS` 内存稳定表、同区穷尽 6 桶选路、`K` 槽位批探针与零发包日志降权 |
| 编译、激活和恢复 | [runtime-and-recovery.md](runtime-and-recovery.md) | 1:1 扁平组编译、无锁 `PUT /configs?force=true` 热重载、四级故障隔离与恢复顺序 |
| 状态呈现 | [ui-state.md](ui-state.md) | 固定直连/特殊规则/海外加速归属、1:1 真实路径与探针徽章、库存计数、回退至海外加速/直连降级态和展示顺序 |
| 显示证据 | [evidence.md](evidence.md) | 持久聚合、可比性和失效边界 |
| RPC 与 API 契约 | [interfaces.md](interfaces.md) | Control API v1（`/v1/*`）、公开动作、状态投影、浏览器边界与跨站点控制面契约 |
| 多站点云端与同步边界 | [cloud.md](cloud.md) | `opl-netfleet-cloud` 无状态容器、`Store` 抽象、`owner_actor_id` 多租户隔离、GCM 信封与 Fail-Open 自治铁律 |
| 模块与叶子扩展 | [extensions.md](extensions.md) | 3 类纯数据/静态叶子扩展边界（`probes.v1`、`base-v2`/MRS、Zashboard）及组件投影 |
| 独立设备管理 | [management.md](management.md) | 网络接入、配置维护、备份恢复和运行面资源 |
| 软件包与配置输入 | [packaging.md](packaging.md) | `direct-binary` `.apk`（`manifest.v3`）、private Instance 和 deployment bundle |
| UI 视觉设计 | [../design/ui.md](../design/ui.md) | 主题、布局、组件、性能和可访问性 |
| 部署事务 | [../operations/deployment.md](../operations/deployment.md) | Fleet 输入、资格和目标端安装回滚 |
| 开发验证 | [../development/validation.md](../development/validation.md) | Go 核心、UI/Cloud、VM 资格和发布验证入口 |
| 推广与复原 | [../operations/canary-promotion.md](../operations/canary-promotion.md) | canary 到 replica 的通用部署顺序和最短恢复路径 |

长期目标只由[设计白皮书](../product/whitepaper.md)说明。已经批准但尚未实现的技术方案由
[`proposals/`](../proposals/README.md)负责；形成长期约束的决策理由由
[`decisions/`](../decisions/README.md)负责。任务状态、百分比、负责人和逐次执行记录不进入
这些活文档。

## 修改入口

- 改叶子扩展边界或面板资源更新：先更新 [extensions.md](extensions.md)。
- 改产品对象、依赖方向或 Go 核心包责任：先更新 [domain-model.md](domain-model.md)。
- 改候选资格、测量口径、排序或切换语义：先更新 [selection.md](selection.md)。
- 改 compile、enable、热重载、disable、调度或恢复语义：先更新
  [runtime-and-recovery.md](runtime-and-recovery.md)。
- 改 Control API v1 字段、RPC 动作、跨站点接口或 UI 行为：先更新 [interfaces.md](interfaces.md)；改云端多租户隔离、持久化或密文信封边界另改 [cloud.md](cloud.md)；视觉规则另改
  [UI 设计合同](../design/ui.md)。
- 改交付与私有配置边界：先更新 [packaging.md](packaging.md)；包格式、系统接管和宿主机制改对应[平台文档](../platform/README.md)。
- 仅提出未来能力：写 proposal，不得先修改当前架构或让 UI 冒充已经实现。

所有主题修改都必须同时回读真实 caller、实现 owner 和受影响测试。退役接口前先证明
successor 已接管真实 caller；caller-zero 后在同一批次删除实现、配置、测试和文档，
不保留无真实需求的 alias、兼容字段或 fallback。

## 禁止重新引入

- 完整 NetFleet 流量分类目录，或按机场、地区、节点和基础组名称猜测行为；
- 为同一运行来源建立第二下载器、节点副本、排名库或第二事实投影；
- 多个后台循环、worker 身份链或与 activation owner 竞争的 mutation owner；
- 归一化黑盒综合评分、固定 Top-N 二次连测、入口 ICMP 代替出口 RTT，或把持久 `evidence.json` 历史平均值用于当前选择；
- 自动激活、后台 compile、健康期无触发的全地区扫描；
- 绕过正式 gateway 或所选后端 owner 的 DNS、nft、路由清理；
- 没有真实 caller 的 facade、公开 schema、兼容版本或 UI。

## 准入证据

每个新增机制必须回答：当前需求是什么，现有 owner 为什么不能完成，不增加会失败哪项验收，
最小真实路径如何证明。缺少其中任何一项时，该机制不进入 source。

平台交付分别取得安装身份、staged/active 身份、有效 Profile、实际运行路径、网络接入、
业务访问、恢复和真实界面的回读。具体检查由平台能力决定，见[开发验证](../development/validation.md)。
真实设备推广先在可恢复 canary 上验证；另一个目标须独立授权和验收。

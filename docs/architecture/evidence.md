# 显示证据

本文定义 owner 事件与显示证据的记录、身份、聚合和失效；当前测量和排序归
[选择合同](selection.md)，显示方式归[状态呈现](ui-state.md)。

## 事件记录

`/var/lib/opl-netfleet/events.json` 最多保存 1024 条（默认运行实例上限 256 条）owner 事件；OpenWrt 的 `/var` 位于临时文件系统（严禁落入 `/etc/opl-netfleet` 持久闪存 overlay），不能承诺重启后保留。它不是 operation history 或选择输入。它记录已完成的 enable、select、disable、subscription refresh、触发了实际切流的 `egress.failover`，以及命令行和运行模式切换中已结束的 enable 失败。失败摘要在后续自动恢复时继续保留。refresh 事件保存执行时间、聚合结果、机场总数/变化数/失败数、是否重载、调用来源，以及每个稳定 section 的 `result`/`digest`。enable 失败只保存静态 error ID，以及可选阶段、出口、选择组/叶子、`data_path`、探针 ID、组、方法及可用的预期和实际 HTTP 状态、运行路径摘要和恢复结果；不保存 URL、token、节点配置、cache 内容、完整配置或核心原始日志。写入失败不改变数据面结果。调用来源只允许 owner 已知的 `luci|cli|deployer|scheduler|api`，无法确认时记录 `unknown`，不能据进程或时间猜测。Mihomo 运行日志保持 `warning` 级别：控制面 `LogWatcher` 仅在内存中以定长 4KiB 缓冲与 10s 去重桶统计代理层建连/会话异常并更新 `NodeStability`，被动采样本身绝不写盘或产生事件，诊断页按需只读展示最近日志行。

## 存储与采样

`/etc/opl-netfleet/evidence.json`（macOS 为 `<StateDir>/evidence.json`）是唯一 display evidence owner，并位于 OpenWrt 持久 overlay；不得放在指向 `/tmp` 的 `/var` 下。`evidence.Ledger` 以 `opl-netfleet-evidence.v2` 格式为每个机场和地区保留最近 30 个本地自然日的紧凑日统计（轮次可用率、节点可用比例、长期等效/原始延迟累加、实战在用秒数、真实 `egress.failover` 切流次数、以及服务探针通过数），结合 45s 在用计时计算去偏的**实战断流频率（次/在用小时）**、**MTBF**、综合评级与月度调优建议；常规 `Flush(false)` 受 30 分钟最小间隔节流保护 OpenWrt 闪存，退出时 `Flush(true)` 原子落盘（`0600`）。另在内存中维护每实体近 2 小时（24 个 5 分钟槽位）环形时间条供实时排障，不写盘。每次成功的 enable、显式或定期自动选优同步推进轮次汇总与有界展示摘要，仅供状态展示与月度复盘而不改变选路比较逻辑。

配额状态与线路稳定性在口碑账本中严格正交隔离。当机场处于 `quota.state == "exhausted"`（流量已耗尽）时，探针按设计跳过该机场节点测速，轮次记账（`RecordSelectionRound` / `RecordRoundEvidence`）必须将其视为**配额休眠（Quota Freeze）**：
- 不向已耗尽机场写入 `AvailableNodes = 0` 的失败轮次（`ObserveRound`），也不向近 2 小时环形时间条写入 `"down"` 故障槽位；
- 不将已耗尽机场名下的休眠节点计入各地区的 `totalNodes` 轮次与实时分母，避免无辜拉低多机场共享地区的节点健康率；
- 汇总 `ProviderSummary` 时，已耗尽机场保留耗尽前真实有效采样日的质量评级（`excellent / good / fair / poor`）并提示“流量已耗尽，口碑采样已冻结”，无历史有效采样日时统一归为 `insufficient`（“流量已耗尽”），绝不把流量用完误判为 `"poor"`（“不稳定”）；读取存量 `opl-netfleet-evidence.v2` 时自动忽略已耗尽机场无任何测速、在用时长与切流记录的纯零污染日（`AvailableRounds == 0 && EffDelayCount == 0 && ActiveSeconds == 0 && FailoverCount == 0`），实现无损自愈；
- `monthly_review` 月度复盘对原本评级为 `excellent / good` 但当前流量耗尽的机场给出套餐升档或补充流量包的容量建议，不将其归入退订或降级备用的不稳定名单。

候选结果覆盖 manifest 中的全部候选组；一项对应根能力的一个机场/地区候选线路，不是一个节点。`measurement_reason` 独立记录测速或节点验证断点，`quota_state` 保存同轮配额事实，`reason` 在配额耗尽时优先报告资格限制，否则报告测量断点。成功测速仍可与配额耗尽同时存在，不得把耗尽当作连接失败的已证原因。节点验证区分候选组未加载、没有选中节点、订阅节点清单缺失、节点不属于订阅或身份重复、测速健康明确失败及健康记录缺失；没有底层错误证据时不猜测 DNS、TLS 或超时原因。

机场和地区的 `measurement` 投影根能力最近一轮的采样时间、有效测速最小延迟、成功数、主要限制计数及有界 `entries` 明细。每条明细只包含机场和地区稳定 ID、成功标记、延迟、同轮配额状态、主要原因和测量原因，不暴露节点、内部组名或完整配置。读取已有记录时使用其保存的 `quota_state` 优先呈现耗尽；缺少细分原因则明确旧记录未保留细节，不从当前状态追溯猜测历史原因。历史聚合不能补入本轮值。无证据时为 `null`，没有有效测量时 `best_delay_ms` 为 `null`。测速成功数不等于通过地区授权、故障层级和业务保护的最终入选数。

## 可比性与失效

聚合身份只绑定实际延迟测量口径（测量模型、URL、期望状态与 timeout），不绑定完整 artifact、Policy Source 或 policy：代码、显示文案、Fail-Open、自动周期、设备重启或其他不改变延迟可比性的更新不得清空历史。机场、地区或 capability 拓扑变化时，当前轮按稳定 ID 保留仍存在对象的聚合、移除已不存在对象并从单样本建立新增对象；测量口径变化才整体重置。

## 已存证据的读取

旧 identity 在精确匹配当前 artifact/policy 时允许一次无损升级到新口径；部署 owner 首次升级时把仍存在的旧 `/var/lib/opl-netfleet/evidence.json` 原子迁入持久 owner，成功后删除旧路径，失败回滚恢复原字节。

## 失败边界

该聚合只用于 status/LuCI 展示，selector 永远只读当前轮，不得读取平均值或历史值。evidence 缺失、损坏或写入失败必须被忽略，不能阻断 enable、select、disable 或原生恢复。

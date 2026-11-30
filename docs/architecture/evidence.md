# 显示证据

本文定义 owner 事件与显示证据的记录、身份、聚合和失效；当前测量和排序归
[选择合同](selection.md)，显示方式归[状态呈现](ui-state.md)。

## 事件记录

`/var/lib/opl-netfleet/events.json` 最多保存 1024 条 owner 事件；OpenWrt 的 `/var` 位于临时文件系统，不能承诺重启后保留。它不是 operation history 或选择输入。它记录已完成的 enable、select、disable、subscription refresh，以及命令行和运行模式切换中已结束的 enable 失败。失败摘要在后续自动恢复时继续保留。refresh 事件保存执行时间、聚合结果、机场总数/变化数/失败数、是否重载、调用来源，以及每个稳定 section 的 `result`/`digest`。enable 失败只保存静态 error ID，以及可选阶段、能力、选择组/叶子、`data_path`、探针 ID、组、方法及可用的预期和实际 HTTP 状态、运行路径摘要和恢复结果；不保存 URL、token、节点配置、cache 内容、完整配置或核心原始日志。写入失败不改变数据面结果。调用来源只允许 owner 已知的 `luci|cli|deployer|supervisor`，无法确认时记录 `unknown`，不能据进程或时间猜测。Mihomo 自主 health-check/fallback 继续写所选后端管理的 core log，NetFleet 日志页按需只读展示其中与 NetFleet 业务组或 `NETFLEET-` 相关的最近行；维护诊断按需读取 Mihomo 和核心服务最近的脱敏日志。两种日志展示都受设备日志缓冲与清理策略约束，不为捕捉每次叶子变化增加常驻监听器。

## 存储与采样

`/etc/opl-netfleet/evidence.json` 是唯一 display evidence owner，并位于 OpenWrt 持久 overlay；不得放在指向 `/tmp` 的 `/var` 下。每次成功的 enable、显式或定期 `select auto` 按 capability 覆盖保存本轮有界候选结果，并分别维护固定空间的机场和地区 delay 聚合；每个机场或地区在一轮内只记其最小有效 delay，全局机场表和地区表都只投影根 automatic capability。每个 capability 快照另可保存最近一次选优/启用同步执行的脱敏 `service_probes` 实测摘要（`sampled_at`、`required_ok`、`degraded`、`count`、`passed_count`、`failed_required_ids` 及有界 `results`），仅供状态展示而不改变 `measurement_contract`。

候选结果覆盖 manifest 中的全部候选组；一项对应根能力的一个机场/地区候选线路，不是一个节点。`measurement_reason` 独立记录测速或节点验证断点，`quota_state` 保存同轮配额事实，`reason` 在配额耗尽时优先报告资格限制，否则报告测量断点。成功测速仍可与配额耗尽同时存在，不得把耗尽当作连接失败的已证原因。节点验证区分候选组未加载、没有选中节点、订阅节点清单缺失、节点不属于订阅或身份重复、测速健康明确失败及健康记录缺失；没有底层错误证据时不猜测 DNS、TLS 或超时原因。

机场和地区的 `measurement` 投影根能力最近一轮的采样时间、有效测速最小延迟、成功数、主要限制计数及有界 `entries` 明细。每条明细只包含机场和地区稳定 ID、成功标记、延迟、同轮配额状态、主要原因和测量原因，不暴露节点、内部组名或完整配置。读取已有记录时使用其保存的 `quota_state` 优先呈现耗尽；缺少细分原因则明确旧记录未保留细节，不从当前状态追溯猜测历史原因。历史聚合不能补入本轮值。无证据时为 `null`，没有有效测量时 `best_delay_ms` 为 `null`。测速成功数不等于通过地区授权、故障层级和业务保护的最终入选数。

## 可比性与失效

聚合身份只绑定实际延迟测量口径（测量模型、URL、期望状态与 timeout），不绑定完整 artifact、Policy Source 或 policy：代码、显示文案、Fail-Open、自动周期、设备重启或其他不改变延迟可比性的更新不得清空历史。机场、地区或 capability 拓扑变化时，当前轮按稳定 ID 保留仍存在对象的聚合、移除已不存在对象并从单样本建立新增对象；测量口径变化才整体重置。

## 已存证据的读取

旧 identity 在精确匹配当前 artifact/policy 时允许一次无损升级到新口径；部署 owner 首次升级时把仍存在的旧 `/var/lib/opl-netfleet/evidence.json` 原子迁入持久 owner，成功后删除旧路径，失败回滚恢复原字节。

## 失败边界

该聚合只用于 status/LuCI 展示，selector 永远只读当前轮，不得读取平均值或历史值。evidence 缺失、损坏或写入失败必须被忽略，不能阻断 enable、select、disable 或原生恢复。

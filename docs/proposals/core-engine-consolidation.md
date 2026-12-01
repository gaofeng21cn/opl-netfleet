# 下一代统一控制面与策略/探针/容灾架构方案（目标 SSOT）

> 本文描述**已拍板但尚未实现**的下一代架构目标 SSOT，不冒充当前已发布实现。各阶段实现并通过验收后，对应合同将吸收进 [`docs/architecture/`](../architecture/overview.md)，本文与旧版[`微内核合同`](../architecture/microkernel.md)随之删除。决策依据见 [ADR 0008](../decisions/0008-core-consolidation-and-leaf-plugins.md)。

本文完整继承并演进 [`domain-model.md`](../architecture/domain-model.md) 确立的四层正交业务领域模型（Services → Egress Policy → Route Unit → Shared Node Pool）与三层无环业务回退链（`特殊出口 → fallback_egress → DIRECT`），通过将核心控制面收拢为跨平台单二进制 Go 常驻进程 `netfleetd`，同步解决微内核拆分过碎、短命进程文件状态机、`provider healthcheck` 阻塞测速、重启断流、策略组嵌套冗余与容灾边界耦合问题。

## 一、核心设计原则

1. **强类型单一核心 + 极薄平台壳 + 纯数据叶子扩展**：取消内部 23 个物理 UCode 插件、manifest 服务注册表与跨插件版本 catalog。跨平台核心控制面收敛为单一静态编译 Go 守护进程 `netfleetd`；外部可独立热更新的扩展严格收敛为**纯声明式数据与静态资源**，绝不引入外部可执行探针代码或第二套运行宿主。
2. **极简可读的 Mihomo 拓扑（纯规则 + 轻量容灾数据面）**：彻底消灭 `NETFLEET-REGION-*` 哑过滤组、`U×P` 嵌套中间选择器、地区 `url-test` 测速矩阵以及冷启动 `REJECT` 首选黑洞；保留无探针共享干线（如 `overseas`）的极简原生 `fallback` 骨架，禁用整订阅同步 `provider healthcheck`。
3. **三层正交探针与内存态状态机**：节点 RTT 改由 `netfleetd` 协程池有界并发调用 Mihomo 单节点 `GET /proxies/{name}/delay` 并流式写入进程内健康表（消灭跨进程 `pending.json` 与时间戳 diff）；业务资格探针收口为纯声明式 `probes.v1` JSON 与固定 K 槽位隔离 listener 并发/批探针；独立护栏探针不污染排序与内置 `DIRECT` 延迟。
4. **四级分层故障转移与无中断原子热重载**：严格隔离数据面瞬时容灾（Level 1）、业务级三层无环回退与 `unknown` 保护（Level 2）、纯策略/规则变更 `PUT /configs?force=true` 原子热重载（Level 3）与平台级 `RecoveryProfileRef` / `DIRECT-first` Passthrough（Level 4），禁止可恢复的局部选路未知误触发整机回滚。
5. **版本化 Control API v1 契约边界**：LuCI、Product UI、macOS 客户端、Cloud 与自动化验收夹具统一消费 `/v1/*` 强类型契约，彻底解耦底层实现演进与外围消费面。

---

## 二、总体架构与双端平台边界

### 1. 分层架构图

```text
+-------------------------------------------------------------------------+
| 外围消费面（独立构建与演进）                                            |
| LuCI / Web UI  |  macOS React + AppKit  |  Zashboard  | Cloud | 测试夹具 |
+------------------------------------+------------------------------------+
                                     | Unix Socket / 本地 Token HTTP (/v1/*)
                                     v
+-------------------------------------------------------------------------+
| 核心控制面：单二进制常驻守护进程 netfleetd（CGO_ENABLED=0, GOMEMLIMIT）    |
|  - internal/policy        (v3 Schema / DAG 校验 / base-v2 / v2->v3 迁移) |
|  - internal/compiler      (原生 YAML/JSON / 正则归属 / 精确DNS / 极简拓扑) |
|  - internal/prober        (单节点并发池 / P0-P3调度 / K槽位 / HealthTable)|
|  - internal/reconciler    (单写者队列 / EarlyCommit / 热重载 / 四级容灾)  |
|  - internal/subscriptions (来源存储 / 校验下载 / 配额 / 指数退避)         |
|  - internal/api           (Control API v1 / 事件环 / site-sync / 更新器)  |
+---------+--------------------------+----------------------------+-------+
          |                          |                            |
          v                          v                            v
+-------------------+   +-------------------------+   +-------------------+
| 纯数据/静态叶子扩展 |   | 极薄平台原生适配层       |   | Mihomo 数据面      |
| - probes.v1 JSON  |   | - OpenWrt: procd/uci/   |   | - 扁平/可读组拓扑  |
| - rulesets + MRS  |   |   nftables + Nikki 模板  |   | - 单节点/delay测速 |
| - UI / Zashboard  |   | - macOS: TUN/系统代理    |   | - 主干轻量fallback |
+-------------------+   +-------------------------+   +-------------------+
```

### 2. `netfleetd` 核心内部包职责划分

`netfleetd` 面向 ≥512 MB RAM 的现代 ARM64/x86 路由器及 macOS 构建（带 `GOMEMLIMIT` 内存软限），内部采用 6 个单一职责 Go 包组织，保留逻辑清晰度而取消物理插件边界：

| 内部包 | 核心职责 | 替代的旧能力/消除痛点 |
| --- | --- | --- |
| `internal/policy` | 强类型 `schema_version: 3` 模型、`egresses` 回退链 DAG 无环校验、服务目录（`base-v2`）、`v2 → v3` 迁移预览与 `revision` 并发防漂移校验 | 消灭弱类型对象散落校验与隐式字段漂移 |
| `internal/compiler` | 纯 Go 原生 YAML/JSON 解析与合成、PCRE/lookaround 正则节点归属投影（`provider_regions` + `egress.scope` + `PSEUDO_PROXY_FILTER`）、订阅节点精确 `proxy-server-nameserver-policy` 投影、极简可读 Mihomo 配置与 manifest 生成 | 彻底移除运行时 `yq` 子进程依赖与 `NETFLEET-REGION-*` / `U×P` 冗余组 |
| `internal/prober` | 单节点 `/proxies/{name}/delay` 令牌桶限流协程池、`P0–P3` 优先级调度、纯声明式 `probes.v1` 执行器、K 槽位隔离 listener 租借池、进程内 `HealthTable` 与三态防抖缓存 | 消灭整订阅阻塞 `healthcheck`、`pending.json` 跨进程文件态与 `curl` 子进程风暴 |
| `internal/reconciler` | 单 Goroutine 串行写事务队列、流式首节点就绪（Early Commit）、`PUT /configs?force=true` 热重载与选择恢复、四级容灾状态机、周期与退避调度器 | 消灭跨进程 `flock`、`supervisor.uc` 每轮 `loadstring` 及切换重连黑洞 |
| `internal/subscriptions` | 订阅来源持久化、独立验证下载、缓存 SHA-256 校验、配额标准化与逐来源指数退避调度 | 收敛为单一订阅 owner 与历史时间基准 |
| `internal/api` | Control API v1（`/v1/*`）、有界内存事件环形缓冲、Cloud `site-sync` 客户端、核心整包原子升级与叶子扩展签名热更新器 | 替代 23 插件动态装配、`components` 依赖求解与跨插件 RPC |

### 3. 双端极薄平台适配与三类纯数据叶子扩展

| 维度 | 现行架构（UCode 微内核） | 目标架构（`netfleetd` + 薄平台层） |
| --- | --- | --- |
| **macOS 宿主与运行栈** | 随包携带 **Node.js + UCode + Mihomo + yq** 四重运行时；Node 经子进程拉起 `ucode`，`ucode` 再经 Unix Socket 回调 Node | **一次性移除 Node.js、UCode 与 `yq`**；仅保留 Swift AppKit 宿主（窗口/菜单/Sparkle 2）+ `netfleetd` + `mihomo` + 特权网络 helper |
| **OpenWrt 平台适配层** | 23 个 UCode 插件靠 `rpcd` + `main.uc` + `supervisor.uc` 装配，热路径高频调用 `yq`/`curl`/`flock` | **保留极薄原生胶水**：继续复用 `procd`、`uci`、`nftables` TProxy、上游 Nikki `mixin.uc`/`hijack.ut`（遵守 [ADR 0006](../decisions/0006-nikki-gplv3-boundary.md)，不拿 Go 重写防火墙模板）与薄 `rpcd → netfleetd Unix Socket` 鉴权转发；移除控制面外部 `yq`/`curl`/`flock` 链路 |
| **可独立热更新叶子扩展** | 插件既包含核心业务代码，又允许外部动态加载可执行 UCode 模块与复杂排空 | **仅限 3 类纯数据/静态叶子扩展（零外部可执行代码、零核心重启）**：<br>1. `extensions/probes.v1`：业务资格探针声明包；<br>2. `extensions/rulesets`：服务目录与分流规则集（`base-v2`、锁定 MRS、CN CIDR）；<br>3. 独立 Web UI / LuCI 静态资源与 Zashboard 观测面 |

---

## 三、优雅策略分组与轻量化编译拓扑

在严格保留 [`domain-model.md`](../architecture/domain-model.md) 四层收敛模型的基础上，消除现有编译拓扑的 4 类结构性冗余：

1. **消除 `NETFLEET-REGION-*` 哑过滤组**：旧实现为了把 `provider_regions` 表达式交由 Mihomo 求值而生成大量隐藏的 `NETFLEET-REGION-<hash>` 选择器。新编译器由 `netfleetd` 在内存中直接评估 `provider_regions`（含正则/前后瞻）与 `egress.scope`，直接将归属关系记录到内部索引与运行 manifest，不再向 Mihomo 注入区域辅助组。
2. **消除 `U×P` 嵌套中间组，改用可读扁平拓扑**：
   - 旧实现为每个 `(route_unit, provider)` 生成 `NETFLEET-ROUTE-<hash>-PROVIDER-<id>` 中间转接组，组名不可读且在 4 机场 × 10 地区场景仍生成约 50–70 组；
   - 新编译器为每个 `proxy-provider` 自动配置 Mihomo 原生节点名前缀覆写 `override.additional-prefix: "[<provider_id>] "`（消除跨机场同名节点碰撞，UI 投影层剥离内部前缀展示原节点名与机场归属）；
   - 每个 Route Unit 直接引用获准机场的具体节点，不再生成任何 `(route_unit, provider)` 中间组；典型 4 机场 × 10 地区场景下 Mihomo `proxy-groups` 进一步收敛至 **约 15–20 组**，且全部使用人类可读稳定组名（如 `海外加速`、`AI · Gemini`、`流媒体 · Disney+`），manifest 维持组名与稳定 `route_unit_id` 的精确映射。
3. **区分两类 Route Unit 拓扑，禁止冷启动 `REJECT` 首选黑洞**：
   - **无 `required` 探针的共享干线路由单元**（如 `海外加速`）：编译为轻量原生 `type: fallback` 容灾链：
     `proxies: [ "<出口> · 优选", "<出口> · 主用池", "<出口> · 备用池", "NETFLEET-DIRECT-GUARD" ]`。
     其中 `<出口> · 优选` 为 `type: select`（由 `netfleetd` 按选路策略实时锁定最优地区/节点），主/备用池为精简原生 `type: fallback` 节点池（仅承接拨号失败时的秒级数据面切走，绝不按地区展开 `url-test` 矩阵），开箱即通、彻底消除冷启动首选 `REJECT` 导致的短暂断网。
   - **带 `required` 探针的独立路由单元**（编译期按 `(egress_id, sorted(required_probe_ids))` 去重，如 `AI · Gemini`、`AI · OpenAI`、`流媒体 · Disney+`、`流媒体 · Netflix`、`海外加速 · Gmail`）：编译为扁平 `type: select`，成员为 `[ <授权主备节点>, <fallback_egress 主路由单元>, "DIRECT" ]`。启动与热重载初态优先保留上次已验证节点，若尚无已验证节点则临时指向 `<fallback_egress>`（而非默认阻断在 `REJECT`），一旦首位通过必填资格探针的节点上线即毫秒级切入（仅当策略显式声明严格隔离不允许未验回退时才在候选首位放置阻断占位）。
4. **正交覆写与国内直连基线**：`service_overrides`、target-local `routing_rules` 与内置服务目录 `base-v2` 继续遵守首条命中确定性规则顺序（管理/私网直连 → target-local 规则 → AI/流媒体等独立服务 → 通用海外服务 → 游戏/苹果/国内直连 → `overseas-default`）。保留独立隐藏的 `NETFLEET-DIRECT-GUARD` 承接护栏健康探针，绝不污染内置 `DIRECT` 在观测面板中的延迟显示。

---

## 四、三层正交探针体系与内存健康引擎

```text
+-------------------------------------------------------------------------+
| Layer 1：通道 RTT 探针（单节点异步池，取代整订阅 healthcheck）              |
|   GET /proxies/{encoded_node}/delay?url=...&timeout=...                 |
|   令牌桶限流（全局 8 / 单机场 2） -> P0->P1->P2->P3 -> 流式写入 HealthTable   |
+------------------------------------+------------------------------------+
                                     | 首节点就绪毫秒级驱动 Early Commit
                                     v
+-------------------------------------------------------------------------+
| Layer 2：业务资格探针（纯声明式 probes.v1 JSON + K 槽位并发隔离监听池）      |
|   固定 K 个回环 HTTP listener（NETFLEET-PROBE-SLOT-0 .. K-1）             |
|   同节点多服务并批复用同一槽位；不同候选节点跨槽位安全并发，互不踩踏 selector  |
+------------------------------------+------------------------------------+
                                     | passed / denied(300s) / unknown(宽限)
                                     v
+-------------------------------------------------------------------------+
| Layer 3：保护与护栏探针（仅用于事务验收与主干 fallback 活性判定）             |
|   不参与候选排序、不触发业务降级链以外的整机回滚                            |
+-------------------------------------------------------------------------+
```

### 1. Layer 1：单节点异步通道延迟探测（彻底消灭 `pending.json`）

- **淘汰阻塞接口**：禁止调用整订阅阻塞的 `GET /providers/proxies/{source}/healthcheck`（解决同步长阻塞、请求合并与清空 `alive` 问题），全面改用 `netfleetd` 协程池直接异步调用 Mihomo 单节点接口 `GET /proxies/{encoded_node}/delay?url=...&timeout=...`。
- **令牌桶双级限流与四级优先级调度**：
  - 跳过 `quota == exhausted` 订阅，默认全局并发上限 `8`、单订阅并发上限 `2`（可按策略配置）；
  - 采样严格按四级优先级队列调度：`P0`（当前在用节点与手动锁定地区节点）→ `P1`（主用订阅每个获准地区抽样前 2 个节点，快速完成地区画像）→ `P2`（主用订阅其余获准节点）→ `P3`（主用层全部样本就绪后或主用失败时按需采样备用订阅）。
- **流式首节点就绪（Early Commit）**：每个单节点返回延迟后立即原子更新进程内 `HealthTable`，任意 Route Unit 在当前最优层出现首个合格候选即触发毫秒级 `PUT /proxies/{unit}` 切流，其余节点在后台协程继续补全采样，彻底删除 `pending.json`、跨进程文件锁与历史时间戳 diff。

### 2. Layer 2：纯声明式 `probes.v1` 与 K 槽位并发隔离监听池

- **纯声明式探针数据包 `probes.v1`**（不允许任意脚本或二进制插件）：
  - `http_step`：支持有序多步 HTTPS/HTTP 请求（支持通过同一槽位代理端口发出）、自定义请求头与正文模板、基于正则表达式或 JSON 字段路径的变量抽取与跨步引用、预期状态码集合及响应头/正文包含或排斥匹配；
  - `tls_step`：支持指定 `host`、`port`、`sni` 与 `verify_cert` 校验非 HTTP 协议隧道可用性（如邮件传输服务）；
  - `verdict_rules`：根据响应结果确定性映射为标准三态 `passed`、`denied` 或 `unknown`，附带服务识别地区码 `region`、耗时 `latency_ms` 与脱敏原因 `reason`。
- **K 槽位隔离监听池（物理解决多节点并发探针踩踏）**：
  - 旧设计仅有单一全局监听 `NetFleet · 候选验证`，多协程并发检测不同节点时会相互改写同一个 `selector` 造成串流误判；
  - 新编译器在生成配置时固定创建 `K` 个（默认 `K = 2`，可配置 `1..4`）隐藏回环 HTTP listener（`NETFLEET-PROBE-SLOT-0 .. K-1`），各自绑定独立隐藏 `selector`、随机高端口与随机鉴权口令，启动前校验与 Mihomo 控制端口同属一个核心进程；
  - `netfleetd` 通过内存信号量池按 `(provider_id, node_name)` 互斥借用槽位：**同一候选节点待测的多项服务探针在借到的同一槽位内并发执行（批探针），不同候选节点分别借用空闲槽位安全并发验证**。
- **三态内存缓存与防抖**：
  - `passed`：按 `(policy_sha, provider_digest, service_id, node_uid, probe_version)` 缓存于内存健康表，在 `selection_interval_seconds` 内有效；在用节点到期复测时优先只复测自身；
  - `denied`（明确地区受限响应或风控拒绝特征）：立即淘汰该候选并标记 `300s` 冷却；
  - `unknown`（超时、传输瞬断、5xx 或重载窗口）：**绝不判为候选耗尽或触发回退**。若为当前在用且通道延迟健康的节点，间隔 `2s` 定向复试 `1` 次，仍为 `unknown` 时在 `unknown_grace_rounds`（默认 1 轮）内保活当前线路并标注“资格未知，等待复测”；非在用候选记入 `30s` 短退避。

### 3. Layer 3：保护与护栏探针

- 仅用于配置激活/热重载后的边界确认与无探针主干 `fallback` 的原生运行期健康检查，绝不混入排序比较器或参与节点延时打分。

---

## 五、四级分层故障转移与无中断原子热重载

NetFleet 严格区分数据面、业务选路、配置热重载与平台基础设施四层故障域，禁止低层级瞬时故障越级引爆高层回滚：

| 层级 | 故障域与触发条件 | 执行 Owner | 是否重启核心 / 撤销接管 | 行为与自愈策略 |
| --- | --- | --- | --- | --- |
| **Level 1：数据面瞬时容灾** | 无 `required` 探针主路由单元在用节点拨号失败或断连 | Mihomo 原生 `fallback` | **否**（0 秒切流） | Mihomo 按 `max_failed_times` 秒级切换至主用池/备用池下一健康路径或 `NETFLEET-DIRECT-GUARD`，无需控制面进程唤醒 |
| **Level 2：业务级三层无环回退** | 特殊出口必填探针确认全部获准主备候选均 `denied`/不可用 | `netfleetd` `reconciler` | **否**（仅改 `selector`） | 按策略声明逐级下探：`特殊出口 → fallback_egress（默认 overseas）→ DIRECT`；局部 `unknown` 只保活或标记，**严禁抛出触发 Level 4 回滚**；降级路由单元按退避周期（`60s → 180s → 300s`）低频定向探活并在恢复合格节点后自动无感切回 |
| **Level 3：配置/规则原子热重载** | 策略、出口范围、服务规则、探针清单或订阅节点变化（监听端口/TProxy/TUN/DNS 接管范围未变） | `netfleetd` `reconciler` | **否**（保持 TProxy/TUN 与连接） | 内存编译 → 原子写临时配置文件 → `mihomo -t` 校验 → 快照有效选择器与手动地区意图 → 调用 `PUT /configs?force=true` 热加载 → 按内存 `HealthTable` 毫秒级原子恢复全部 `selector` → 定向关闭受策略变更影响的旧连接 → 回读确认；若热重载或回读失败，写回旧配置并再次 `PUT /configs?force=true` 原地回滚 |
| **Level 4：平台级 Fail-Open 与断电自愈** | 监听/接管参数变更冷重启失败、Mihomo 进程崩溃、控制器连续失联超 `runtime_grace_seconds`、接管链损坏或写期断电 | `netfleetd` + 平台极薄适配器 | **是**（按唯一顺序安全退路） | 优先恢复独立已验证 `RecoveryProfileRef`；原生运行仍无法恢复时调用唯一平台后端 `stop/cleanup` 进入 `DIRECT-first passthrough`（确认 `safe && persistent`）；持久化自动恢复意图并按低频周期尝试 `resume`；写期断电由开机恢复入口依据事务日志原子回退；若软件恢复无法重新证明管理面，立即停止并返回 `needs_local_recovery`（严禁触发 `reboot`/`sysupgrade`） |

---

## 六、版本化 Control API v1 与 23 插件绞杀迁移清单

### 1. Control API v1 最小核心契约

所有外围 UI（LuCI、React 桌面端）、Cloud `site-sync` 与自动化测试夹具统一通过本地 Unix Socket 或随机令牌保护的回环 HTTP 接口访问 `/v1/*`，强类型 JSON Schema 约束输入输出，禁止越界读取内部文件布局或未公开私有投影字段：

- `GET /v1/policy`、`PUT /v1/policy`、`POST /v1/policy/validate`、`POST /v1/policy/apply`：声明式 `schema_version: 3` 策略读取、校验预览、与 `revision` 绑定的并发安全原子应用（自动判别走 Level 3 热重载或受控冷重启）。
- `GET /v1/status`：投影当前运行模式、接管就绪、出口、路由单元、当前选中节点、三态探针资格、回退降级状态、订阅配额及版本身份。
- `POST /v1/egresses/{id}/select`、`POST /v1/egresses/{id}/auto`：按出口锁定手动地区（并可选定向断旧连）或切回自动选优，跨越配置热重载保留用户意图。
- `GET/POST/DELETE /v1/subscriptions`、`POST /v1/subscriptions/refresh`：订阅来源管理、校验下载与按需/全量运行刷新。
- `POST /v1/probes/run`：按出口或服务执行有界只读业务/通道实测。
- `GET /v1/events`、`GET /v1/connections`：有界脱敏决策事件流与当前核心连接诊断筛选。
- `GET/POST /v1/mode`、`GET/POST /v1/maintenance/*`、`GET/POST /v1/cloud/*`、`GET/POST /v1/extensions`：运行模式切换、本地 Profile 与配置备份恢复、Cloud 配对同步以及核心整包/叶子扩展版本管理。

### 2. 现有 23 个插件绞杀迁移清单（跳过 UCode 内部合并）

**直接跳过在 UCode 内做物理合并的中间阶段**，按绞杀者模式由 `netfleetd` 分批接管后整批退役旧 UCode 微内核与 `plugin-catalog.json`：

| 归类 | 数量 | 包含的现有 `plugins/` 模块 | 目标归属与处理方式 |
| --- | --- | --- | --- |
| **A. 迁入 `netfleetd` 核心包** | 14 个 | `models`、`configuration`、`compilation`、`selection-algorithm`、`selection`、`activation`、`recovery`、`scheduler`、`subscriptions`、`refresh`、`status`、`events`、`maintenance`、`platform-storage` | 业务逻辑按强类型重写进 `netfleetd` 的 6 个内部包（`policy`/`compiler`/`prober`/`reconciler`/`subscriptions`/`api`）；退役后删除所有内部 `manifest.json`、版本 catalog 与跨进程代码租约 |
| **B. 拆为内置控制器 + 纯声明式 `probes.v1`** | 1 个 | `mihomo` | REST 控制、单节点并发延迟、热重载与规则数据事务并入 `netfleetd` 的 `prober`/`reconciler`；业务资格探针抽离为独立可热更的纯声明式 `extensions/probes.v1` JSON 包；OpenWrt 网关生命周期调用极薄原生平台适配层 |
| **C. 收敛为极薄原生平台适配层** | 4 个 | `platform`、`platform-openwrt`、`network`、`setup` | 不再作为微内核插件存在：macOS 由 `netfleetd` 直连 Swift AppKit 与系统代理/TUN helper；OpenWrt 保留最小 `uci`/`procd`/`nftables`/Nikki 模板脚本与首次接入/迁移原子事务供 `netfleetd` 调用 |
| **D. 解耦为仅消费 `/v1/*` 的外围消费面** | 3 个 | `product-ui`、`dashboard`、`site-sync` | `product-ui` 与 `dashboard` 脱离 UCode 插件宿主，作为独立静态资源包仅消费 `/v1/*`；`site-sync` 逻辑并入 `netfleetd` `internal/api`（或独立轻量客户端）通过 `/v1/*` 读写配置与上报状态 |
| **E. 简化为签名原子更新器** | 1 个 | `components` | 彻底删除 23 插件依赖图求解、代码租约与复杂排空逻辑；收敛为 `netfleetd` `internal/api` 内的受限更新器，仅负责核心整包原子升级/一键回滚与 3 类纯数据叶子扩展的签名热更新 |

---

## 七、分阶段落地计划（无返工路径）

1. **Phase 1：契约固化与测试夹具收口**
   - **交付**：定死 Control API v1（`/v1/*`）JSON Schema、`probes.v1` 声明式规范及 Go 核心模块骨架；抽取统一的公共测试 Fixture 构造器取代分散在各 Shell/Python 验收脚本中的硬编码策略 JSON，清理对内部私有字段的越界断言（继续保留底层文件完整性摘要校验）。
   - **退出标准**：所有契约测试与新旧双跑夹具就绪，API 与探针 Schema 冻结。

2. **Phase 2：构建 Go `netfleetd` 核心与真实 Mihomo 秒级契约回归**
   - **交付**：完成 `netfleetd` 全部 6 个内部包的强类型实现（纯 Go YAML/JSON 编译、单节点高并发限流测速、`Early Commit`、K 槽位隔离并发批探针、`PUT /configs?force=true` 原子热重载、四级容灾状态机与 `site-sync`）。
   - **退出标准**：本地针对真实 Mihomo 二进制的完整 Go 契约测试与故障注入套件全量通过（单轮核心验证耗时控制在秒级至分钟内，消除跨平台环境差异）。

3. **Phase 3：双端薄壳绞杀切换与全链路验收**
   - **交付**：
     1. **macOS 端先行切换**：将桌面 App 运行时替换为 `netfleetd + mihomo + Swift AppKit`，彻底移除随包 Node.js、UCode 与 `yq`，完成代码签名、公证与完整桌面资格回归。
     2. **OpenWrt 端切换**：生成经签名的 `netfleetd` 多架构（`aarch64_generic` / `aarch64_cortex-a53` 等）与薄壳平台包（保留 `procd`/`uci`/`nftables`/Nikki 模板与薄 `rpcd` 转发），在干净 OpenWrt ARM64 QEMU 环境中通过全量生命周期验收（热重载不掉线、首次设置、后端迁移、升级回滚、断电自愈与 Fail-Open）。
   - **退出标准**：双端均以 `netfleetd` 为唯一控制面通过各自全量交付与资格门禁。

4. **Phase 4：旧底座退役与 SSOT 吸收**
   - **交付**：删除全部 23 个旧 `plugins/` UCode 实现、`openwrt/files/usr/libexec/opl-netfleet/kernel/`、[`docs/development/plugin-catalog.json`](../development/plugin-catalog.json)、旧桌面 Node/UCode 桥与过时过渡测试；将本方案已验证的架构、拓扑、探针、容灾与 API v1 合同吸收进 [`docs/architecture/`](../architecture/overview.md)，随后删除本文及旧版[`微内核合同`](../architecture/microkernel.md)。
   - **退出标准**：仓库仅存一套单一活跃控制面实现与对应活文档，全部快速与完整门禁通过。

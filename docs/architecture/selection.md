# 测量、资格与选择

本文是当前测量事实、共享节点候选池、短期运行稳定性记忆、同地区优先 6 桶选路、批探针防抖、切换门槛与统一选路语义的权威合同。
持久展示证据（`evidence.json`）的历史聚合只用于状态展示，不参与本文件定义的任何选择；选路层仅消费常驻内存 `HealthTable` 中的当轮采样与有界半衰期运行稳定性状态。

## 测量、资格与比较合同

通道延迟、运行期节点稳定性（`NodeStability`）、订阅配额、服务资格探针与关键业务保护探针是五种职责分明的事实。节点延迟由常驻 `prober` 直接通过限流单节点 `/proxies/{name}/delay` 采样并维护内存健康表，不触发阻塞式的整订阅 `/providers/proxies/{source}/healthcheck`；运行期节点稳定性在内存定长结构中融合通道采样抖动、45s 在用热检与 Mihomo `/logs?level=warning` 被动代理建连故障；配额由 `subscriptions` 标准化读取。protected probes 决定事务确认与无探针主干的激活健康目标，但其耗时与结果不进入 comparator。这些事实不能互相代换。

### 测量事实

| 事实 | 目标与方法 | 标准化结果 | 明确禁止 |
| --- | --- | --- | --- |
| 节点延迟与通道健康 | `prober` 读取配额并排除明确 `exhausted` 订阅，在全局并发上限与单机场令牌桶限流下直接调用 Mihomo 单节点 `GET /proxies/{name}/delay`，结果实时流式写入内存节点池并同步更新 `NodeStability`；在首个合格样本就绪时触发 `Early Commit`，随后在有界预算内完成剩余探测 | 每个节点元素为 `(provider_id, role, region_id, node_name, delay_ms, effective_delay_ms, degraded, sample_state, quota)`；内存池直接按 `provider_regions`（含独立识别 `macau`/`russia`）与 `PSEUDO_PROXY_FILTER` 投影共享候选池，随 `Manifest` 自动裁剪失效节点，无磁盘 `pending.json` | 阻塞式 `/providers/proxies/{source}/healthcheck` 整包请求、向明确 `exhausted` 订阅测速、把持久 `evidence.json` 历史均值或业务探针耗时混入 `RTTEWMA` |
| 运行期稳定性（`NodeStability` 与机场连带软罚时） | 纯内存 40 字节定长结构维护每个 `NodeUID` 的 `RTTEWMA`（$\alpha=0.30$）、`JitterEWMA`（$\alpha=0.30$）与 `FailEWMA`（失败 $\alpha=0.20$、恢复保留 $0.85$、时间半衰期 $T_{1/2}=15\text{min}$），并维护机场级 `ProviderStability`（$\alpha=0.35$、$T_{1/2}=15\text{min}$，单节点偶发故障不触发，同机场连续失稳 $\ge 0.45$ 或测速过半失败时施加最高 `+350ms` 机场连带软罚时，且永不将健康节点改为降级桶）；融合周期测速、双端 45s 在用叶子热检、显式 `egress.failover`（保底 `0.50`，防重选首步 204 成功洗白）及回环 `/logs?level=warning` 被动代理故障（4KiB 零正则快筛、兼容 `[provider] node` 与 `dial <GroupName>`、5s 组级宽限窗、10s 桶去重） | 折算单一物理量纲毫秒指标 `EffectiveDelayMS = round(baseRTT + 2*JitterEWMA) + PenaltyMS(fail_eff) + ProviderPenaltyMS`（`fail_eff < 0.10` 死区零罚时，否则 `round(2000*fail_eff)`，封顶 `+2000ms`；机场连带罚时封顶 `+350ms`），并以 `fail_eff >= 0.35` 划分健康/降级桶 | 将惩罚当硬黑名单剔除可用节点、因机场连带罚时破坏单机场地区粘性、开启 `info`/`debug` 全量连接日志、将每次被动采样写入磁盘事件、将 DNS/客户端取消/探针槽/`DIRECT` 日志误计为节点故障 |
| 服务资格探针（`service_probes`） | 对声明 `required`（或 `advisory`）探针（由 `probes.v1` 经 `policy.service_probes` 合并后生效；轻量覆写 `kind: "builtin"` 及已退役旧内置端点自动继承最新内置步骤而保留用户开关/超时/模式；其中 `ai-gemini` 执行 3 步联合资格校验（Step 1 对 `notebooklm.google.com` 做 3 并发新鲜域名请求 `samples: 3`；Step 2 经 DoH 公开 IP 解析以 `ipv4_literal` 2 并发直连原生 IPv4 并携带完整域名 SNI 校验；Step 3 在存在 IPv6 时以 `ipv6_literal` 校验原生 IPv6 出口并在纯 IPv4 节点下忽略传输错误，配合 Mihomo `sniffer.skip-src-address` 跳过回环探针槽位，拦截域名级 WARP 伪解锁及双栈分裂节点的 `gemini_native_ip_restricted` 漏放；`disney-region` 执行三步校验拒绝机房 IP 假阳性））的出口分组，经 `K` 个（默认 2 个）独立回环 HTTP listener 槽位并发验证：同节点多服务单槽批测、多节点跨槽位安全并行；同一出口下各直接服务的 `required` 探针合并为该分组的 AND 门禁，所属出口未启用时对应探针自动休眠且不并入兜底分组 | 每个服务返回 `passed` / `denied` / `unknown`、耗时与脱敏原因（`passed` 仅协助衰减 `FailEWMA` 而不改写 `RTTEWMA`；传输超时/EOF 导致的 `unknown` 计入一次传输失败；地区拒绝 `denied` 按 `(ServiceID, NodeUID)` 触发 `300s → 900s → 2700s → 7200s` 指数冷却并在 6h 无拒签后衰减重置），结果仅保存在控制面内存缓存与有界证据中 | 改动线上业务选择器进行探测、把服务探针多步耗时写入 `RTTEWMA`、在同出口内暗箱劈出分叉路由 |
| 运行期通道健康与热检 | 无 `required` 探针的兜底主干分组（如 `overseas` 海外加速）采用单一扁平 `select` 选择器；OpenWrt 与 macOS 控制面统一每 45s 对当前在用叶子执行轻量单次 `/delay` 并直接汇入共享 `HealthTable`，连续 2 次失败或被动日志跨越 `0.35` 降级线时触发单出口定向重选；对声明 `required` 服务探针的在用叶子每 3 分钟主动复测资格，一旦实测 `denied` 立即触发 `qualification_denied` 单出口定向重选并驱逐旧连接 | 控制面以 `Early Commit`、45s 在用热检、3min 在用资格复测、被动故障逃逸与周期选优维护出口选择器，全机场确认断网才落入 `DIRECT` 护栏 | 用一次性临时表丢弃热检样本、failover 后不记账导致立刻选回刚崩节点、嵌套 `· 优选` 外壳组 |
| 配额 | 读取当前后端 subscription metadata，不发额外业务请求 | `available`、`exhausted` 或 `unknown`，可带 `remaining_bytes`；手工月重置日仅供 UI 参考，见[订阅对象](domain-model.md#后端与订阅归属) | 把 ping 不通或 `unknown` 判为耗尽、按参考日期清零用量、假定买断一定无限量 |

`checks.latency` 定义测速目标 URL、单节点 delay timeout 与期望 HTTP 状态，`checks.provider_healthcheck_timeout_ms` 约束单轮测速预算。测速与热检触发的延迟样本及稳定性状态保留在常驻内存健康表中按有效期与 15 分钟半衰期复用，不依赖跨进程文件差量；所有路由单元共享同一内存候选池。

首次接入的通道健康探针默认使用独立的轻量 HTTPS 静态端点 `https://www.cloudflare.com/robots.txt`，HEAD/GET 均预期 200；速度比较继续使用 GStatic 204 端点。已有设备的探针和预期状态保持其配置 owner 的声明，不自动迁移。编译生成的 Mihomo 运行配置默认锁死 `log-level: warning`，确保连接级正常流量零刷屏，仅在建连/会话异常时向控制器 `/logs?level=warning` 输出精简故障行；日志监听断流或异常时静默退避重连，选路自动无损退化为纯延迟比较。

配额只读所选后端已有 metadata。只有 metadata 明确报告剩余量为零或官方 `exhausted` 标记时才排除订阅；`unknown` 保持未知，既不排除也不在排序中加权。comparator 不得读取磁盘持久 `evidence.json`。

### 标准化节点候选对象

适配器之间只传递下列脱敏节点候选，comparator 不读取 UCI、订阅原文、`ping` 文本或 Mihomo 私有响应结构：

```json
{
  "provider_id": "provider-a",
  "role": "primary",
  "region_id": "japan",
  "node_name": "JP-01",
  "sample_state": "available",
  "latency": {
    "method": "mihomo_delay",
    "status": "ok",
    "delay_ms": 42,
    "effective_delay_ms": 42,
    "degraded": false,
    "target": "https://www.gstatic.com/generate_204"
  },
  "available": true,
  "quota": {
    "state": "available",
    "remaining_bytes": 123456
  }
}
```

### 统一选路流水线与“非必要不跳地区”全序

所有代理路由单元（无论是否带 `required` 探针、无论自动还是手动锁定地区）执行同一套确定性流水线，engine 不按出口名、服务名、地区名或机场名分支：

内置基线 `rulesets.lock.json` 与 `base-v2.json` 锁定 28 个 `MetaCubeX/meta-rules-dat` 二进制 `.mrs` 规则集（含 `github-domain`），启动与热重载由 `EnsureRulesets` 按 `rulesets.lock.json` 执行大小与 SHA-256 校验及缺失补齐；编译产物完全禁用 Mihomo 内置 `url-test`/`provider health-check`，严格按 **1 个已启用出口 = 1 个扁平 `select` 策略组（直接名为 `eg.DisplayName`）** 生成与界面完全一致的可见选择器（无 `· 优选` 双层包裹、无 `NETFLEET-DIRECT-GUARD`、无组内暗箱分叉）：当某特殊规则分组（如 `claude`、`netflix`）未启用时，其下属服务与分流规则沿 `fallback_egress` 链自动并入 `overseas`，自身探针休眠；支持 `policy.main.tailscale_bypass`（默认 `true`）直连绕过与 `policy.main.block_proxy_quic`（默认 `true`）精确 QUIC 回落 TCP/HTTP2。

1. **限流并发单节点延迟采样与 `Early Commit`**：排除明确 `exhausted` 订阅，在全局与单机场令牌桶限流保护下并发调用 Mihomo 单节点 `GET /proxies/{name}/delay`，排除控制面类型并按 `provider_regions` 与 `PSEUDO_PROXY_FILTER` 写入共享内存候选池及 `NodeStability`；全量轮次结束时自动按当前 `Manifest` 裁剪已移除节点的陈旧内存项。`Early Commit` 仅适用于冷启动或当前不健康的无探针兜底出口，不覆盖已有健康线路；Layer 1 结束后仍须按 `SelectBest` 最终决策对弈并纠偏 Mihomo 实际选路。
2. **按出口策略裁剪候选池**：对出口所属 `scope`（`regions`、`providers`、`nodes` 的 `allow`/`exclude`/`manual_only` 取交集，显式排除优先；`gemini`/`openai`/`claude` 自动发现默认排除 `hong_kong`/`macau`/`russia`）以及该出口的 `manual_region` 进行过滤，保留全部 `Available == true && Qualification != denied` 的合格节点进入排序（惩罚分只排先后，永不剔除可用候选，确保严格 Fail-Open）。
3. **非必要不跳地区的 6 桶全序与切换门槛**：
   - **冷启动或手动改区态**（无已锚定地区或 `manual_region` 发生变更）：按 4 桶全序排列：`0: 健康主用` → `1: 健康备用` → `2: 降级主用` → `3: 降级备用`。
   - **温态自动模式**（当前出口已有在用地区且该地区仍受 `scope` 允许）：为避免跨国 IP 跳变触发银行风控锁卡与长会话质询，严格执行**同地区主备穷尽优先于跨地区切换**的 6 桶全序：
     1. `Bucket 0`：**同地区 · 健康（`fail_eff < 0.35`）· 主用（`primary`）**；
     2. `Bucket 1`：**同地区 · 健康 · 备用（`reserve`）**（主用同区失稳时优先借道同国备用机场保住出口地区 IP，主用半衰期自愈后自动无感回切 `Bucket 0`）；
     3. `Bucket 2`：**跨地区 · 健康 · 主用**（仅当同地区主备均无健康合格节点时才允许跨区逃逸，逃逸后立即锚定新地区，不反复横跳）；
     4. `Bucket 3`：**跨地区 · 健康 · 备用**；
     5. `Bucket 4`：**同地区 · 降级（`fail_eff >= 0.35`）**（同桶内 `primary` 优先于 `reserve`；本地宽带闪断导致全网同步降级时仍死守原地区不乱跳）；
     6. `Bucket 5`：**跨地区 · 降级**（原地区彻底不可用且全网波动时的最终代理保活桶）。
   - **桶内比较与粘性逃逸（Sticky Escape）**：同桶内严格按 `(EffectiveDelayMS 升序, RemainingBytes 降序, ProviderID 升序, NodeUID 升序)` 排序。若最优候选桶序号优于当前在用节点（如在用节点跌入降级桶或同区主用恢复），立即零门槛切换；同处健康桶内切换叶子须满足自适应防抖门槛 `effective_margin = min(leaf_switch_margin_ms, max(35ms, 30% * current_effective_delay_ms))`；同处降级桶内切换须满足 `>= 35ms` 最小差值。
4. **独立分组选优与按需多探针联合门禁**：
   - **无 `required` 探针分组（如 `overseas` 海外加速）**：直接按 `SelectBest` 选出最优合格节点写入 `ru.Group` 并回读确认；
   - **带 `required` 探针分组（如 `gemini`、`openai`、`claude`、`gmail`、`disney`、`netflix`）**：统一使用同一套 6 桶同区粘性顺序构造验证队列——健康在用节点始终排在跨地区候选之前（杜绝跨地区节点凭数毫秒微差抢跑跳区）；单出口每轮最多验证 `selection.max_probe_candidates_per_unit`（默认 8）个候选，当存在跨地区健康备选且同地区节点超过预算一半时，前 `limit/2` 槽位按机场交错验证同地区主备节点，后半槽位预留跨地区多样化逃逸候选，确保整片地区遭遇服务商新规 `denied` 时可在同一轮完成逃逸。节点须同时通过该出口直接关联的全部 `required` 探针后原子写入 `ru.Group`。
5. **跨槽位隔离批探针与防抖**：
   - 所有服务探针经独立回环监听槽位（`K` 槽位池，默认 `K=2`）发出，探测期间不改动任何线上选择器；当槽位池或有效探针定义缺失时，带 `required` 探针的出口保持最佳可用节点但必须标为 `unknown`（“资格待确认”），严禁跳过实测直接标为 `passed`。
   - 同一 `(provider, node)` 的多个待测探针合并为一个批次单次切换并并发实测（缓存键按 `(policy_sha, provider_digest, service_id + ":" + probe_id, node_uid, probe_version)` 隔离同服务多探针），多个候选节点可跨不同空闲槽位安全并发验证。
   - 三态证据与防抖规则：
     - `passed`：在 `selection_interval_seconds` 内有效；当前在用节点按 `InUsePassedTTL`（3 分钟）高频复测自身资格。
     - `denied`（明确地区受限页、403/1060、`reject_body_contains`）：立即淘汰该节点并按 `(ServiceID, NodeUID)` 进入指数退避冷却（5m → 15m → 45m → 2h 上限，6 小时无拒签后衰减复位），对多采样探针任一样本被拒即判 `denied`。
     - `unknown`（超时、瞬时传输错、5xx、核心重载中）：对当前在用且通道仍健康的节点间隔 2s 重试 1 次，仍为 `unknown` 时在 `selection.unknown_grace_rounds`（默认 1 轮）内保活当前线路并标注“资格未知，等待复测”，连续超出宽限轮次后再切换其他候选；对非在用候选进入 30s 短退避。
   - `advisory` 探针（如 `ai-openai-web`、`opl-gateway`）仅记录诊断与投影展示，不淘汰候选。
6. **三层回退提交、陈旧连接主动驱逐与低频恢复**：
   - 验证通过后将出口分组选择器（`ru.Group`）直接写入目标节点并回读确认；每当分组选中节点发生变化时，`reconciler` 自动扫描 Mihomo `/connections` 并主动断开仍挂在旧叶子或回退出口上的长连接（如 HTTP/2、SSE 多路复用流），防止旧坏节点连接粘滞；
   - 若带 `required` 探针的特殊规则分组在自身全部主备候选均**确认耗尽**（非 `unknown` 未采样），则把 `ru.Group` 切至所属 `fallback_egress`（默认回退至 `overseas` 海外加速；默认底座为 `direct` 的业务卡片临时借道耗尽时回退至 `DIRECT`）；
   - 只有整条回退链（含 `overseas` 海外加速）的全部主备候选均确认耗尽时，才切至统一终端 `DIRECT`（UI 显示“直连降级”，不计为代理健康或选优成功）；
   - 处于 `fallback_degraded` 或 `direct_degraded` 的出口按低频退避周期触发恢复探测，一旦原出口重新出现合格候选即自动切回并清理回退期残留连接。

若全量测速均不可用但当前线路与保护路径仍健康，NetFleet 保持当前路径，不宣称“最快”；测速失败不等于 `quota exhausted`，也不触发隐藏的第二测速方法。

### 手动保持地区

手动地区意图按 **`egress` ID** 持久保存（一个出口与一个扁平路由单元 1:1 对应，选定地区直接约束该出口的全部服务）。切回自动模式时清除该出口的手动地区意图。重新启用或应用配置时，先用新编译的出口 `scope` 核对手动地区，再按新出口恢复；若新配置移除了该地区授权，校验阶段直接返回冲突原因。手动地区不受跨地区切换门槛限制；处于手动地区的出口仅暂停该出口的跨地区自动切换，其他自动出口继续参与周期选优，且处于手动地区的带必填探针出口仍可在维护轮次中于该锁定地区内按 `EffectiveDelayMS` 复验并切换健康节点。

普通海外代理服务不再提供手工 `DIRECT` 选项；`DIRECT` 仅用于国内直连分类或作为全链候选确认耗尽后的自动直连降级终点。

### 配置可替换性

policy 的 owner 分区固定；全局开关、出口开关与 `mode` 不能互相替代。切换门槛与防抖参数缺省值统一由 policy owner 解析：`egress` 覆盖、否则顶层 `selection`、否则默认值（`region_switch_margin_ms: 150`、`leaf_switch_margin_ms: 150`、`max_probe_candidates_per_unit: 8`、`unknown_grace_rounds: 1`）；compiler、selector 与 status 不得各自再写一份缺省。

调度、启动等待、运行失联和事务恢复统一由[运行与恢复](runtime-and-recovery.md)定义；配置结构由[产品对象](domain-model.md#配置解耦合同schema_version-3)定义；设计取舍背景见[ADR 0010](../decisions/0010-region-sticky-effective-delay-selection.md)；对应源码与验证入口见[开发验证](../development/validation.md)。

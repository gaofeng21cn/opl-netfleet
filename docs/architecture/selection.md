# 测量、资格与选择

本文是当前测量事实、共享节点候选池、候选资格、比较顺序、批探针防抖、切换门槛与统一选路语义的权威合同。
历史聚合只用于展示，不参与本文件定义的任何选择。

## 测量、资格与比较合同

通道延迟、Mihomo 节点健康、订阅配额、服务资格探针与关键业务保护探针是五种独立事实。节点延迟由常驻 `prober` 直接通过限流单节点 `/proxies/{name}/delay` 采样并维护内存健康表，不触发阻塞式的整订阅 `/providers/proxies/{source}/healthcheck`；配额由 `subscriptions` 标准化读取。protected probes 决定事务确认与无探针主干的 Mihomo 原生 `fallback` 健康目标，但其耗时与结果不进入 comparator。这些事实不能互相代换。

### 测量事实

| 事实 | 目标与方法 | 标准化结果 | 明确禁止 |
| --- | --- | --- | --- |
| 节点延迟与通道健康 | `prober` 读取配额并排除明确 `exhausted` 订阅，在全局并发上限与单机场令牌桶限流下直接调用 Mihomo 单节点 `GET /proxies/{name}/delay`，结果实时流式写入内存节点池；在首个合格样本就绪时触发 `Early Commit`，随后在有界预算内完成剩余探测 | 每个节点元素为 `(provider_id, role, region_id, node_name, delay_ms, sample_state, quota)`；内存池直接按 `provider_regions`（含独立识别 `macau`/`russia`）与 `PSEUDO_PROXY_FILTER` 投影共享候选池，无磁盘 `pending.json` | 阻塞式 `/providers/proxies/{source}/healthcheck` 整包请求、禁用或改写 Mihomo 内置 `url-test` 矩阵、向明确 `exhausted` 订阅测速、把历史均值或业务探针耗时混入排序 |
| 服务资格探针（`service_probes`） | 对声明 `required`（或 `advisory`）探针（由 `probes.v1` 经 `policy.service_probes` 合并后生效；轻量覆写 `kind: "builtin"` 及已退役旧内置端点会自动继承最新内置步骤而保留用户开关/超时/模式；其中 `ai-gemini` 通过 `notebooklm.google.com` 非跟随重定向探测 Google GeoIP 地区资格以拦截 API Key 校验前置导致的假阳性，`disney-region` 执行三步校验：首页可用性 → `registerDevice` 地区与 `inSupportedLocation` → `disney.api.edge.bamgrid.com/token` 匿名 OAuth 换票，拒绝被封锁的机房 IP 假阳性）的出口分组，经 `K` 个（默认 2 个）独立回环 HTTP listener 槽位（`NetFleet · 验证槽位-1..K`）并发验证：同节点多服务单槽批测、多节点跨槽位安全并行；同一出口下各直接服务的 `required` 探针合并为该分组的 AND 门禁，所属出口未启用时对应探针自动休眠且不并入兜底分组 | 每个服务返回 `passed` / `denied` / `unknown`、耗时与脱敏原因（`netflix_originals_only`、`disney_ip_blocked` 与典型地区拒绝统一归为 `denied`，并区分 `ai-openai-web` 等观测探针为 `advisory`），结果仅保存在控制面内存缓存与有界证据中，并直接聚合投影到所属出口分组 | 改动线上业务选择器进行探测、把服务探针耗时混入速度排序、在同出口内暗箱劈出分叉路由 |
| 运行期通道健康 | 无 `required` 探针的兜底主干分组（如 `overseas` 海外加速）直接采用单一扁平 `select` 选择器（成员含回退目标、`DIRECT` 与已授权节点），复用 `path_probe_id` / `guard_probe_id` 执行激活与运行健康核验 | 控制面以 `Early Commit` 与周期选优将当前最优节点直接写入出口选择器，全机场确认断网才落入 `DIRECT` 护栏 | 把 protected probe 耗时写入排序、用测速 URL 冒充关键业务健康、嵌套 `· 优选` 外壳组 |
| 配额 | 读取当前后端 subscription metadata，不发额外业务请求 | `available`、`exhausted` 或 `unknown`，可带 `remaining_bytes`；手工月重置日仅供 UI 参考，见[订阅对象](domain-model.md#后端与订阅归属) | 把 ping 不通或 `unknown` 判为耗尽、按参考日期清零用量、假定买断一定无限量 |

`checks.latency` 定义测速目标 URL、单节点 delay timeout 与期望 HTTP 状态，`checks.provider_healthcheck_timeout_ms` 约束单轮测速预算。测速触发的延迟样本保留在常驻内存健康表中按有效期复用，不依赖跨进程文件差量；所有路由单元共享同一内存候选池。

首次接入的通道健康探针默认使用独立的轻量 HTTPS 静态端点 `https://www.cloudflare.com/robots.txt`，HEAD/GET 均预期 200；速度比较继续使用 GStatic 204 端点。已有设备的探针和预期状态保持其配置 owner 的声明，不自动迁移。`fail_open.probes` 中 `expected_status` 验证事务 GET，可选 `head_expected_status` 验证 Mihomo HEAD（未设置时沿用 `expected_status`）。`max_failed_times` 是拨号失败触发 Mihomo 健康检查的门槛，不是连续定时探测失败次数。

配额只读所选后端已有 metadata。只有 metadata 明确报告剩余量为零或官方 `exhausted` 标记时才排除订阅；`unknown` 保持未知，既不排除也不在排序中加权。本轮节点池只作为一次选路命令的临时对象存在，不保存 LKG 排名或历史最佳结论，comparator 不得读取历史 evidence。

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
    "target": "https://www.gstatic.com/generate_204"
  },
  "available": true,
  "quota": {
    "state": "available",
    "remaining_bytes": 123456
  }
}
```

### 统一选路流水线

所有代理路由单元（无论是否带 `required` 探针、无论自动还是手动锁定地区）执行同一套确定性流水线，engine 不按出口名、服务名、地区名或机场名分支：

内置基线 `rulesets.lock.json` 与 `base-v2.json` 锁定 29 个 `MetaCubeX/meta-rules-dat` 二进制 `.mrs` 规则集（含 `github-domain` 与 `apple-intelligence-domain`），启动与热重载由 `EnsureRulesets` 按 `rulesets.lock.json` 执行大小与 SHA-256 校验及缺失补齐；编译产物完全禁用 Mihomo 内置 `url-test`/`provider health-check`，严格按 **1 个已启用出口 = 1 个扁平 `select` 策略组（直接名为 `eg.DisplayName`）** 生成与界面完全一致的可见选择器（无 `· 优选` 双层包裹、无 `NETFLEET-DIRECT-GUARD`、无组内暗箱分叉）：当某特殊规则分组（如 `claude`、`netflix`）未启用时，其下属服务与分流规则沿 `fallback_egress` 链自动并入 `overseas`，自身探针休眠；支持 `policy.main.tailscale_bypass`（默认 `true`），开启时注入 `tailscale-direct`（`tailscale.com`、`tailscale.io`、`ts.net`、`SRC/DST-PORT 41641`、`UDP/40000`、`UDP/3478`）直连规则并联动 OpenWrt nftables 绕过，同时将 `routing_rules` 中 `kind: "ip_cidr"` 且 `target: "direct"` 的网段同步投影为 OpenWrt 内核直连绕过集合；支持 `policy.main.block_proxy_quic`（默认 `true`），在私网与自定义直连规则之后、自定义代理规则之前，为走代理的流媒体与 AI 服务（`googlevideo.com`、`youtube`、`disney`、`netflix`、`google`、`gemini`、`openai`、`claude`/`anthropic`、`ai-other`）的 `UDP/443` QUIC 流量注入 `REJECT` 回落 TCP/HTTP2。

1. **限流并发单节点延迟采样与 `Early Commit`**：排除明确 `exhausted` 订阅，在全局与单机场令牌桶限流保护下并发调用 Mihomo 单节点 `GET /proxies/{name}/delay`，排除控制面类型（`compatible/direct/reject/global/pass/block`）并按 `provider_regions` 与 `PSEUDO_PROXY_FILTER` 写入共享内存候选池。`Early Commit` 仅适用于冷启动或当前不健康的无探针兜底出口（直接写入 `ru.Group`，且须符合 `manual_region` 与存在主用线路时优先 `primary` 层），不覆盖已有健康线路；Layer 1 结束后仍须按 `SelectBest` 最终决策对弈并纠偏 Mihomo 实际选路。
2. **按出口策略裁剪候选池**：对出口所属 `scope`（`regions`、`providers`、`nodes` 的 `allow`/`exclude`/`manual_only` 取交集，显式排除优先；`gemini`/`openai`/`claude` 自动发现默认排除 `hong_kong`/`macau`/`russia`）以及该出口的 `manual_region` 进行过滤。严格分层：先构造 `primary` 层候选，仅当 `primary` 层在所有获准地区均确认无合格节点时，再进入 `reserve` 层。
3. **地区代表与切换门槛**：在当前层中，每个地区以本轮最快节点作为地区代表（完全同速时按已知剩余额度降序、稳定 `provider_id`、`node_name` 升序；跨地区同速再按稳定 `region_id` 升序）。若 `manual_region` 发生变更且当前地区不在目标地区内，或更高优先级的 `primary` 层恢复可用，直接切换；否则在自动模式下且当前地区仍有合格代表时，采用以配置门槛为上限、按当前延迟比例缩放的自适应防抖门槛 `effective_margin = min(margin, max(35ms, 30% * current_delay_ms))`（配置门槛 `region_switch_margin_ms` / `leaf_switch_margin_ms` 默认 150ms 作为高延迟上限，低延迟区间最低 35ms，避免中低延迟线路被 150ms 绝对值粘滞锁死），新地区须满足 `current_delay_ms - alternative_delay_ms >= effective_region_margin` 才切换地区，同地区内满足 `effective_leaf_margin` 才切换节点；当前地区无合格代表或处于 `manual_region` 模式时直接比较获准地区。
4. **独立分组选优与按需多探针联合门禁**：
   - **无 `required` 探针分组（如 `overseas` 海外加速）**：直接按 `SelectBest` 选出延迟最优的合格节点写入 `ru.Group` 并立即回读确认；
   - **带 `required` 探针分组（如 `gemini`、`openai`、`claude`、`gmail`、`disney`、`netflix`）**：直接在该分组的获准候选内构造验证队列——无在用节点时从 `(region, provider)` 轮询配额交错挑选最快多样化候选；已有在用节点时优先复测自身，除非其他候选满足 `region_switch_margin_ms` / `leaf_switch_margin_ms` 切换门槛才抢先排在前面，单出口每轮最多验证 `selection.max_probe_candidates_per_unit`（默认 8）个候选并保留健康在用节点不被挤出；节点须同时通过该出口直接关联的全部 `required` 探针（例如 `gmail` 需同时通过 `gmail-imap` 与 `gmail-smtp`），通过后直接将该单一节点原子写入 `ru.Group`（整组流量 100% 同走此节点，零组内分叉）。
5. **跨槽位隔离批探针与防抖**：
   - 所有服务探针经独立回环监听槽位（`K` 槽位池，默认 `K=2`）发出，探测期间不改动任何线上选择器；当槽位池或有效探针定义缺失时，带 `required` 探针的出口保持最佳可用节点但必须标为 `unknown`（“资格待确认”），严禁跳过实测直接标为 `passed`（“资格通过”）。
   - 同一 `(provider, node)` 的多个待测探针合并为一个批次单次切换并并发实测（缓存键按 `(policy_sha, provider_digest, service_id + ":" + probe_id, node_uid, probe_version)` 隔离同服务多探针），多个候选节点可跨不同空闲槽位安全并发验证；结果保存在内存缓存并投影至出口分组及脱敏诊断状态。
   - 三态证据与防抖规则：
     - `passed`：在 `selection_interval_seconds` 内有效；当前在用节点到期复测时优先复测自身。
     - `denied`（明确地区受限页、403/1060、`reject_body_contains`）：立即淘汰该节点并进入 300s 冷却。
     - `unknown`（超时、瞬时传输错、5xx、核心重载中）：不直接清空候选或触发回退/降级；对当前在用且通道仍健康的节点间隔 2s 重试 1 次，仍为 `unknown` 时在 `selection.unknown_grace_rounds`（默认 1 轮）内保活当前线路并标注“资格未知，等待复测”，连续超出宽限轮次后再切换其他候选；对非在用候选进入 30s 短退避。
   - `advisory` 探针（如 `ai-openai-web`、`opl-gateway`）仅记录诊断与投影展示，不淘汰候选。
6. **三层回退提交、陈旧连接主动驱逐与低频恢复**：
   - 验证通过后将出口分组选择器（`ru.Group`）直接写入目标节点并回读确认；每当分组选中节点发生变化（特别是从回退出口 `overseas` / `DIRECT` 恢复至专用合格节点，或跨节点/跨地区切换）时，`reconciler` 自动扫描 Mihomo `/connections` 并主动断开仍挂在旧叶子或回退出口上的长连接（如 HTTP/2 多路复用流），业务卡片切换归属底座或临时覆写时同样按匹配规则集/域名/网段驱逐旧连接，防止旧回退连接粘滞；
   - 若带 `required` 探针的特殊规则分组在自身全部主备候选均**确认耗尽**（非 `unknown` 未采样），则直接把 `ru.Group` 切至所属 `fallback_egress`（默认底座为 `overseas` 时回退至 `overseas` 海外加速；默认底座为 `direct` 的业务卡片临时/常驻借道海外耗尽时直接回退至 `DIRECT`）；
   - 只有整条回退链（含 `overseas` 海外加速）的全部主备候选均确认耗尽时，才切至统一终端 `DIRECT`（UI 显示“直连降级”，不计为代理健康或选优成功）；
   - 处于 `fallback_degraded`（已回退至海外加速）或 `direct_degraded`（直连降级）的出口由 `scheduler.control` 按低频退避周期触发恢复探测，一旦原出口重新出现合格候选即自动切回并清理回退期残留连接。

若全量测速均不可用但当前线路与保护路径仍健康，NetFleet 保持当前路径，不宣称“最快”；测速失败不等于 `quota exhausted`，也不触发隐藏的第二测速方法。

### 手动保持地区

手动地区意图按 **`egress` ID** 持久保存（一个出口与一个扁平路由单元 1:1 对应，选定地区直接约束该出口的全部服务）。切回自动模式时清除该出口的手动地区意图。重新启用或应用配置时，先用新编译的出口 `scope` 核对手动地区，再按新出口恢复；若新配置移除了该地区授权，校验阶段直接返回冲突原因。手动地区不受跨地区切换门槛限制；处于手动地区的出口仅暂停该出口的跨地区自动切换，其他自动出口继续参与周期选优，且处于手动地区的带必填探针出口仍可在维护轮次中于该锁定地区内复验并切换健康节点。

普通海外代理服务不再提供手工 `DIRECT` 选项；`DIRECT` 仅用于国内直连分类或作为全链候选确认耗尽后的自动直连降级终点。

### 配置可替换性

policy 的 owner 分区固定；全局开关、出口开关与 `mode` 不能互相替代。切换门槛与防抖参数缺省值统一由 policy owner 解析：`egress` 覆盖、否则顶层 `selection`、否则默认值（`region_switch_margin_ms: 150`、`leaf_switch_margin_ms: 150`、`max_probe_candidates_per_unit: 8`、`unknown_grace_rounds: 1`）；compiler、selector 与 status 不得各自再写一份缺省。

调度、启动等待、运行失联和事务恢复统一由[运行与恢复](runtime-and-recovery.md)定义；配置结构由[产品对象](domain-model.md#配置解耦合同schema_version-3)定义；对应源码与验证入口见[开发验证](../development/validation.md)。

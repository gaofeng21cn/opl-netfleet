# 测量、资格与选择

本文是当前测量事实、共享节点候选池、候选资格、比较顺序、批探针防抖、切换门槛与统一选路语义的权威合同。
历史聚合只用于展示，不参与本文件定义的任何选择。

## 测量、资格与比较合同

通道延迟、Mihomo 节点健康、订阅配额、服务资格探针与关键业务保护探针是五种独立事实。延迟与配额由独立适配器标准化，节点健康来自同轮 `/providers/proxies` 中 `extra[checks.latency.url]` 的独立健康状态，不能使用由其他 URL 测试覆盖的全局 `alive`。protected probes 既决定一次 enable/select 事务的通道确认，也为无必填探针路由单元的 Mihomo 原生 `fallback` 提供运行期健康目标，但其耗时与结果不进入 comparator。这些事实不能互相代换。

### 测量事实

| 事实 | 目标与方法 | 标准化结果 | 明确禁止 |
| --- | --- | --- | --- |
| 节点延迟与通道健康 | 每轮先读取订阅配额，排除明确 `exhausted` 的订阅，按有界顺序对每个非耗尽启用订阅逐一触发**一次** `/providers/proxies/{source}/healthcheck`（并在每次调用前后读取 `/providers/proxies` 核对节点 `extra[checks.latency.url]` 历史增量）；只接受时间戳确已推进且类型非控制面原语的节点，分别投影新鲜成功（`available`）、新鲜失败（`failed`）与未采样（`unknown`），在 ucode 中按 `provider_regions` 与 `PSEUDO_PROXY_FILTER` 投影全出口共享节点候选池 | 每个节点元素为 `(provider_id, role, region_id, node_name, delay_ms, sample_state, quota)`；出现新鲜可用样本后允许先激活线路，再在有界预算内继续其余采样（含断点续测状态）；未采完样的主用订阅不得被当作耗尽 | 逐组 `DELETE /proxies/{group}`、调用 `/group/.../delay` 或 `/proxies/.../delay` 做嵌套组二次测速、以控制器 HTTP 状态码推断节点健康、按 `has_exhausted` 分叉两套测速路径、向已明确 `exhausted` 订阅发测速、用旧历史时间戳补位、用业务探针耗时或历史平均值参与排序 |
| 服务资格探针（`service_probes`） | 对声明了 `required`（或 `advisory`）服务探针的路由单元，在通道健康过滤后经隔离回环监听 `NetFleet · 候选验证` 并发执行所属 HTTP/TLS/流媒体地区实测；同轮多服务待测同一 `(provider, node)` 时合并为单次切换的批探针 | 每个服务返回 `passed` / `denied` / `unknown`、耗时与脱敏原因，按 `(artifact_sha, policy_sha, provider_digest, service_id, provider_id, node_name, probe_version)` 独立缓存 | 改动线上业务选择器进行探测、把服务探针耗时混入速度排序、用一项服务的拒绝连带淘汰共享出口的其他服务、另建高频后台业务轮询 daemon |
| 运行期通道健康 | 无 `required` 探针的共享出口主路由单元（如 `overseas` 海外加速）保留 Mihomo 原生 `fallback`：手动地区聚合使用 `fail_open.healthcheck.path_probe_id`，自动链路与机场梯队统一使用 `guard_probe_id`，复用同一 timeout、interval 与 `max_failed_times` | 数据面在当前优选、主用机场池、备用机场池与直连护栏间由 Mihomo 原生容灾 | 把 protected probe 耗时写入排序、另建 NetFleet 轮询 daemon、用测速 URL 冒充关键业务健康 |
| 配额 | 读取当前后端 subscription metadata，不发额外业务请求 | `available`、`exhausted` 或 `unknown`，可带 `remaining_bytes`；手工月重置日仅供 UI 参考，见[订阅对象](domain-model.md#后端与订阅归属) | 把 ping 不通或 `unknown` 判为耗尽、按参考日期清零用量、假定买断一定无限量 |

整机场批量 health-check 的总等待预算属于 target-local `checks.provider_healthcheck_timeout_ms`；测速目标 URL、单节点 delay timeout 和期望 HTTP status 属于 `checks.latency`。每轮选路对非耗尽启用订阅按有界顺序逐一触发原生 health-check 并以调用前后 `/providers/proxies` 差量确认新鲜样本；若某订阅请求超时而核心仍在后台写入历史，记录断点状态并在后续轮次复用，不并发重发第二个整订阅测速；本轮共享节点候选池在所有路由单元之间直接复用，不为单个出口或单个服务重复测速。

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

1. **单次有界逐订阅节点采样**：排除明确 `exhausted` 订阅，按有界顺序逐一调用非耗尽订阅的 `/providers/proxies/{source}/healthcheck`，以调用前后 `/providers/proxies` 的节点级 `extra[checks.latency.url]` 历史差量确认新鲜样本，并排除控制面类型（按 Mihomo 真实类型排除 `compatible/direct/reject/global/pass/block`，不得按显示名猜测），在 ucode 中按 `provider_regions` 与 `PSEUDO_PROXY_FILTER` 构造本轮共享节点候选池；未采完样的主用订阅标为 `unknown`，不得被视作耗尽。
2. **按出口策略裁剪候选池**：对路由单元所属 `egress` 的 `scope`（`regions`、`providers`、`nodes` 的 `allow`/`exclude`/`manual_only` 取交集，显式排除优先）以及该出口的 `manual_region` 进行过滤。严格分层：先构造 `primary` 层候选，仅当 `primary` 层在所有获准地区均确认无合格节点时，再进入 `reserve` 层。
3. **地区代表与切换门槛**：在当前层中，每个地区以本轮最快节点作为地区代表（完全同速时按已知剩余额度降序、稳定 `provider_id`、`node_name` 升序；跨地区同速再按稳定 `region_id` 升序）。若处于自动模式且当前地区仍有合格代表，新地区必须满足 `current_delay_ms - alternative_delay_ms >= region_switch_margin_ms`（默认 150ms）才切换地区；当前地区无合格代表或处于 `manual_region` 模式时直接比较获准地区。
4. **同地区逐节点展开**：
   - 无 `required` 探针的路由单元直接选用获胜地区及对应运行期 `fallback` 链；
   - 带 `required` 探针的路由单元必须生成有序节点验证队列：**当前在用且通道健康的节点 → 获胜地区内按延迟升序的同地区其余节点（跨主用机场）→ 次优地区节点 → 备用层节点**，单路由单元每轮最多验证 `selection.max_probe_candidates_per_unit`（默认 8）个节点，避免单节点被服务拒接就跳离获胜地区。
5. **按 `(provider, node)` 批处理隔离探针与防抖**：
   - 所有服务探针经独立回环监听 `NetFleet · 候选验证` 发出，监听器与控制端口同进程校验，探测期间不改动任何线上选择器。
   - 若同轮有多个路由单元（如 `gemini`、`openai`、`claude`）待测同一 `(provider, node)`，只切换一次 `NetFleet · 候选验证`，将该节点关联的全部待测服务探针放入同一批并发执行，结果按 `(artifact_sha, policy_sha, provider_digest, service_id, provider_id, node_name, probe_version)` 独立缓存。
   - 三态证据与防抖规则：
     - `passed`：在 `selection_interval_seconds` 内有效；当前在用节点到期复测时优先复测自身。
     - `denied`（明确地区受限页、403/1060、`reject_body_contains`）：立即淘汰该节点并进入 300s 冷却。
     - `unknown`（超时、瞬时传输错、5xx、核心重载中）：不直接清空候选或触发回退/降级；对当前在用且通道仍健康的节点间隔 2s 重试 1 次，仍为 `unknown` 时在 `selection.unknown_grace_rounds`（默认 1 轮）内保活当前线路并标注“资格未知，等待复测”，连续超出宽限轮次后再切换其他候选；对非在用候选进入 30s 短退避。
   - `advisory` 探针仅记录诊断，不淘汰候选。
6. **三层回退提交与低频恢复**：
   - 验证通过后将路由单元写入目标节点或优选链并回读确认；
   - 若带 `required` 探针的特殊出口路由单元在自身全部主备候选均**确认耗尽**（非 `unknown` 未采样），则按所属出口的 `fallback_egress`（默认 `overseas` 海外加速主干；未声明时回退至同一出口的无探针主路由单元）移交流量，UI 明确标注“已回退至海外加速”；
   - 只有整条回退链（含 `overseas` 海外加速）的全部主备候选均确认耗尽时，才切至统一终端 `DIRECT`（UI 显示“直连降级”，不计为代理健康或选优成功）；
   - 处于 `fallback_degraded`（已回退至上级出口）或 `direct_degraded`（直连降级）的路由单元由 `scheduler.control` 按低频退避周期触发恢复探测，一旦原出口重新出现合格候选即自动切回。

若全量测速均不可用但当前线路与保护路径仍健康，NetFleet 保持当前路径，不宣称“最快”；测速失败不等于 `quota exhausted`，也不触发隐藏的第二测速方法。

### 手动保持地区

手动地区意图按 **`egress` ID** 持久保存，并同时约束该出口下的全部路由单元（例如将 `流媒体` 锁定为“日本”时，`disney-plus` 与 `netflix` 均只在日本内按各自服务资格选优，仍可在日本内选到不同节点）。切回自动模式时清除该出口的手动地区意图。重新启用或应用配置时，先用新编译的出口 `scope` 核对手动地区，再按新路由单元恢复；若新配置移除了该地区授权，校验阶段直接返回冲突原因。手动地区不受跨地区切换门槛限制；处于手动地区的出口仅暂停该出口的跨地区自动切换，其他自动出口继续参与周期选优，且处于手动地区的带必填探针路由单元仍可在维护轮次中于该锁定地区内复验并切换健康节点。

普通海外代理服务不再提供手工 `DIRECT` 选项；`DIRECT` 仅用于国内直连分类或作为全链候选确认耗尽后的自动直连降级终点。

### 配置可替换性

policy 的 owner 分区固定；全局开关、出口开关与 `mode` 不能互相替代。切换门槛与防抖参数缺省值统一由 policy owner 解析：`egress` 覆盖、否则顶层 `selection`、否则默认值（`region_switch_margin_ms: 150`、`leaf_switch_margin_ms: 150`、`max_probe_candidates_per_unit: 8`、`unknown_grace_rounds: 1`）；compiler、selector 与 status 不得各自再写一份缺省。

调度、启动等待、运行失联和事务恢复统一由[运行与恢复](runtime-and-recovery.md)定义；配置结构由[产品对象](domain-model.md#配置解耦合同schema_version-3)定义；对应源码与验证入口见[开发验证](../development/validation.md)。

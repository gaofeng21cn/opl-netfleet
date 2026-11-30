# 测量、资格与选择

本文是当前测量事实、候选资格、比较顺序、切换门槛和 automatic 选择语义的权威合同。
历史聚合只用于展示，不参与本文件定义的任何选择。

## 测量、资格与比较合同

速度、Mihomo 候选健康、配额和关键业务保护是不同事实。延迟与配额由独立适配器标准化，候选健康来自同轮 Mihomo owner readback 中 `extra[checks.latency.url]` 的独立健康状态；组和 manifest 绑定的真实节点都必须通过该测速 URL，不能使用由其他 URL 测试覆盖的全局 `alive`。protected probes 既决定一次 enable/select 是否可提交，也为已生成的 Mihomo fallback 与 Provider 组提供独立运行期健康目标，但其耗时和结果不进入 comparator。这些事实不能互相代换。

### 测量事实

| 事实 | 目标与方法 | 标准化结果 | 明确禁止 |
| --- | --- | --- | --- |
| 延迟 | enable、显式 `select auto` 或 supervisor 到期轮次先记录各 Provider/地区 URLTest 的历史尾部，排除配额已明确为 `exhausted` 的 Provider 后，按 `checks.provider_healthcheck_timeout_ms` 并发触发每个合格 provider 一次 Mihomo 原生 health-check，并对未覆盖的候选集合执行整组 delay（全部启用的 provider 均有配额时通过 capability group delay；存在 `exhausted` provider 时仅对非耗尽候选组以有界并发批次调用 `/proxies/{候选组}/delay`，测量 Mihomo 当下选中的路径，并按请求对应的组名登记返回的 `delay`，整组 HTTP 等待预算统一使用 `checks.provider_healthcheck_timeout_ms`），同源同叶子的后续出口复用本轮快照；selector 结果未覆盖的组，只接受本轮后历史时间戳确实变化、delay 大于 0 且组和叶子仍健康的结果。单个 provider 失败只使其候选失去本轮证据 | 每个返回项为 `status=ok,delay_ms=<正整数>`，缺失项为 `unavailable`；最终叶子必须在所选组的本轮成功结果中 | 用单节点 delay timeout 提前终止整机场批量检查、向已明确 `exhausted` 的 provider 发起测速、supervisor 自建第二扫描算法、旧 URLTest 历史补位、逐候选 shell 串行请求、直接 ping 共享入口、业务探针耗时或历史平均值；不带期望状态接收任意响应 |
| 候选健康 | 同轮读取 Mihomo Provider/地区组和真实叶子的测速 URL 独立健康记录与身份 | `available=true|false` 和稳定叶子身份；缺失、失败及无本轮 delay 分别记录原因 | 使用全局 alive 覆盖指定测速 URL 的结果；把业务 URL 耗时、入口 ping 或旧历史当作候选健康 |
| 业务实测健康（`service_probes`） | 激活或选优循环中在 L1 路径确认后，经本机 Mihomo 显式代理对目标 capability 的启用业务探针并发执行 HTTP/TLS 实测 | 每个探针返回 `ok`、耗时和脱敏断点原因，汇总 `required_ok` 与 `degraded` | 将业务探针耗时混入速度排序、另建高频后台业务轮询 daemon，或因业务探针失败触发整机 Fail-Open 退直连 |
| 运行期业务健康 | 手动地区聚合组使用 `fail_open.healthcheck.path_probe_id`，`automatic` 能力的单层 `自动选优` fallback 及其内部自动 Provider 组/Provider tier 组统一使用 `guard_probe_id` 引用的 protected probe，并复用同一 timeout、interval 和失败次数 | 自动链路在 preferred/primary tier/reserve tier/DIRECT 间按同一 `guard_probe_id` 桶逐级恢复，手动地区在本地层与 DIRECT 间兜底 | 把 protected probe 耗时写入排序、另建 NetFleet 轮询 daemon、用一个速度 URL 冒充关键业务健康 |
| 配额 | 读取当前后端 subscription metadata；不发额外业务请求 | `available`、`exhausted` 或 `unknown`，可带 `remaining_bytes`；手工月重置日仅供 UI 参考，见[订阅对象](domain-model.md#后端与订阅归属) | 把 ping 不通判为耗尽，把 unknown 判为耗尽，按参考日期清零用量，或假定买断一定无限量 |

整机场批量 health-check 的总等待预算属于 target-local `checks.provider_healthcheck_timeout_ms`；测速目标 URL、单个 delay timeout 和期望 HTTP status 属于 `checks.latency`。二者必须分开，因为 provider 原生 health-check 与候选组批量延迟请求会并发等待多个节点，不能被单节点 delay 的较短预算提前终止；HTTP 客户端在请求 `/group/*/delay` 时以 `checks.provider_healthcheck_timeout_ms`（加控制器冗余）作为整批请求等待上限，同时仍将单节点 `checks.latency.timeout_ms` 传给 Mihomo。测速 URL 只用于 Mihomo 原生 delay，不承担 capability 业务资格。一次显式轮次先过滤 `exhausted` provider，最多对每个剩余 enabled provider 触发一次原生 health-check、跳过 `exhausted` provider 对应的候选组重置，并为未覆盖的候选集合调用一次 capability group delay（或仅针对非耗尽候选组的有界批量 `measure_groups`），并对最终所选组做一次叶子 readback；同一轮中，来源、地区过滤条件与已验证叶子身份一致的候选复用已有测量和同批 owner 快照；可复用集合的失败也复用，不以另一出口名义重试。不同授权范围或叶子身份不能复用。该缓存只存活于本次调用，不跨轮或在 UI 中维护。不重试、不额外逐组测速。Mihomo 在启动期可能先返回临时控制面 fallback，即使同一次 group delay 已完成，NetFleet 仍可在 `checks.latency.timeout_ms` 内只读刷新 `/proxies` 和 `/providers/proxies`，等待候选组暴露 manifest 绑定的真实 provider 叶子；该等待不触发第二次测量，超时后 `DIRECT` 等控制面值仍不能作为候选。Mihomo 的 capability selector 在嵌套 URLTest 下可能只返回当前分支，因此 adapter 可以从同一轮后各候选组更新过的历史尾部补齐结果，但时间戳未变化、delay 为 0、组失活或叶子不可回读时仍必须标为 `unavailable`。若当前没有可比较的 delay，自动选择保持当前健康路径，当前保护路径已坏则按 active guard DIRECT、Recovery Profile、所选后端 passthrough 顺序恢复。

地区内叶子由 Mihomo URLTest 独占。同一来源、地区过滤、测速目标和叶子切换门槛的候选
在多个出口间共用同一个 URLTest 组；出口只保留自己的授权范围与故障路径，不能因出口名称
不同创建独立叶子状态。每轮按该共享组复用测量，应用已选结果只回读叶子身份，不再次测速。
compiler 不为每个 Provider/地区组创建独立 interval；速度测量来自 enable、显式或定期 `select auto`，以及连接失败触发的 URLTest health-check。active capability 的自动链路与手动地区 fallback 分别使用对应 protected probe 做运行期业务健康检查，只改变 Mihomo 数据路径，不产生排序 delay 或 NetFleet evidence。`selection.leaf_switch_margin_ms` 直接写入 Mihomo `tolerance`，默认 `150`：当前叶子被 health-check 标为失活后，下一次选路使用最快存活叶子；仍可用时只有新测量满足 `current_delay > fastest_delay + tolerance` 才切，因此 `150` 的真实语义是替代叶子严格快超过 `150 ms`。连接被拒绝会立即触发 health-check；其他拨号/握手失败按配置的 `max_failed_times` 和 timeout 窗口累计后触发。NetFleet comparator 不维护第二套叶子状态或隐藏阈值。

关键业务 URL 和预期 status 属于 target-local `fail_open.probes`。`expected_status` 验证事务 GET；可选的 `head_expected_status` 验证 Mihomo URLTest 使用的 HEAD，未设置时沿用 `expected_status`。候选测速、所选链刷新和持续 fallback 健康检查均使用 HEAD；编译与即时刷新必须使用相同的 HEAD 预期值。HEAD 状态必须来自目标端点的实测合同，不能从 GET 成功推断，也不能自动接受 404；事务 GET 验收继续独立执行。`fail_open.healthcheck` 以 `path_probe_id`、`guard_probe_id` 引用其中两项，并统一声明 `timeout_ms`、`interval_seconds` 和 `max_failed_times`。实际业务域名只存在于设备私有 policy 或 Nikki mixin，公开 bundle 和 engine 不包含实例域名常量。事务探针必须通过当前 Mihomo 显式代理端口并使用所选后端认证配置，不能用路由器本机直连替代；生成 Profile 中手动地区聚合组使用 path probe，automatic 能力的自动 Provider 组、Provider tier 组与外层 `自动选优` 统一使用 guard probe，最后按出口故障动作收敛，仅代理出口使用 REJECT。两项 probe 可以引用同一 ID，但都必须显式存在；它们不参与候选速度排序。

选路提交前，activation 先对已选 preferred selector 使用 path probe 确认代理路径，当 guard probe 与 path probe 的 URL 或 HEAD 预期状态不同时再对 preferred selector 使用 guard probe 刷新同桶健康状态，随后探测 `自动选优`（guard probe）并对未就绪的自动备用 Provider 组和 Provider tier 组按 guard probe 预热，再回读完整优选路径。如果所选地区组的全局健康标志为失败，activation 用同一 guard probe 对该组当前路径做一次 HEAD 验证，再从控制器回读；路径与实际叶子仍与本轮选定身份一致时，若该 capability 声明了启用的 `service_probes`，即并发执行所属 HTTP/TLS 业务实测。`selection.algorithm` 按同层确定排序生成最多 6 个不同候选组的有序候选序列（primary tier 优先于 reserve tier，`rank_automatic`）；当某候选在激活阶段因候选自身路径/叶子失败（`selected_business_path_probe_failed`、`selected_leaf_unavailable`、`preferred_path_unavailable`）或所属 `required` 业务探针未通过时，`activation` 与 `selection` 复用同一轮测量快照顺序尝试后续次优候选而不重新测速，跟随能力（`prefer_region_from`）按根能力实际激活成功的结果在同轮缓存上重新排序。`advisory` 探针失败只记录诊断，不淘汰候选。必要探针均未通过时，出口进入阻断，其他出口继续本轮选择。手动地区的定期复验只在用户选区内选择。探针使用订阅内固定节点完成检查，提交时重新核对该节点。选优提交与非重启场景的选路恢复保护探针遇到瞬时传输或 5xx 状态（空响应/`000`/`502`/`503`/`504`）允许间隔 1 秒重试一次，遇到明确 4xx 或配置缺失立即失败。测速 URL 的成功不能替代业务与协议健康事实；`service_probes` 也不替代 `fail_open.probes` 对核心通道的保护。备用组的预热结果不参与提交或排序，NetFleet 不固定 fallback；Mihomo 单个 delay 响应可能带有数值却未满足预期 HTTP status，因此必须同时回读该 URL 的独立健康记录。不足 1 ms 的成功 URLTest 可能被核心取整为零并由 delay API 返回 503；只有该请求前后对应 URL 的最新历史时间发生变化、`alive=true` 且最新 delay 为零时，才接受这一特例；旧健康记录不能证明本次成功。任一层基础验证失败保留具体错误并走原事务恢复。

当前 source 在显式或定期选择及 `enable` 时按 capability 的 `service_probes` 逐候选（最多前 6 个）实测业务与协议资格，不扫描全量候选，也不增加常驻代理或第二节点排名库。`advisory` 与 `required` 探针由 target-local policy 声明，公开内置基线为 Gmail、Gemini 和 OpenAI 配置协议探针，并为流媒体单独配置 Disney+ 匿名设备地区观测。明确地区拒绝、地区资格通过和暂时未知分别保存。新建 AI 出口从全部允许地区中按探针结果选路；私有业务域名探针只留在设备私有 policy。

配额只读所选后端已有 metadata。只有 metadata 明确报告剩余量为零或官方 exhausted 标记时才排除候选；`unknown` 仍可通过可用性和 delay 参与候选，但不能凭 unknown 获得优先级。测量结果只作为一次命令的临时对象输出，不保存 LKG、排名、generation 或“最佳”结论，比较器不得读取历史记录。

首次接入的通道健康探针默认使用独立的轻量 HTTPS 静态端点
`https://www.cloudflare.com/robots.txt`，HEAD/GET 均预期 200；速度比较继续使用 GStatic
204 端点。已有设备的探针和预期状态保持其配置 owner 的声明，不自动迁移。
绑定 path/guard 的端点应在代理与直连退路均可验证，避免单个业务站点自身故障决定整个
出口是否退回直连。该探针只证明到所选端点的通道状态，不证明任意业务可用；需要独立
业务验收时仍由 target-local protected probe 声明。

`max_failed_times` 是拨号失败触发 URLTest 的门槛，不是连续定时探测失败次数。
Mihomo fallback 使用对应 URL 的健康记录选路，单次 URLTest 失败即可更新该记录；
调整此门槛或 interval 不提供多目标确认或连续失败迟滞。

### 标准化对象与 owner

适配器之间只传递类似下列的脱敏对象，比较器不读取 UCI、订阅原文、`ping` 文本、`curl` 输出或 Mihomo 私有响应字段：

```json
{
  "candidate_id": "stable-node-id",
  "provider_id": "provider-id",
  "region_id": "region-id",
  "capability": "standard",
  "role": "primary",
  "leaf_verified": true,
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

`latency adapter` 只负责采样和聚合；`quota adapter` 只负责 metadata 映射；`qualification` 只判断 capability、地区授权、Mihomo 健康和 quota 排除；`comparator` 只按显式 policy 排序；`compiler` 只把 protected probe 引用投影到 Mihomo fallback；`activation owner` 只负责把选出的稳定组安全写回并回读叶子与事务探针。任何适配器失败都必须返回有区别的 `unavailable`/`unknown`，不能把缺失值转换成零或成功。

### 仅代理出口

`proxy_only` 约束当前活动 Profile 中该出口的自动链、手动地区、业务分类和事务保护。启动、重新选优和无可用代理时，这些路径都不能选择直连。故障时请求可能失败，后续新连接可以使用恢复的代理。同轮仍可复用节点测速；只有故障策略一致的出口才能共用手动地区链。显式退出管理或整机进入恢复配置后，流量按该配置执行。

### 一轮比较的确定顺序

NetFleet 自动选择在 enable 初次决定、用户明确触发或 supervisor 到期时执行同一个有界轮次；运行期故障由生成 Profile 内同属 Mihomo 的 lazy fallback 处理：automatic 能力的单层 `自动选优` fallback 及其内部自动 Provider 组/Provider tier 组统一使用 `guard_probe_id`，手动地区聚合组使用 `path_probe_id`。supervisor 不读取 fallback 结果作为下一次排序证据。相同授权成员、探测合同及故障终点的机场组或地区组共享底层实例。同一轮内对共享候选组只重置一次。每轮复用同一批标准化对象，不为地区、provider、节点重试：

1. **资格过滤**：先排除 capability 不匹配、未获授权地区、组内 latency URLTest 未通过、没有真实叶子身份的候选和明确 `exhausted` 的候选；Mihomo 按真实类型确认的 `compatible/direct/reject/global/pass/block` 控制面终端不是叶子；不得按节点显示名判断类型。叶子必须属于当前组成员，并在 manifest 绑定 source 的 `/providers/proxies` 中唯一存在且对测速 URL 健康。若 source 的该 URL 叶子失败记录早于候选组同 URL 的成功记录，以较新的组成功为准：两条记录须有可比较的 UTC 时间，组最新记录须有非负 delay；同时间或更晚的叶子失败、缺失时间及其他 URL 的成功均不能被覆盖。delay `unavailable` 不能伪装成通过；delay API 返回数值仍须由该 URL 的健康记录确认，历史补齐也只读取该 URL 的本轮新记录。保护业务 check 在变更前后验证当前路径，并在 active artifact 内继续作为 fallback 健康目标，但不把业务 URL 的耗时或状态混入速度排序。
2. **地区代表**：每个授权地区取本轮 `available=true` 且 `latency=ok` 候选中最小 `delay_ms` 的叶子；同地区代表的同速比较复用下述 quota 与稳定身份顺序；跨地区比较在同速时还比较稳定 region ID，具体确定顺序由 `selection.algorithm` 服务的 `best_region` 定义。
3. **地区切换**：“重新选优”、后台周期选优与订阅自动更新在当前地区代表仍合格时，只有替代地区代表满足 `current_delay_ms - alternative_delay_ms >= selection.region_switch_margin_ms`（默认 150）才切换；当前地区没有合格代表时直接选最快合格地区。业务 status 只决定是否合格，不参与差值。
4. **机场与节点**：地区确定后，在当前故障层的合格 `(provider,node)` 中按 `delay_ms` 升序；只有 delay 完全相同才读取显式 quota tie-break（已知剩余量大的优先），再按稳定 provider ID、node ID 排序。`subscription|buyout` 不得覆盖真实 delay；`primary|reserve` 只决定当前候选层，primary 阶段无合格结果时才进入 reserve，不能把 reserve 当成隐含速度权重。
5. **能力组合**：每个 capability 先按自己的授权范围和门槛过滤候选。automatic capability 形成一个无环依赖图：允许存在多个独立自动根能力（不声明 `prefer_region_from`），各根能力先按各自候选与业务实测选择；跟随能力在根能力所选节点对自身仍合格时复用同一节点及同一份延迟；该节点不合格时选择自身同轮最快合格候选，不因旧地区的切换门槛滞留。依赖来自 `prefer_region_from`，engine 不按 `standard`、AI、地区或机场名称分支。
6. **回退**：automatic 选择中 primary 候选全部失败后才进入 reserve。采用原生 fallback 的出口在当前优选失去 guard probe 健康状态后，Mihomo 依次使用 manifest 列出的 primary tier、reserve tier 和该出口的故障终点。必要资格出口固定到已通过检查的节点。显式 enable/select 事务失败则先按出口策略设置活动护栏（允许直连用 `DIRECT`，仅代理用 `REJECT`），以 selector/runtime readback 建立即时安全护栏，再恢复 Recovery Profile owner/runtime，原生恢复失败才进入所选后端 passthrough。保护域名结果始终独立报告。任何选择写入失败或业务回读失败都先恢复此前健康 selector，否则走同一事务恢复顺序。

若 delay 全部不可用但业务仍可达，NetFleet 不宣称“最快”并保持当前路径。测速失败不是 quota exhausted，也不能触发隐藏的第二测量方法。

调度、启动等待、运行失联和事务恢复统一由[运行与恢复](runtime-and-recovery.md)定义；
本文件只定义每轮输入与选择。配置结构由[产品对象](domain-model.md#配置解耦合同)定义。

选路事务确认新线路之后读取控制器的现存连接，仅处理能唯一归属到本出口且终点违反仅代理约束的连接。控制器按连接 UUID 关闭并回读。测速优化保留原有合规连接。

### 必要业务资格

声明必要探针的出口使用固定到已验证节点的线路。核心启动时，自动与手动地区选择器均以 REJECT 起步。测量组继续按订阅选择待测节点。选路事务把通过验证的节点写入对应订阅和地区的线路，确认身份后开放该出口；该节点失联时自动选优可重新验证其他候选。普通连接可以在当前合格路径上继续，核心不能凭通道延迟把业务移到另一条未经验证的线路。

### 候选路径隔离

必要探针通过后，设备将证据绑定到编译产物、策略、出口、订阅内容摘要、地区和具体节点。通过证据在一个选优周期后到期，明确拒绝冷却 300 秒，传输异常退避 30 秒。调度器在维护轮次复核自动出口和指定地区。设备无法观测线路背后动态更换的公网地址，服务结果以采样时刻为准。

选路使用同一 Mihomo 核心中的专用回环 HTTP 入口。监听器强制指向隐藏的探测选择器，并使用本次编译生成的独立凭据。控制器验证监听器和控制端口由同一个进程持有，按候选组读取实际叶子。必要探针失败或叶子身份变化时丢弃该候选。完成检查后，控制器提交通过的线路并回读。人工发起的 service_probe 仍通过当前在线业务规则验证实际使用路径。

### 手动保持地区

设备在选择事务中按出口 ID 持久保存用户指定的地区 ID 或直连意图。成功切回自动时清除该出口的手动意图。重新启用或应用配置时，先用编译后的授权范围核对手动选择，再按新组名恢复。地区失去授权或出口改为仅代理时，申请与现有手动选择冲突的配置会返回出口和选择原因。自动轮次不能覆盖独立保存的手动选择。

用户指定地区复用 `select` 的已授权地区选择事务：仅改变指定 capability 的可见 selector，
地区内节点仍由 Mihomo 选择；提交需真实叶子与保护探针回读，失败恢复此前健康选择。
Provider/地区和 Provider 代理组在过滤后为空时使用 `REJECT` 作为不可用终端，
不能让空组经 `DIRECT` 得到成功延迟并参与上层地区或机场竞速。地区外层与自动路径的
直连护栏继续保留：允许直连的出口在全部代理不可用时进入直连；手动指定地区不能把该退路提交为成功。
手动事务先测量指定地区各机场层的候选，再按该地区的 path probe 刷新各层当前路径，
最后回读地区 fallback 的真实叶子；不能仅测外层 fallback 就假定嵌套组已收敛。
共享地区出口的 manifest 同时携带该地区的候选身份，跟随能力按共享链回读 provider、
地区和真实叶子，不能拿自身 automatic 组名匹配上游地区路径。
某个自动 capability 处于手动地区或直连时，仅暂停该能力及其显式 `prefer_region_from` 跟随链的后台自动选优，其他独立自动根能力继续参与后台选优。
“恢复自动选优”显式恢复对应自动根及其跟随链的选优；“重新选优”遵守地区切换门槛，
较快的测量不自动构成切换理由。指定地区不受跨地区切换门槛限制。

### 配置如何保持可替换

policy 的 owner 分区固定；全局许可、能力开关和策略模式不能互相替代。自动选择只由 capability 自身的 `mode` 启用，顶层 `selection` 只提供可覆盖的默认门槛：

```json
{
  "main": {
    "enabled": true
  },
  "capabilities": {
    "standard": {
      "enabled": true,
      "mode": "automatic",
      "region_switch_margin_ms": 150,
      "leaf_switch_margin_ms": 150
    },
    "ai-compatible": {
      "enabled": false,
      "mode": "manual",
      "excluded_regions": ["hong-kong"]
    }
  },
  "selection": {
    "region_switch_margin_ms": 150,
    "leaf_switch_margin_ms": 150
  },
  "automation": {
    "enabled": true,
    "selection_interval_seconds": 1800,
    "poll_interval_seconds": 15,
    "startup_grace_seconds": 120,
    "runtime_grace_seconds": 45
  },
  "checks": {
    "provider_healthcheck_timeout_ms": 20000,
    "latency": {
      "method": "mihomo_delay",
      "url": "https://www.gstatic.com/generate_204",
      "timeout_ms": 2000,
      "expected_status": 204
    },
    "quota": {
      "source": "nikki_subscription_metadata",
      "zero_is_exhausted": true
    }
  }
}
```

`providers` 只描述稳定 provider ID、稳定命名的所选后端 subscription section、计费类型、quota metadata 映射和故障层级；cache 文件名只能由 section 派生，匿名 `@subscription[n]` 和第二个 `cache` 身份都必须拒绝。`regions`/`provider_regions` 只描述可复用的网络资源、授权关系、国旗/显示名和节点 filter；`capabilities` 描述开关、显示名、允许/排除地区及可选选择参数；顶层 `selection` 只提供默认地区和叶子切换门槛；`automation` 只提供调度开关、选择周期、轻量 readback 周期和 runtime grace；`checks` 分别声明整机场 health-check 总预算与单节点 delay 合同；`fail_open.healthcheck` 显式引用 `fail_open.probes` 作为 path/guard 运行期健康合同。换机场、开关能力、测速 URL、超时、保护 URL、健康探针映射、周期或门槛都只改 target-local policy，不改 comparator、compiler 或 adapter。门槛缺省只由 policy owner 解析：capability 覆盖、否则 `selection`、否则 150；compiler、selector 和 status 不得各自再写一份缺省。


对应源码与验证入口见[开发验证](../development/validation.md)。

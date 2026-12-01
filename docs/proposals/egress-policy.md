# 出口、服务路由与探针的统一重构设计

本文定义 NetFleet 面向破坏性重构的目标模型，用于替换当前 v0.9.51 中 `capability` / `binding` / `qualified` 双轨并存的设计。当前已发布行为仍以[产品对象](../architecture/domain-model.md)、[测量与选择](../architecture/selection.md)、[运行与恢复](../architecture/runtime-and-recovery.md)与[状态呈现](../architecture/ui-state.md)为准。完成迁移并发布后，再把成立的合同合入这些架构文档并删除本文。

## 背景与重构目标

v0.9.51 在实际运行（尤其是 Home 291 组与 Lab 选路故障复盘）中暴露出四类结构性问题：

1. **`qualified` 与原生 `fallback` 双轨分叉**：编译器只要发现某个 capability 挂有任意 `required` 探针，就跳过原生 `fallback` 与机场梯队，改为为每个 `(capability, provider, region)` 生成独立的 `已验证` `select` 组；默认三个出口都带 `required` 探针，导致全部出口退化为无 run-time fallback 的 `REJECT` 起步拓扑，并膨胀出近两百个内部组。
2. **探针挂在共享出口上产生连带误杀**：Gmail 的 IMAP/SMTP 探针挂在 `standard`（海外加速）上，单个机场封锁 465 端口就会拖垮 YouTube、Google Drive 与普通外网；Gemini 与 OpenAI 探针共同绑定在 `ai-compatible` 上，单项失败影响整条 AI 出口。
3. **对抗 Mihomo 嵌套 `URLTest` 的双重测速与单叶子盲区**：每轮选路先对机场执行 `/providers/proxies/{source}/healthcheck`，再逐组 `DELETE /proxies/{group}` 并按是否含耗尽订阅分叉调用 `/group/.../delay` 或 `/proxies/.../delay`，最后靠比对 `extra[url].history` 时间戳补齐结果。且 `url-test` 每组只暴露一个 `now` 节点，服务探针失败时无法尝试同地区同机场的次快节点。
4. **面向第三方 YAML 的 `bindings` 间接层污染核心模型**：内置 `base-v1.json` 把 AI 域名直接指向 `AI 出口`，缺少服务级对象，前端只能从规则文本倒推业务名称。

本重构采用**四层收敛模型**，彻底删除 `qualified` 特殊拓扑、嵌套组二次测速与兼容字段，使编译组数在典型 4 机场 10 地区场景下从 **291 组收敛到约 50–70 组**。

## 四层核心模型

```mermaid
flowchart LR
    S[服务目录与规则<br/>base-v2 / routing_rules] --> E[出口策略<br/>Egress Policy]
    E --> U[去重路由单元<br/>Route Unit]
    P[单次节点测速<br/>/providers/proxies] --> C[共享节点候选池<br/>region × provider × node]
    C --> G[按节点批探针与选路<br/>Selection & Probe Gate]
    U -.绑定.-> G
    G -->|特殊出口耗尽| F[上级回退出口<br/>fallback_egress: overseas]
    F -->|全链确认耗尽| T[统一终端<br/>DIRECT 直连降级]
```

| 层级 | 核心对象 | 唯一职责 | 用户界面呈现 |
| --- | --- | --- | --- |
| 第一层 | 服务目录与规则（Services） | 决定流量归属哪个服务（Gemini、OpenAI、Claude、Netflix、Disney+、Gmail、YouTube、国内媒体等），以及该服务隶属的业务分组、目标出口与启用探针 | 业务分组与具体服务清单（与 Mihomo 规则取自同一份数据） |
| 第二层 | 出口策略（Egress Policy） | 纯资源范围与策略模板：定义允许/排除的地区、订阅、节点范围、主备角色消费、人工锁定地区（`manual_region`）、切换门槛与出口回退关系（`fallback_egress`）；回退链无环且末端统一为直连 | 出口卡片（常规外网、AI 出口、流媒体）、当前模式与人工选区控制 |
| 第三层 | 去重路由单元（Route Unit） | 编译期按 `(egress_id, sorted(required_probe_ids))` 去重生成的实际 Mihomo 流量入口；共享同一签名的服务共用一个选择器，仅资格要求不同的服务独立成单元 | 默认展示出口主线路；当单项服务因资格筛选落到不同地区/节点时，在服务行展示分叉线路与证据 |
| 第四层 | 共享节点池与批探针（Node Pool & Probe Gate） | 每轮对未耗尽订阅按有界顺序逐一触发 `/providers/proxies/{source}/healthcheck`，通过调用前后 `/providers/proxies` 差量读取节点级 `extra[url]` 延迟与健康（支持部分新鲜样本即就绪与断点续测），在 ucode 中按 `provider_regions` 投影共享候选列表；对带 `required` 探针的路由单元按 `(provider, node)` 合并批次验证并锁定节点 | 订阅额度、通道延迟、各服务资格等级（`supported` / `restricted` / `unknown`）及采样时间 |

### 关键边界约定

- **业务分组（Business Group）** 仅是用户理解的展示分类（常规外网、AI、流媒体、国内直连），不参与选路，不复制选择器。
- **出口策略与路由单元解耦**：例如在 `流媒体` 出口下，用户把 `流媒体` 手动锁定为“日本”时，该约束作用于其下全部服务（Netflix 与 Disney+ 均只在“日本”内选优），但两项服务仍可因各自资格探针选到日本内的不同节点；若未锁定地区，两项服务各自在获准地区中独立选优。
- **三层回退与统一直连终点**：容灾遵循清晰的 **「特殊出口（带必填探针）→ `fallback_egress`（默认 `overseas` 海外加速，集中承担多区选优、多机场整合与 Mihomo 原生多层 `fallback`）→ `DIRECT`（直连降级）」** 三层结构：
  - AI 与流媒体出口默认声明 `fallback_egress: "overseas"`；自身必填探针候选全部确认耗尽后先移交 `overseas` 兜底（UI 标注“已回退至海外加速”），避免单点探针误杀直接掐断业务；
  - 没有显式 `fallback_egress` 的必填探针路由单元（如 `gmail`）先回退至同一出口的无探针主路由单元；
  - 只有整条回退链（含 `overseas`）的全部主备候选均**确认耗尽**（非 `unknown` 未采样）后，才切至统一终端 `DIRECT`（UI 显示“直连降级”，不计为代理健康或选优成功），并由低频调度自动尝试恢复。
- **`bindings` 降级为外部 Profile 适配层**：内置 `bundle:base-v2` 直接声明服务目录与规则；仅当 `policy_source.kind == "profile"` 导入第三方原生 Profile 时，才由适配层把外部策略组映射到出口。

## 目标业务归属（默认基线 `base-v2`）

| 业务分组 | 服务 ID（`services`） | 目标出口（`egress`） | 默认必填资格探针（`required_probes`） | 回退链与终点 |
| --- | --- | --- | --- | --- |
| 常规外网 | `youtube`、`google-drive`、`telegram`、`social`、`microsoft`、`nintendo`、`google-general`、`overseas-default` | `overseas`（海外加速） | 无（全部共享 1 个 `overseas` 主路由单元） | `overseas` → `DIRECT` |
| 常规外网 | `gmail` | `overseas`（海外加速） | `gmail-imap`、`gmail-smtp` | `gmail` → `overseas` → `DIRECT` |
| AI | `gemini` | `ai`（AI 出口） | `ai-gemini` | `gemini` → `overseas` → `DIRECT` |
| AI | `openai` | `ai`（AI 出口） | `ai-openai` | `openai` → `overseas` → `DIRECT` |
| AI | `claude` | `ai`（AI 出口） | `ai-claude`（可选，默认 `advisory` 或按实测启用） | `claude` → `overseas` → `DIRECT` |
| AI | `ai-other`（`ai-domain` 兜底） | `ai`（AI 出口） | 无（跟随 `ai` 出口主路由单元） | `ai` → `overseas` → `DIRECT` |
| 流媒体 | `disney-plus` | `streaming`（流媒体） | `disney-region` | `disney-plus` → `overseas` → `DIRECT` |
| 流媒体 | `netflix` | `streaming`（流媒体） | `netflix-region`（独立可复现判据，不借用 Disney+） | `netflix` → `overseas` → `DIRECT` |
| 国内直连 | `domestic-media`、`steam`、`xbox`、`playstation`、`apple`、`cn-direct`、`private-direct`、`tailscale-direct` | `direct`（固定直连分类） | 无（不参与海外测速） | 固定 `DIRECT` |

规则优先级继续保持“具体业务优先于泛化厂商与地域兜底”：Tailscale/管理直连 → target-local `routing_rules` → 私网 → `gemini`/`openai`/`claude`/`ai-other` → `disney-plus`/`netflix` → `youtube`/`gmail`/`google-drive` → `telegram`/`social`/游戏平台/大厂 → `google-general` → 国内媒体/CN → `overseas-default`（`geolocation-!cn` + `MATCH`）。普通外网代理服务不再提供手工 `DIRECT` 选项，直连仅在候选全部确认耗尽时由统一故障状态机触发。

## 单次测速、统一选路与批探针算法

所有代理路由单元（无论是否带 `required` 探针、无论自动还是手动锁定地区）执行同一套确定性流水线，engine 不按出口名、服务名、地区名或机场名分支：

1. **单次全量节点采样（消除嵌套 `URLTest` 竞态）**：
   - 读取各订阅配额，跳过明确 `exhausted` 的订阅（`unknown` 保持未知，不排除也不加权）。
   - 记录采样起点时间戳 `round_started_at`，并发调用每个非耗尽订阅的 `/providers/proxies/{source}/healthcheck`（仅此一次，不执行 `DELETE /proxies/{group}`，不执行 `/group/.../delay` 或 `/proxies/.../delay` 二次测速）。
   - 一次读取 `/providers/proxies`，对每个节点校验：`extra[latency_url].alive == true`、最新历史时间戳严格晚于 `round_started_at`、`delay > 0`（或满足 0ms 刷新特例）且节点类型非控制面原语。
   - 在 ucode 中按 `provider_regions` 规则与 `PSEUDO_PROXY_FILTER` 过滤，生成本轮共享节点候选池：每个元素为 `(provider_id, role, region_id, node_name, delay_ms, quota)`。
2. **按出口策略裁剪候选池**：
   - 对目标路由单元所属 `egress` 的 `scope`（`regions`、`providers`、`nodes` 的 `allow`/`exclude`/`manual_only` 取交集，显式排除优先）及人工锁定地区（`manual_region`）进行过滤。
   - 严格分层：先构造 `primary` 层候选，仅当 `primary` 层在所有获准地区均无合格节点时，再进入 `reserve` 层。
3. **地区代表与同地区多节点排序**：
   - 在当前层中，每个地区以该地区最快节点作为代表（完全同速时按已知剩余额度降序、稳定 `provider_id`、`node_name` 升序）。
   - 若处于自动模式且当前地区仍有合格代表，新地区需满足 `current_delay_ms - alternative_delay_ms >= region_switch_margin_ms`（默认 150ms）才切换地区；当前地区无合格代表或处于 `manual_region` 模式时直接比较获准地区。
   - 同地区逐节点展开：当路由单元声明了 `required_probes` 时，候选验证序列按“当前在用且通道健康的节点 → 目标地区内按延迟升序的同地区其余节点（跨主用机场）→ 次优地区节点 → 备用层节点”展开（设置总验证上限，例如单路由单元每轮最多尝试 8 个节点），彻底解决以往单节点被拒就丢弃整个地区的问题。
4. **按 `(provider, node)` 批处理隔离探针与防抖**：
   - 所有服务探针继续经独立回环监听 `NetFleet · 候选验证` 发出，不改动线上选择器。
   - 若同轮有多个路由单元（如 `gemini`、`openai`、`claude`）待测同一个 `(provider, node)`，只切换一次 `NetFleet · 候选验证`，将该节点关联的全部待测服务探针放入同一批并发执行，结果按 `(artifact_sha, policy_sha, provider_digest, service_id, provider_id, node_name, probe_version)` 独立缓存。
   - 证据三态与防抖规则：
     - `passed`：在 `selection_interval_seconds` 内有效；对当前在用节点到期复测时，先复测自身。
     - `denied`（明确地区受限页、403/1060、`reject_body_contains`）：立即淘汰该节点并进入 300s 冷却。
     - `unknown`（超时、瞬时传输错、5xx、核心重载中）：不直接清空候选或触发降级；对当前在用且通道仍健康的节点间隔 2s 重试 1 次，仍为 `unknown` 时本轮保活当前线路并标注“资格未知，等待复测”（连续 2 轮 `unknown` 后再切换其他候选）；对非在用候选进入 30s 短退避。
5. **三层回退提交与运行期容灾**：
   - 无 `required` 探针的路由单元（以 `overseas` 主干为核心）：保留 Mihomo 原生 `fallback`（当前优选 → 主用机场池 → 备用机场池 → `DIRECT` 护栏），保证控制面周期间隙内的数据面秒级容灾；手动选区时直接指向对应地区聚合 `fallback`。
   - 带 `required` 探针的路由单元（如 `gmail`、`gemini`、`openai`、`disney-plus`、`netflix`）：编译器只为每个启用订阅生成 1 个无地区过滤的共享 `select`，路由单元本身是一个扁平 `select`，成员为 `[provider_pin_slots..., fallback_egress_entry, DIRECT]`。验证通过后写入具体节点并回读确认；若自身全部主备候选确认耗尽，先切至 `fallback_egress`（默认 `overseas`，UI 标注“已回退至海外加速”），整条回退链确认耗尽后切至 `DIRECT`（直连降级），并由 `scheduler.control` 低频恢复探测。
   - 业务降级与平台恢复分离：业务级回退与 `DIRECT` 降级仅运行在健康的 Mihomo 核心内；核心崩溃、控制面失联或网关接管损坏仍由 `recovery.control` 执行 Recovery Profile 恢复或后端 passthrough 清理，两者状态在 UI 中严格分开展示。

## 编译拓扑与组数收敛估算

以 Home 典型规模（4 机场、10 地区、3 出口、6 项带 `required` 探针的服务）对比：

| 编译组类别 | v0.9.51（现状） | 新模型（目标） | 变化原因 |
| --- | --- | --- | --- |
| 可见出口与业务组 | ~20 | ~12 | 仅生成出口策略 + 独立路由单元 + 必要业务分类 |
| `已验证 · provider · region` 选择器 | ~120–180 | 0 | 彻底删除；改由路由单元直选节点或按 `(unit, provider)` 复用槽位 |
| `(provider, region)` `url-test` 候选组 | ~40–60 | 0（或仅手动选区无探针出口保留 ~10 地区聚合） | 测速直接读取 `/providers/proxies`，不再为选路生成 `url-test` 矩阵 |
| 原生 `fallback` 机场/梯队组（仅无探针出口） | ~25 | ~16 | 只有无 `required` 探针的共享出口需要运行期 `fallback` |
| 隔离探针组与直连护栏 | ~6 | ~6 | 1 个 `NetFleet · 候选验证` + 4 个订阅槽位 + 1 个直连护栏 |
| **合计 Mihomo `proxy-groups`** | **291** | **约 50–70** | 减少约 75%–80%，且新增服务不再乘数级放大组数 |

## Schema 草案（`schema_version: 3`）

### 1. 内置服务目录 `base-v2.json`（脱敏示例）

```json
{
  "bundle_version": 2,
  "id": "base-v2",
  "rule-providers": {
    "private-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/private-domain.mrs" },
    "ai-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/ai-domain.mrs" },
    "netflix-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/netflix-domain.mrs" },
    "youtube-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/youtube-domain.mrs" },
    "google-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/google-domain.mrs" },
    "cn-domain": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/cn-domain.mrs" },
    "geolocation-non-cn": { "type": "file", "behavior": "domain", "format": "mrs", "path": "./rulesets/geolocation-non-cn.mrs" }
  },
  "business_groups": [
    { "id": "overseas", "display_name": "常规外网", "display_order": 10 },
    { "id": "ai", "display_name": "AI", "display_order": 20 },
    { "id": "streaming", "display_name": "流媒体", "display_order": 30 },
    { "id": "direct", "display_name": "国内直连", "display_order": 40 }
  ],
  "services": [
    {
      "id": "tailscale-direct",
      "display_name": "Tailscale / 管理直连",
      "business_group": "direct",
      "default_egress": "direct",
      "rules": [
        "DOMAIN-SUFFIX,tailscale.com",
        "DOMAIN-SUFFIX,tailscale.io",
        "SRC-PORT,41641",
        "DST-PORT,41641",
        "DST-PORT,3478"
      ]
    },
    {
      "id": "gemini",
      "display_name": "Gemini",
      "business_group": "ai",
      "default_egress": "ai",
      "rules": [
        "DOMAIN,gemini.google.com",
        "DOMAIN,generativelanguage.googleapis.com",
        "DOMAIN,robinfrontend-pa.googleapis.com",
        "DOMAIN,signaler-pa.clients6.google.com"
      ]
    },
    {
      "id": "openai",
      "display_name": "OpenAI",
      "business_group": "ai",
      "default_egress": "ai",
      "rules": [
        "DOMAIN,chatgpt.com",
        "DOMAIN,api.openai.com"
      ]
    },
    {
      "id": "claude",
      "display_name": "Claude",
      "business_group": "ai",
      "default_egress": "ai",
      "rules": [
        "DOMAIN,claude.ai",
        "DOMAIN,api.anthropic.com"
      ]
    },
    {
      "id": "ai-other",
      "display_name": "其他 AI 服务",
      "business_group": "ai",
      "default_egress": "ai",
      "rules": ["RULE-SET,ai-domain"]
    },
    {
      "id": "disney-plus",
      "display_name": "Disney+",
      "business_group": "streaming",
      "default_egress": "streaming",
      "rules": [
        "DOMAIN-SUFFIX,disneyplus.com",
        "DOMAIN-SUFFIX,disney-plus.net",
        "DOMAIN,disney.api.edge.bamgrid.com",
        "DOMAIN,disney.playback.edge.bamgrid.com",
        "DOMAIN-SUFFIX,dssott.com",
        "DOMAIN-SUFFIX,disneystreaming.com"
      ]
    },
    {
      "id": "netflix",
      "display_name": "Netflix",
      "business_group": "streaming",
      "default_egress": "streaming",
      "rules": ["RULE-SET,netflix-domain", "RULE-SET,netflix-ip,no-resolve"]
    },
    {
      "id": "gmail",
      "display_name": "Gmail",
      "business_group": "overseas",
      "default_egress": "overseas",
      "rules": ["DOMAIN-SUFFIX,gmail.com", "DOMAIN-SUFFIX,googlemail.com", "DOMAIN,mail.google.com"]
    },
    {
      "id": "youtube",
      "display_name": "YouTube",
      "business_group": "overseas",
      "default_egress": "overseas",
      "rules": ["RULE-SET,youtube-domain"]
    },
    {
      "id": "google-general",
      "display_name": "普通 Google",
      "business_group": "overseas",
      "default_egress": "overseas",
      "rules": ["RULE-SET,google-domain"]
    },
    {
      "id": "overseas-default",
      "display_name": "其余海外流量",
      "business_group": "overseas",
      "default_egress": "overseas",
      "rules": ["RULE-SET,geolocation-non-cn", "MATCH"]
    }
  ]
}
```

### 2. Target-local Policy `schema_version: 3`（脱敏示例）

```json
{
  "schema_version": 3,
  "main": {
    "target": "example-target",
    "enabled": true
  },
  "policy_source": {
    "kind": "bundle",
    "ref": "bundle:base-v2"
  },
  "recovery_profile": {
    "ref": "subscription:provider_a"
  },
  "providers": {
    "provider_a": {
      "section": "provider_a",
      "enabled": true,
      "role": "primary",
      "billing": "subscription"
    },
    "provider_b": {
      "section": "provider_b",
      "enabled": true,
      "role": "reserve",
      "billing": "buyout"
    }
  },
  "regions": {
    "japan": { "display_name": "日本", "flag": "JP", "display_order": 10, "mode": "automatic" },
    "singapore": { "display_name": "新加坡", "flag": "SG", "display_order": 20, "mode": "automatic" },
    "united-states": { "display_name": "美国", "flag": "US", "display_order": 30, "mode": "automatic" },
    "hong-kong": { "display_name": "香港", "flag": "HK", "display_order": 40, "mode": "automatic" }
  },
  "provider_regions": {
    "provider_a": [
      { "region": "japan", "filter": "日本|JP|Tokyo|Osaka" },
      { "region": "singapore", "filter": "新加坡|SG|Singapore" }
    ],
    "provider_b": [
      { "region": "japan", "filter": "日本|JP" },
      { "region": "united-states", "filter": "美国|US" }
    ]
  },
  "egresses": {
    "overseas": {
      "display_name": "海外加速",
      "display_order": 10,
      "enabled": true,
      "mode": "automatic",
      "scope": {
        "regions": { "exclude": [] }
      },
      "region_switch_margin_ms": 150
    },
    "ai": {
      "display_name": "AI 出口",
      "display_order": 20,
      "enabled": true,
      "mode": "automatic",
      "fallback_egress": "overseas",
      "scope": {
        "regions": { "exclude": ["hong-kong"] }
      },
      "region_switch_margin_ms": 150
    },
    "streaming": {
      "display_name": "流媒体",
      "display_order": 30,
      "enabled": true,
      "mode": "automatic",
      "fallback_egress": "overseas",
      "scope": {},
      "region_switch_margin_ms": 150
    }
  },
  "service_overrides": {
    "netflix": { "egress": "streaming" }
  },
  "routing_rules": [
    { "kind": "domain_suffix", "value": "example.internal", "target": "direct" }
  ],
  "service_probes": [
    {
      "id": "gmail-imap",
      "label": "Gmail IMAP",
      "service": "gmail",
      "enabled": true,
      "mode": "required",
      "kind": "tls",
      "host": "imap.gmail.com",
      "port": 993,
      "verify_cert": true,
      "timeout_ms": 5000
    },
    {
      "id": "gmail-smtp",
      "label": "Gmail SMTP",
      "service": "gmail",
      "enabled": true,
      "mode": "required",
      "kind": "tls",
      "host": "smtp.gmail.com",
      "port": 465,
      "verify_cert": true,
      "timeout_ms": 5000
    },
    {
      "id": "ai-gemini",
      "label": "Gemini API",
      "service": "gemini",
      "enabled": true,
      "mode": "required",
      "kind": "http",
      "url": "https://generativelanguage.googleapis.com/v1beta/models?key=netfleet-probe",
      "method": "GET",
      "expected_status": 400,
      "expected_body_contains": "API_KEY_INVALID",
      "timeout_ms": 5000
    },
    {
      "id": "ai-openai",
      "label": "OpenAI API",
      "service": "openai",
      "enabled": true,
      "mode": "required",
      "kind": "http",
      "url": "https://api.openai.com/v1/models",
      "method": "GET",
      "expected_status": 401,
      "timeout_ms": 5000
    },
    {
      "id": "disney-region",
      "label": "Disney+ 地区资格",
      "service": "disney-plus",
      "enabled": true,
      "mode": "required",
      "kind": "disney_region",
      "timeout_ms": 6500
    }
  ],
  "selection": {
    "region_switch_margin_ms": 150,
    "leaf_switch_margin_ms": 150,
    "max_probe_candidates_per_unit": 8,
    "unknown_grace_rounds": 1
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
  },
  "fail_open": {
    "healthcheck": {
      "path_probe_id": "default-egress",
      "guard_probe_id": "default-egress",
      "timeout_ms": 5000,
      "interval_seconds": 300,
      "max_failed_times": 2
    },
    "probes": [
      { "id": "default-egress", "url": "https://www.cloudflare.com/robots.txt", "expected_status": 200 }
    ]
  },
  "automation": {
    "enabled": true,
    "selection_interval_seconds": 1800,
    "subscription_refresh_enabled": true,
    "subscription_refresh_interval_seconds": 43200,
    "poll_interval_seconds": 15,
    "startup_grace_seconds": 120,
    "runtime_grace_seconds": 45
  },
  "evidence": {
    "path": "/etc/opl-netfleet/evidence.json"
  }
}
```

说明：当 `policy_source.kind == "profile"` 时，额外允许可选分区 `legacy_bindings`（替代原 `bindings`），仅做外部策略组到 `egress` 的单向映射；`bundle:base-v2` 禁止携带 `legacy_bindings`。不再保留 `capabilities`、`prefer_region_from`、`proxy_only` 旧字段。

## 各插件与前端改动清单

下表按当前仓库真实模块列出破坏性重构的精确边界（同一批次删除退役实现与旧测试，不保留兼容 alias）：

| 插件 / 目录 | 涉及文件 | 具体改动 |
| --- | --- | --- |
| 内置基线 | `openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json`（新增，迁移后删 `base-v1.json`） | 定义 `business_groups` 与服务原生 `services` 清单；拆分 `gemini` / `openai` / `claude` / `ai-other`，将 `netflix` 归入 `streaming`，去掉普通外网代理服务的默认 `DIRECT` |
| `plugins/models` | `lib/policy.uc`、`lib/ordering.uc`、`lib/selector.uc`、`lib/status.uc`、`lib/evidence.uc`、`lib/activation.uc` | 1. `policy.uc`：升级为 `schema_version: 3` 校验（`egresses`、`fallback_egress` 无环链、`service_overrides`、`service_probes[].service`），删除 `capabilities`、`prefer_region_from`、`proxy_only` 与 `exhaustion_action: reject`。<br/>2. `selector.uc`：新增基于 `/providers/proxies` 的节点级过滤、地区正则归属与时间戳新鲜度校验；删除 `newer_group_success` 等嵌套组补丁。<br/>3. `status.uc` / `evidence.uc`：按 `egress -> route_unit -> services` 投影运行态、分叉线路、降级原因（`fallback_degraded` / `direct_degraded`）与服务级证据。 |
| `plugins/compilation` | `lib/compiler.uc`、`lib/control.uc` | 1. 彻底删除 `qualified` 编译分支、`已验证 · provider · region` 组生成与 `(provider, region)` 测速 `url-test` 矩阵。<br/>2. 实现 `build_route_units()`：按 `(egress_id, sorted(required_probe_ids))` 去重，生成扁平路由单元；无探针共享出口保留原生 `fallback` 机场梯队，带探针路由单元生成紧凑的 `select` 槽位与 `fallback_egress` 回退成员。<br/>3. manifest 升级为 `schema_version: 3`，记录 `egresses`（含回退链）、`route_units`、`services` 与精确规则归属。 |
| `plugins/mihomo` | `lib/latency.uc`、`lib/paths.uc`、`lib/controller.uc`、`lib/qualification.uc`、`lib/probes.uc` | 1. `latency.uc`：按有界顺序逐订阅调用 `measure_providers` 并以前后 `/providers/proxies` history 差量投影节点新鲜状态（含断点状态且解耦 `mihomo.gateway` 强依赖）；删除 `measure_groups` 与 `complete_from_fresh_history`。<br/>2. `paths.uc`：删除 `activate_preferred_choice` / `commit_qualified` 双轨逻辑、删除 `reset_candidate_groups` 与 `wait_for_candidate_provider_leaves`；统一为 `activate_route_unit()` 与回退链提交。<br/>3. `controller.uc`：`service_probes` 支持传入多个 `service_id` 对同一 `(provider, node)` 单次切换并并发跑批；`qualification_history` 键加入 `service_id` 与 `probe_version`，实现 `unknown` 重试与 1 轮宽限计数。 |
| `plugins/selection-algorithm` | `lib/algorithm.uc` | 输入改为标准化节点级候选数组；按无环 `fallback_egress` 链求解，并输出“当前健康节点优先 → 获胜地区内同地区次快节点（跨主用机场）→ 次优地区 → 备用层”的有序节点队列，删除 `prefer_region_from` 依赖图分支。 |
| `plugins/selection` | `lib/round.uc`、`lib/control.uc` | 1. `round.uc`：单轮只做一次有界逐订阅 `measure_providers` + `/providers/proxies` 差量读取，构造全出口共享的 `NodePool`，不再分叉 `has_exhausted` 路径。<br/>2. `control.uc`：按 `NodePool` 遍历所有活跃路由单元，聚合待测 `(provider, node)` 执行批探针，统一提交或按三层回退链进入 `fallback_egress` / `DIRECT` 降级，彻底移除 `withdraw` / `restore_qualified` 特判。 |
| `plugins/activation` | `lib/control.uc`、`lib/mode.uc` | 启用/热替换事务改用统一 `route_units` 初始化与回读；人工锁定地区（`manual_region`）按 `egress` 维度持久保存并下发到所属全部路由单元；保留既有 Recovery Profile 与 passthrough 平台恢复边界。 |
| `plugins/configuration` | `lib/onboarding-model.uc`、`lib/model.uc`、`lib/editor.uc` | 1. `onboarding-model.uc`：默认生成 `schema_version: 3` 与 `bundle:base-v2` 配置，默认给 `ai` 和 `streaming` 设置 `fallback_egress: "overseas"`，内置探针按 `service` 归属（`gmail`、`gemini`、`openai`、`disney-plus`）。<br/>2. `editor.uc` / `model.uc`：提供 `egresses`、`fallback_egress`、`service_overrides`、`service_probes` 的结构化编辑与 v2 → v3 迁移预览生成。 |
| `plugins/scheduler` & `plugins/status` | `plugins/scheduler/lib/control.uc`、`plugins/status/lib/control.uc` | 1. `scheduler`：当任一路由单元处于 `fallback_degraded` 或 `direct_degraded` 时，按低频退避周期触发恢复探测。<br/>2. `status`：首页投影按逻辑对象（业务分组、出口策略、服务分叉、订阅机场）计数；291→~60 的 Mihomo 内部组仅在诊断视图展开。 |
| `ui/src` & `plugins/product-ui` | `types.ts`、`config/model.ts`、`views/Tables.tsx`、`desktop/panels.tsx`、`plugins/product-ui/` | 适配 `schema_version: 3` 状态投影：首页展示业务分组与真实服务清单（含 Gemini/OpenAI/Claude、Netflix/Disney+），出口详情按服务列出各自资格等级与分叉节点，明确区分“已回退至海外加速”与“直连降级”，移除普通外网服务的手动 `DIRECT` 选项。 |
| `plugins/site-sync` & `cloud/src` | `plugins/site-sync/`、`cloud/src/{contracts,heartbeat}.ts`、`cloud/src/web/{views,inspector}.tsx` | 同步将云端心跳、`policy_summary` 与远程下发协议从 `capabilities` 升级至 `egresses`（含 `fallback_egress`）/ `route_units` / `services` 及回退/直连降级态投影，避免设备升 v3 后云端控制面不兼容。 |
| `tests/` | `compiler_contract.uc`、`service_probes_contract.uc`、`onboarding_contract.uc`、`config_contract.uc`、`egress_policy_v3_contract.uc`、`test_mvp_layout.py` 等 | 同步替换为 v3 契约测试，新增合成 fixture 覆盖：单订阅耗尽（复现 Lab 0.9.43 场景）、同地区首节点被服务拒绝后自动切同地区次快节点、单次 `unknown` 超时保活不降级、特殊出口耗尽先回退 `overseas` 及全链耗尽后直连降级与低频恢复。 |

## 落地顺序与通过条件

### 实施阶段

0. **阶段零：SSOT 冻结与基线留档**：将四层收敛模型与三层回退链先期固化入 `docs/architecture/` 作为重构唯一架构 SSOT，拉出独立开发 worktree（如 `refactor/egress-v3`），并记录 `v0.9.51` 在脱敏 4 机场 10 地区 fixture 下的编译组数与单轮请求量基线。
1. **阶段一：Schema v3 与 `base-v2` 建模**：完成 `base-v2.json`、`models.policy` 与迁移预览工具（v2 → v3 差异输出），确保规则优先级与服务归属逐条可比对。
2. **阶段二：单次节点直读测速与统一选路器**：重写 `mihomo.latency`、`selection-algorithm`、`selection.round` 与批探针逻辑，先用合成 fixture 在本地跑通全套选路与防抖测试。
3. **阶段三：编译器去重与三层回退终点**：重写 `compilation.compiler`、`mihomo.paths`、`selection.control` 与 `activation.control`，删除退役的 `base-v1.json`，完成 QEMU OpenWrt qualification 验证组数收敛与故障恢复。
4. **阶段四：全端 UI 与 Cloud 控制面适配**：更新 `status` 投影、`ui/src`、`plugins/product-ui`、`plugins/site-sync` 与 `cloud/src`，以实测数据对比同一订阅 fixture 下新旧模型的生成组数、Mihomo 请求量、选优耗时、CPU 与 RSS。
5. **阶段五：统一升版（`v0.10.0`）与分目标灰度推广**：逐目标审阅迁移预览（Netflix 归属变更、手工 `DIRECT` 移除、探针新归属、回退链变化），独立执行 `validate`/`apply`、`disable -> enable` 拓扑重编与 6 层 target-local readback，依次推进 macOS、Cloud Run、Home 与 Lab（Lab 保持 `active=false` 直到单独验证恢复）；全目标验收后删除本文。

### 通过条件

1. Netflix 与 Disney+ 同属 `流媒体` 出口，服务资格与运行证据各自独立；手动锁定 `流媒体` 地区时同时约束两项服务，两项服务仍可在该地区内选到不同节点。
2. Gmail 的 IMAP/SMTP 探针失败只影响 `gmail` 路由单元（耗尽后回退 `overseas` 主线路），YouTube、Google Drive 与普通 Google 保持共享 `overseas` 主线路不受连带淘汰。
3. Gemini、OpenAI、Claude 等 AI 服务在规则与 UI 中由同一服务目录驱动，各自探针独立归属，API 鉴权响应与客户端会话证据互不替代。
4. 单轮选路按有界顺序对非耗尽订阅执行原生 health-check 并以前后 `/providers/proxies` 差量确认新鲜样本；存在已耗尽订阅时不再走不同测速 API 分支，且服务探针失败时能继续尝试同地区同机场的次快节点。
5. 单次 `unknown` 探针异常或未采完样不会清空候选或触发降级；特殊出口全部主备候选确认耗尽后先回退 `fallback_egress`（默认 `overseas`），整条回退链确认耗尽后才进入“直连降级”，不伪装为代理健康，并支持低频自动恢复。
6. 同轮多服务复用同一候选节点时合并为单次隔离路径批探针，探针期间不改动线上选择器，人工锁定地区跨配置应用与核心重载保持。
7. 典型 4 机场 10 地区场景下编译出的 Mihomo 组数较 v0.9.51（291 组）显著收敛，且业务级降级与设备级核心恢复 / Recovery Profile 生命周期严格分离。

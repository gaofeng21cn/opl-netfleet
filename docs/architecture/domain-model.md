# 产品对象与 Owner

本文是 NetFleet 当前产品边界、核心对象、唯一 owner 和依赖方向的权威合同。测量与选择、
运行事务和公开接口分别由同目录其他文档负责。控制面模块收敛在统一 Go 常驻守护进程
`netfleetd` 的 6 个内部包（`policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`api`），
三类纯数据叶子扩展契约由[模块与叶子扩展](extensions.md)定义；本文定义产品对象、运行模型与 owner 边界。

## 后端与订阅归属

后端选择明确且排他，同一运行输入只由一个订阅 owner 下载、校验和保存。平台负责将
配置位置、Profile 引用与缓存映射到共享接口，不能因路径不同复制业务规则。来源编辑
与运行应用分别由订阅事务和共享刷新事务负责；当前后端标识与 namespace 见
[OpenWrt](../platform/openwrt.md#后端与订阅命名空间)和[macOS](../platform/macos.md)。

订阅的稳定身份是后端 UCI section/id；同一机场允许多个 section，各自拥有独立 URL、缓存、额度、刷新记录和 policy 引用。`name` 是机场提供方名称，`alias` 是本机可选账户备注，显示名为“机场名称 · 账户备注”（无备注时保持机场名称）。`alias` 只用于本机辨识，不进入下载身份、缓存身份、额度、排序或选优；修改它不触发刷新或核心重载。每月流量重置日归 SubscriptionOwner 的订阅元信息：原生订阅 `quota_reset_day` 为可选 1–31 的整数，显式 `null` 清空、省略保留已有值；认证订阅管理可读写，状态只投影 quota 的 `reset_day` 与 `reset_day_source: manual`。当前标准 `Subscription-Userinfo` 没有可靠月重置日，不能从到期日、URL 或机场名称推算。该字段不进入 policy、下载身份或测速统计身份，保存不下载、不重编译、不重载；订阅刷新保留手工值。它只作套餐参考，不按日期清零用量、解除耗尽或改变可用性；月末日期的实际结算以机场为准。买断制不显示月重置日，未设置不作告警。

## 产品定位

NetFleet 由静态编译的跨平台 Go 控制面常驻进程 `netfleetd` 与极薄平台适配层构成，提供跨机场、跨地区的策略、订阅、配置、诊断和运行管理。OpenWrt 与 macOS 共用同一套 `policy`、`compiler`、`prober`、`reconciler`、`subscriptions` 与 `api` 实现；平台后端与网关只负责各自系统原语，不以核心自身能力冒充完成了接管与恢复。当前后端选择、迁移和平台范围见[平台实现](../platform/README.md)。

## 扁平三类分组模型与使用逻辑

Mihomo 退化为纯哑数据面，只负责规则执行、订阅节点加载与连接转发；`netfleetd` 控制面按**所见即所得的三类分组与 1:1 扁平选路模型**（固定直连 / 特殊规则分组 / 海外加速 → 1:1 出口策略组 → 共享节点池与批探针）组织跨 provider/地区资源与原子编译、热重载、选路及故障恢复事务。平台适配层与 UI 不另写一套流量分类、测速或选择算法。

| 模型层级 | 核心对象 | 唯一职责 |
| --- | --- | --- |
| 第一层 | 业务归类与服务规则（Services） | 按三大直观分组（`direct` 固定直连、`special` 特殊规则、`overseas` 海外加速）声明流量归属（如 Gemini、OpenAI、Claude、Gmail、Disney+、Netflix、GitHub、Apple、Microsoft、Steam/Xbox/PS/Switch 等），绑定默认出口及所需 `probes.v1` 探针 |
| 第二层 | 出口分组策略（Egress Policy） | 纯资源范围与策略模板：定义启用开关、允许/排除地区、订阅/节点范围、主备角色、人工锁定地区（`manual_region`）、切换门槛与回退出口（`fallback_egress`）；回退链无环且末端统一为 `DIRECT` |
| 第三层 | 1:1 扁平路由单元（Route Unit） | 编译期**严格按 1 个已启用 `egress` = 1 个扁平 Mihomo `select` 策略组（直接命名为 `eg.DisplayName`，废除 `· 优选` 嵌套与组内暗箱分叉）= 1 个 `RouteUnit`** 生成，聚合该出口直接归属服务的全部 `required` 探针作为整组准入门槛 |
| 第四层 | 共享节点池与批探针（Node Pool & Probe Gate） | `prober` 令牌桶限流并发调用 Mihomo 单节点 `GET /proxies/{name}/delay`，结果流式写入内存节点池支持无探针主干 `Early Commit`，经固定 `K` 个（默认 2 个）独立回环槽位并发执行 `(provider, node)` 批探针筛选同时满足该组所有必填探针的节点，并将最终最优节点直接写入该组唯一 `select` 选择器 |

`egress` 是 policy 中的可组合出口策略单元，与提供代码和服务的功能插件分别建模。`main.enabled` 是全局启用许可；每个 `egress` 独立声明 `enabled`、`manual|automatic`、资源范围 `scope`、可选 `fallback_egress` 与切换门槛；可选 `display_order` 只控制 Profile/status 的显示顺序，同值时按稳定 ID 排序，不能影响选路。**三类业务分组（Business Group：`overseas`、`special`、`direct`）**只用于用户认知分类，不单独创建冗余选择器。

出口策略与可见代理组严格 **1:1 对齐、彻底所见即所得**：UI 与 Zashboard 展示的每个已启用出口只对应唯一 1 个选路器与唯一 1 条当前真实节点链路；不再存在组内隐藏分叉，同一出口下的全部服务共用同一条选定节点。若业务需要不同选路或独立解锁（例如需要同时验证又不想互相等价替换），即配置为显式可开关的独立 `egress`（如 `gemini`、`openai`、`claude`、`gmail`、`disney`、`netflix`）：开启即显示为一行并独占 1 个扁平策略组，关闭即从主列表隐退、所属探针自动休眠、流量沿 `fallback_egress` 自动并入 `overseas`（海外加速）。容灾采用清晰的三层回退链：**特殊规则出口 → `fallback_egress`（默认 `overseas` 海外加速总兜底）→ `DIRECT`（全机场确认断网时的直连降级）**。只有在候选均已确认不可用时才自动切至上级回退出口或 `DIRECT`（不计为代理健康或选优成功），候选未采完样或探针为 `unknown` 时不得判为耗尽。该行为完全由策略数据决定，engine 不按出口名、服务名、地区名或机场名分支。全局关闭时允许全部 `egress` 关闭并保留配置；全局允许启用时至少要保留 `overseas`（海外加速）开启。Fail-Open、activation 和 backend 由共享功能服务提供；接管、退出和恢复所需的服务依赖必须完整，插件替换或卸载先完成资源交接。

`policy_source`、`recovery_profile`、`platform.json` 与 provider role 是四个独立 owner 边界：`policy_source` 只决定正常编译所读取的服务目录、规则与外部 Profile 输入；`recovery_profile` 只决定 NetFleet 关闭、事务失败或用户手工切回时由所选后端完整恢复的原生 Profile；平台声明只描述本平台支持的接入、监听与运行参数；provider role 只决定 NetFleet Profile active 时的主用/备用机场层级。`kind=bundle` 从平台提供的 Policy Source 存储位置读取服务原生的机场无关 JSON 基线（`bundle:base-v2`），`kind=profile` 仍可只读引用完整所选后端 Profile 并通过 `legacy_bindings` 适配外部策略组；两者共用同一个 compiler、manifest、activation 和 status 路径。恢复 Profile 可以与某个 provider 使用同一个机场，但二者不能互相冒充，也不能复制该机场的节点、DNS 或订阅字节。每个 target 只能选择一份已经独立验证过规则、DNS、保护业务和可用额度的恢复 Profile；机场计费属性不能替代独立验收，也不允许影响 active Profile 的可见策略组或自动排序。

每轮选路由常驻 `prober` 触发：按全局并发与单订阅令牌桶速率调用 Mihomo `GET /proxies/{name}/delay` 并将新鲜可用样本实时流式写入内存态共享节点池（允许无必填探针出口在首个合格样本到达后 `Early Commit`，再在有界预算内继续采样）；所有路由单元共用同一内存池，按 `(provider, node)` 合并待测服务探针并通过固定 `K` 个（默认 2 个）独立探测监听器槽位并发实测后直接原子写入 `ru.Group` selector。长耗时网络 I/O（订阅刷新、节点/业务探针、编译重载）与控制面内存态读写解耦：由后台互斥通道 `bgMu` 串行化慢事务，短状态读、配置查验与 `disable` 仅短暂持用状态锁并通过原子运行代际校验与后台周期取消防止过时结果提交，而不扼杀常驻事件循环。所有写入、热重载（`PUT /configs?force=true`）、protected probes、服务探针与失败恢复均经过 `netfleetd` 统一队列与 `reconciler`。内部调度周期直接运行在 `netfleetd` 内存事件循环内，负责到期选优、45 秒活动节点健康巡检、回退链低频恢复与进程失联检测。

模块与策略只通过 policy 组合：全局开关不改变 `egress` 配置；`egress` 开关不改变 provider/region 资源；`manual|automatic` 决定是否参与周期地区选优，不改变资源事实；provider `role` 只决定主用/备用层级；`region_switch_margin_ms` 与 `leaf_switch_margin_ms` 可由 `egress` 覆盖全局默认。不再存在 `capabilities`、`prefer_region_from`、`proxy_only` 与 `qualified` 双轨字段。

首次设置、编译、启用、退出与 supervisor 的完整顺序由[运行与恢复](runtime-and-recovery.md)维护；
候选测量、地区门槛与同轮批探针选择由[选择合同](selection.md)维护。

## 硬下限

1. 默认无副作用：安装 package 和首次发现预览不改变所选后端当前 Profile、selector 或平台网络接入；只有用户确认“一键接管”或显式 deployment action 才可进入 activation 事务。
2. 显式启用：只有用户确认 enable 后，所选后端才能切到 NetFleet 派生 Profile。
3. 上游先决条件：enable 在切换 Profile 前必须确认所选平台上游可用；上游不可用时保持原 Profile，不触碰当前后端。
4. 原生退路：disable 不依赖 NetFleet supervisor。
5. 安全卸载：增强层退出优先恢复原始 Profile，失败才进入已验证且持久的 passthrough；卸载原生核心包则必须停止核心并清理其网络接管。不能证明安全终点时拒绝卸载。
6. 生命周期 owner 唯一：所选平台后端持有进程和接管资源，不能让两个后端同时接管网络。
7. 单一控制面：每项状态和 mutation 只有一个 owner，不建立第二套事实、后台投影或恢复循环。
8. 远程可恢复边界：NetFleet 的开发、部署、验收和故障恢复都不包含设备 `reboot`、`poweroff`、`sysupgrade`、固件写入或任何依赖现场/OOB 才能撤销的动作。软件路径无法恢复管理面时必须停止并返回 `needs_local_recovery`，不能把物理操作当成部署步骤。

## Owner

下表定义业务与接口责任，不表示每个平台都开放全部服务；实际组合与平台专属设置、迁移入口见[平台实现](../platform/README.md)。

| Owner | 唯一责任 |
| --- | --- |
| Policy Source | 提供服务目录、流量分类、首条命中规则顺序及外部 Profile 原语；内置 `bundle:base-v2` 使用锁定 MRS 做服务级分类，但不声明普通 DNS；`kind=profile` 保留原 Profile 规则和 DNS，节点 DNS 按[编译合同](runtime-and-recovery.md)叠加订阅声明；只作为 compiler 输入 |
| Recovery Profile | NetFleet 关闭、事务失败和进程级恢复时由所选后端选择的完整原始 Profile；不参与正常选优 |
| Platform declaration | 声明本平台可配置的运行与接入参数，由平台 owner 校验、快照、应用和回读，业务模型不生成系统网络规则 |
| Ruleset lock | 公共 `rulesets.lock.json` 锁定上游 commit、URL、格式、大小、SHA-256 和许可证；提供内置 Policy Source 已引用的业务、地域和私网 MRS，不拥有规则顺序或自动更新 |
| Runtime backend | `platform.runtime` 解析后端身份与 namespace；`mihomo.backend` 统一 Profile、服务和运行回读。具体资源监督、网络接管和更新交接由平台实现 |
| Subscription owner | `subscriptions` 包持有原生订阅的私有编辑、验证下载、有效缓存、元数据与历史记录；运行中应用统一交由 `reconciler` 热重载 |
| Mihomo | 纯哑数据面：节点连接、单节点 `/delay` 执行通道、无探针主干原生 `fallback` 与规则转发 |
| prober | `core/internal/prober` 持有内存健康表，按令牌桶限流并发触发 `GET /proxies/{name}/delay` 与 `K` 槽位隔离服务探针批测，不持久化中间锁文件 |
| quota adapter | 只读所选后端的 subscription metadata，输出 `available|exhausted|unknown` 和可选剩余量 |
| compiler / policy | `core/internal/policy` 与 `core/internal/compiler` 执行强类型校验与无副作用编译，为每个已启用出口严格生成 1 个扁平 `select` 路由单元，仅在必要前缀处叠加 `override.additional-prefix`；组名直接使用出口 `display_name` |
| 平台能力提供者 | OpenWrt 适配层（`platform/openwrt`）复用 procd/UCI/Nikki GPLv3 网关模板及薄 `rpcd` socket 转发；macOS 适配层（`platform/macos`）持有本机路径、钥匙串与 helper IPC，不复制算法 |
| API 与配置写队列 | `core/internal/api` 提供 Control API v1（`/v1/*`），将配置编辑、v2→v3 迁移、网络接入、备份恢复、Zashboard 管理与云同步请求统一路由到 `reconciler` 单写入队列 |
| NetFleet UI / Cloud | 仅消费 Control API v1 投影与受限写动作的只读展示面与外部控制端，不持有第二份算法或可写配置源 |

依赖只能向下流动，不能由投影反向写入事实：

```text
PolicySource + target-local config + selected subscription cache
    -> compilation.control / compilation.compiler
    -> staged Profile + manifest (egresses / route_units / services)
    -> activation.control <- scheduler.control <- supervisor / kernel
    -> selected backend Profile
    -> Mihomo current state
    <- status/UI read-only projection

RecoveryProfileRef
    -> recovery.control <- activation / selection / scheduler
    -> selected backend Recovery Profile (cleanup only if recovery fails)
```

解耦规则如下：Policy Source 只提供服务目录、规则或外部 Profile 输入；Recovery Profile 只负责原生恢复；`legacy_bindings` 仅在外部 `kind=profile` 模式下把外部策略组单向映射到 `egress`；`egress` 只负责开关、资源范围、手动选区、切换门槛和回退链；`route_unit` 由 `compiler` 按 **1 个已启用 `egress` = 1 个扁平路由单元**自动生成；region/provider 是全部出口复用的网络资源；provider 只引用所选后端的 subscription section；`prober` 负责限流并发节点采样与独立槽位批探针；`reconciler` 统一协调启停、热重载（`PUT /configs?force=true`）与故障恢复。所有配置、订阅、编译、激活、选择和恢复事务共用 `netfleetd` 单写入锁。UI/Cloud/transport 只通过 Control API v1 投影和转发命令。非 owner 模块不得维护第二份可刷新的订阅事实、私自改写 DNS/nft/路由或从 runtime snapshot 反向修改配置。

### 格式与解析边界

NetFleet 自有 policy、platform、probes（`probes.v1`）、ruleset lock、evidence、manifest 与生成 artifact 均统一使用 JSON，核心编译链路已彻底移除运行时外部 `yq` 进程依赖。仅面向少数第三方纯 YAML 外部 Profile（`kind=profile`）或原始订阅解析时，由 Go `subscriptions`/`policy` 包按只读方式安全解码所需结构，禁止原地修改输入文档或将其作为第二配置源。Mihomo 直接加载生成的 JSON artifact 并执行 `mihomo -t` 校验。

## 最小对象

### PolicySource

正常编译策略的唯一输入。Schema v3 接受互斥的 `{"kind":"bundle","ref":"bundle:<stable-id>"}` 与 Profile 输入 `{"kind":"profile","ref":"subscription:...|file:..."}`。内置 `bundle:base-v2` 是随包安装的机场无关服务原生目录，声明 `rule-providers`、`business_groups` 与有序 `services`（每项服务包含 `id`、`display_name`、`business_group`、`default_egress` 与 `rules`），不包含机场节点、订阅或秘密；`kind=profile` 只读所选后端的原始 Profile。两种输入共用同一个 compiler，manifest 分别绑定 kind、ref 和 digest。

内置 `base-v2` 支持 `main.tailscale_bypass`（默认 `true`）双层直连例外：在海外分流前通过 `tailscale-direct` 服务将 Tailscale 控制/中继域名（`tailscale.com`、`tailscale.io`、`ts.net`）、STUN 目标端口 `3478`、Peer Relay UDP 源/目标端口 `40000` 以及默认 WireGuard UDP 源/目标端口 `41641` 交给 `DIRECT`；同时 OpenWrt nftables TPROXY 层免劫持 `udp sport { 40000, 41641 }`、`udp dport { 3478, 40000, 41641 }`、`100.64.0.0/10`、`cgroup services/tailscale` 与 `DSCP 4`。若 `main.tailscale_bypass` 显式设为 `false`，则跳过 `tailscale-direct` 规则与 UDP 端口绕过（仍保留 RFC 6598 私网段保护）。此外，OpenWrt 平台还会把策略 `routing_rules` 中 `kind: "ip_cidr"` 且 `target: "direct"` 的 IPv4/IPv6 网段同步至内核绕过集合（`direct_bypass_ip` / `direct_bypass_ip6`），使自建固定 IP 服务的 TCP/UDP 流量直接跳过用户态 TProxy 劫持。这只防止网络覆盖层的控制、固定直连节点和 NAT 打洞流量绕道机场，不承诺对称 NAT 下一定建立直连；设备若修改为非常规监听端口，目标私有配置仍需同步声明对应的直连例外。

新建订阅驱动的配置由共享 `configuration.onboarding-model` 使用内置 `bundle:base-v2` 草拟，订阅仅贡献节点、地区和额度。默认按三大直观类别建立标准出口组合：**总兜底 `overseas`（海外加速，常开）** + **6 个按需开启的特殊规则分组**（`gemini` `Gemini` 默认开、`openai` `OpenAI` 默认开、`claude` `Claude` 预备默认关、`gmail` `Gmail` 默认开、`disney` `Disney+` 默认开、`netflix` `Netflix` 预备默认关），全部特殊规则分组默认声明 `fallback_egress: "overseas"`；任意出口回退链全部确认耗尽后统一自动直连。**未激活分组自动合并机制**：当任意特殊规则分组设置 `enabled: false` 时，编译器不为其生成独立策略组与路由单元，其下属必填探针保持休眠，所有指向该未启用出口的内置服务与自定义规则顺着无环 `fallback_egress` 链自动折叠并入首个已启用出口（默认为 `overseas` 海外加速），绝不静默落入 `DIRECT` 且不把休眠探针带入 `overseas`（仅显式声明 `target: "direct"` 或无任何可用代理出口时才走 `DIRECT`）。当前三类业务分组与标准服务归属如下：

- **海外加速（`overseas`，常开总兜底）**：承接 **GitHub**（内置锁定 `github-domain` MRS）、**Nintendo Switch**（内置锁定 `nintendo-domain` MRS）、**Steam 商店与社区**（`steam-domain`）、`youtube`、`google-drive`、`telegram`、`social`、`google-general`、`overseas-default` 及所有已关闭特殊规则分组的折叠流量；默认无必填门禁探针，专精最低延迟，可挂载自定义观测探针（如 `opl-gateway` `advisory`）。
- **特殊规则（`special`，按分组独立开启、1:1 扁平选路）**：
  - `gemini`（默认开启，默认排除香港/澳门/俄罗斯）：承接 `gemini` 服务（覆盖 Gemini、DeepMind、Jules、Labs 等域名及 `gemini-domain`），必填 `ai-gemini`；
  - `openai`（默认开启，默认排除香港/澳门/俄罗斯）：承接 `openai`（含 Copilot `githubcopilot.com`、Sora、Chat.com、LiveKit 域名）与 `ai-other`（`ai-domain`，关闭 `openai` 时自动折回 `overseas`）服务，必填 `ai-openai` + 观测 `ai-openai-web`；
  - `claude`（默认关闭预备，启用时默认排除香港/澳门/俄罗斯）：承接 `claude` 服务（`claude.ai`、`claude.com`、`claudeusercontent.com`、`anthropic.com` 与 `anthropic-domain`），启用后必填 `ai-claude`；
  - `gmail`（默认开启，全地区）：承接 `gmail` 服务，必填 `gmail-imap` + `gmail-smtp`（双探针 AND 门禁）；
  - `disney`（默认开启，全地区）：承接 `disney-plus` 服务（覆盖 `disneyplus.com`、`disney-plus.net`、`bamgrid.com`、`registerdisney.go.com`、`dssott.com`、`disneystreaming.com` 与 `disney-domain`），必填 `disney-region` 三步播放解锁探针；
  - `netflix`（默认关闭预备，全地区）：承接 `netflix` 服务，启用后必填 `netflix-region`。
- **固定直连（`direct`）**：`tailscale-direct`、`private-direct`、`domestic-media`、`cn-direct` 与游戏下载 CDN（`xbox-cdn`、`steam-cdn` 含 `steam-cn-domain` 与国内下载节点、`game-cdn`）固定直连；**`apple`（统一承接 App Store、Siri、iCloud、Apple Intelligence 与系统更新）、`microsoft`（不含 GitHub 与 Copilot）、`xbox`、`playstation`** 默认整体直连，避免大文件游戏下载与系统更新消耗代理流量，并可在云端或本地通过 `service_overrides` 按需一键切至 `overseas`（同生态下载子服务自动继承父生态覆写）。所有归属 `DIRECT` 出口的服务与卡片由编译器严格按路由派生国内 DoH 解析，严禁将 `geolocation-non-cn` 或直连规则集放入海外 DNS `nameserver-policy`。

切换已有策略到内置基线是显式配置操作，保留 provider、地区映射、自动化、恢复引用及未知字段；只替换策略来源、服务覆写与默认出口定义，并在提交前验证编译。订阅增删和刷新不能触发这项切换。

### RecoveryProfileRef

用户明确选择并独立验证的完整原始 Profile。它只用于 enable 前置身份、事务回滚、disable、supervisor recover 和手工原生恢复，不参与正常编译、机场选优或出口/服务资格。

### ProviderRef

一个稳定 ID 指向所选后端的 subscription section，并声明计费类型 `subscription` 或 `buyout`。故障层级 `primary` 或 `reserve` 与计费类型分开；故障层级只决定明确的候选分层顺序，不是正常速度排序的权重。计费类型不参与 comparator；同速 tie-break 读取已知剩余量与稳定身份，详见[选择合同](selection.md)。剩余流量和到期状态只从所选后端的 subscription metadata 读取，不写回 policy。selection/compiler 不识别机场品牌、不下载订阅，也不保存 URL、token 或节点副本；私有输入由唯一订阅 owner 持有。

### EgressPolicy 与 RouteUnit

`egress` 是通用的纯资源范围与策略模板对象，声明稳定 ID、`display_name`、纯展示 `display_order`、`enabled`、`mode`（`automatic|manual`）、资源范围 `scope`（地区、订阅与节点允许/排除）、可选 `fallback_egress`（指向另一个已启用出口，构成无环回退链，末端固定为直连）和可选切换门槛覆盖；engine 只按配置遍历回退链，不按 ID 分支。只有出口资源范围或策略语义不同且现有出口无法表达时，才增加 `egress` 配置；增加配置不需要新增代码模块。

`route_unit` 不是用户手写配置，而是编译器严格按 **1 个已启用 `egress` = 1 个扁平 `select` 策略组（直接名为 `eg.DisplayName`）= 1 个 `RouteUnit`（`stableRouteID(eid, nil)`）** 自动生成，不再因必填探针不同而在同一出口内隐藏分叉，也不生成 `· 优选` 外壳组。直接归属该出口的服务所启用的全部 `required` 探针取并集构成该出口的准入门槛（AND 门禁）；被关闭的特殊分组虽然把流量折叠进 `overseas`，但**不把自身探针带入 `overseas`**。所有路由单元共用同一个节点池与选路事务，候选全部确认耗尽后按所属出口的 `fallback_egress` 逐级回退并最终落入 `DIRECT`。

### LegacyBindings（仅外部 Profile 模式）

仅当 `policy_source.kind == "profile"` 导入第三方原生 Profile 时，允许可选分区 `legacy_bindings` 将外部策略组的精确名称单向映射到目标 `egress`；`bundle:base-v2` 禁止携带 `legacy_bindings`。不存在按组名猜测或机场硬编码。

### RegionPolicy

地区和 `provider_regions` 映射是出口无关的共享网络资源；各 `egress` 通过 `scope.regions` 复用它们。地区只标为 `automatic` 或 `manual_only`，并可用纯展示的 `display_order` 固定展示顺序；它不持有出口或服务引用。`display_order` 同值或缺失时按稳定 ID 排序，不能影响选路。未声明或未获授权地区不得进入 `automatic`。

### 配置解耦合同（`schema_version: 3`）

target-local 配置只保留下列 owner 分区：

- `schema_version`：固定为 `3`；
- `main`：`target`、`enabled`、`block_proxy_quic`（默认 `true`）、`tailscale_bypass`（默认 `true`）、`direct_cdn_opt`（默认 `true`，控制直连下载 CDN 优选引擎总开关）及可选设备级 `exclude_protocols`（按协议名排除节点，如在蜂窝/5G CPE 链路排除 `hysteria2`；Cloud `FleetPolicy` 同步保留设备本地该列表）；
- `policy_source`：优先使用 `kind=bundle` 与 `ref: "bundle:base-v2"`；也可使用 `kind=profile` 及所选后端 Profile `ref`；
- `recovery_profile`：独立的所选后端 Profile `ref`；
- `providers`：稳定 ID、所选后端 subscription section、`subscription|buyout` 计费类型、enabled，以及必需的 `primary|reserve` 故障层级；
- `regions`：稳定 region ID、显示名、可选国旗、纯展示 `display_order` 和 `automatic|manual_only`；
- `provider_regions`：provider 到 region 的显式 filter mapping；
- `egresses`：出口策略映射，每项声明 `display_name`、`display_order`、`enabled`、`mode`（`automatic|manual`）、可选临时接管标记 `temporary` 与到期时间戳 `expires_at`、可选 `scope`（对地区、订阅和订阅内节点分别设置 `allow`、`exclude`、`manual_only` 列表，维度间取交集，显式排除优先，手动选择同样受其约束）、可选 `fallback_egress`（引用另一个已启用出口，回退链必须无环且最终以直连结束，不接受 `REJECT` 终点）和可选切换门槛覆盖；
- `service_overrides`：通用业务卡片（Service Cards）的持久化状态覆写，支持自定义默认归属底座 `base_trunk`（`"direct" | "overseas"`，未设置时沿用内置出厂预设）、独立出口绑定 `egress` 或强制直连 `target: "direct"`、单生态直连逃生模式 `direct_mode`（`"smart" | "plain"`，默认 `"smart"`；`"plain"` 跳过 302 与 IP 优选仅走默认国内 DNS）、临时 TTL 接管标记 `temporary` / `expires_at`（后台每 15 秒自动到期回收归位）以及内置卡片补充规则 `extra_rules`；同一 `ecosystem` 下的下载子服务（如 `xbox-cdn`、`steam-cdn`）自动继承父生态卡片覆写；
- `custom_services`：可选的自建通用业务卡片列表（声明稳定 `id`、`display_name`、默认归属底座 `base_trunk` 与非空 `domain_suffix` / `ip_cidr` 规则列表），编译期按优先级排在系统防失联护栏之后、大范围内置集合之前，且与内置业务卡片共享同一套三态激活（跟随底座 / 临时接管 TTL / 常驻独立选路）与内核直连 CIDR 旁路同步；
- `legacy_bindings`：仅 `policy_source.kind == "profile"` 允许的可选外部策略组到 `egress` 单向映射；
- `routing_rules`：可选的有序 target-local 规则，`kind` 为 `domain_suffix` 或 `ip_cidr`，`value` 为域名后缀或 IPv4/IPv6 网络前缀；目标二选一：`egress` 引用已启用出口，或 `target:"direct"` 表示直连且不得同时携带 `egress`。地址由平台 IP 解析器校验，CIDR 必须没有主机位，IPv6 规范化后判重。compiler 只将规则投影到生成 Profile，不写入后端全局 mixin，也不改变 Recovery Profile；
- `selection`：`region_switch_margin_ms: 150`、`leaf_switch_margin_ms: 150`、`max_probe_candidates_per_unit: 8` 和 `unknown_grace_rounds: 1` 默认值，不拥有模式；
- `automation`：`scheduler.control` 的选择开关、选择周期、订阅刷新开关与周期、轻量状态周期和 runtime grace；
- `checks`：整机场 `provider_healthcheck_timeout_ms`、Mihomo 节点级 `latency` 与 `quota` 适配合同；
- `evidence`：唯一固定路径，仅保存有界显示证据；
- `fail_open`：protected probe 列表，以及 path/guard probe ID、timeout、interval 和失败次数组成的 Mihomo fallback healthcheck；
- `service_probes`：可选的有序业务实测探针列表（最多 16 项），声明 `id`、`label`、`service`（绑定具体服务 ID，而非整个出口）、`enabled`、`mode`（`required|advisory`）、`kind`（`http|tls|ssh|disney_region|netflix_region|builtin`）及 `timeout_ms`；`http` 声明 `url`、`method`（`GET|HEAD`）、`expected_status`（单状态码或非空状态码数组）及可选正文包含/排斥匹配；`tls` 声明 `host`、`port`、可选 `sni` 与 `verify_cert`；`ssh` 声明 `host` 与 `port`（默认 `22`），通过隔离本地代理隧道执行 RFC 4253 SSH 横幅交换校验；`builtin` 按稳定 `id` 轻量覆写内置探针的 `enabled`、`mode`、`timeout_ms` 与 `label`，无需重复内置步骤定义。`disney_region` 与 `netflix_region` 各自采用独立可复现的服务端判据，互不借用，仅保存资格（`supported|restricted|unknown`）、服务端地区码与耗时。探针通过隔离本地代理隧道检验服务与协议真实可用性，不进入 Mihomo fallback 或速度排序。

不创建 `ProviderBinding` 与 `ProviderPolicy` 两套存储，不提交订阅 URL、token、节点、resolver 或完整配置。跨设备安装所需的订阅凭据、target-local `routing_rules`、provider bootstrap DNS mixin 和 `platform.json` 属于用户私有 OPL Instance 所生成的 deployment bundle；只有稳定 section ID 被 policy 引用。deployment bundle 中的 mixin 只投影确有设备证据的 provider 入口 DNS 例外，不能重新拥有规则、策略组或全局平台值；设备独立网络 owner 的高级配置则按[管理合同](management.md)持有本平台私有覆写，不能回写为业务 policy；platform 不是 engine 配置，也不能成为算法分支。未知服务、未知出口、歧义引用和未授权地区必须在 compile 阶段拒绝或排除；地区排除由 `egress.scope` 决定。provider source、生成文件和运行快照留在设备私有 state，Git 只保存脱敏合同、机场无关规则与真正被 caller 消费的实现。

设备配置 owner 可以通过结构化请求增删上述 policy 中的 `providers`、`regions`、`egresses`、`service_overrides`、`service_probes` 和 `routing_rules`（外部 Profile 模式下另含 `legacy_bindings`），但只能引用设备已经存在的稳定 subscription、共享地区目录及当前 Policy Source 已声明的服务或策略组。provider ID 使用 subscription section；自动发现与高级编辑共用同一个地区目录和 filter owner，浏览器不能创建正则或节点副本。该能力只把单设备的 policy 结构从 private renderer 迁入 target-local owner，不改变订阅 owner、mixin、platform 或 Mihomo 的责任。

原生网络声明与本地配置文件属于独立管理对象，不增加 policy 分区。network owner 的受限
表单修改当前平台网络 owner 已消费的配置；maintenance owner 管理私有 Profile 和备份。
二者都不能把运行快照变成另一份配置源，也不能通过任意配置编辑绕过已选后端的
安全边界。详细对象、文件范围和恢复合同统一见[设备独立管理](management.md)。

### CompiledProfile

同批生成的 JSON 与无秘密 manifest（`schema_version: 3`）：

- `staged`：已验证但未控制数据面；
- `active`：所选后端当前 Profile 精确指向该 artifact，且 manifest 身份一致。

唯一内部 artifact 为所选后端根目录下的 `profiles/opl-netfleet/mvp.json`，manifest 同目录。`profiles/OPL-NetFleet.json -> opl-netfleet/mvp.json` 是稳定相对软链接；运行 owner 使用 `file:OPL-NetFleet.json`。根目录由平台 paths 提供，引用语义和生成算法相同。该链接不复制配置或 manifest；同名普通文件、错误目标或其他 owner 的软链接必须在写 artifact 前拒绝。编译期同时过滤 `main.exclude_protocols` 指定的节点协议，并剥离 `hysteria2` 节点携带的 `up`/`down` 预设速率字段，使 Mihomo 默认走自适应 BBR 拥塞控制而非订阅硬编码的 Brutal 速率。

独立 compile 仅在 NetFleet Profile 非 active 时执行；运行中的配置应用与订阅刷新在同一 mutation 锁内保存旧运行状态后允许编译候选并直接切换，详见[运行与恢复](runtime-and-recovery.md#activation)。

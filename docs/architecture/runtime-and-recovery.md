# 运行、激活与故障恢复

本文是 compiler、热重载、`reconciler` 事务、内置调度与四级 Fail-Open 恢复顺序的
权威合同。对象身份见[产品对象与 Owner](domain-model.md)，选择规则见
[测量、资格与选择](selection.md)。叶子数据扩展契约由
[模块与叶子扩展](extensions.md)负责；下文的周期检查直接运行在常驻 `netfleetd` 控制面内。

## 用户运行模式

业务模式与网络接入分别表达。业务模式包括：直连（停止代理与调度，回读自身接管已清理）、
Mihomo 原生代理（运行独立原生 Profile，退出增强调度）、NetFleet 增强代理（使用已编译
Profile 和共享选优）。具体标识、系统入口与接入方式归各平台实现。
状态来自实际 Profile、核心、controller、网络清理和调度结果；不满足条件时显示未确认。
原生代理保留当前健康的非 NetFleet Profile，按需恢复 Recovery Profile；停止代理不能
依赖增强 policy 完整性。`disable` 表示退出增强并恢复原生 Profile，不等于停止整个代理。

首次设置不得覆盖已有配置或运行 owner；迁移必须明确交接、绑定新鲜输入并保留恢复路径。
[OpenWrt 的网关与迁移](../platform/openwrt.md#运行后端网关与迁移)和
[macOS 的订阅准备](../platform/macos.md#订阅来源事务)分别实现这些约束。

## 唯一纵向链

```text
target-local policy
  + PolicySource
  + selected subscription cache
    -> one-shot compiler
       -> staged profile + manifest
          -> enable transaction
             -> selected backend profile switch/restart
                -> Mihomo current owner state

RecoveryProfileRef
  -> enable precondition / rollback / disable / recover
     -> selected backend profile switch/restart
        -> cleanup / passthrough only if recovery fails
```

新增运行机制必须服务于这条真实调用链；开发准入规则见[AGENTS.md](../../AGENTS.md)。

## Compiler

compiler 是无后台状态的一次性转换：

1. 读取 `schema_version: 3` policy、Policy Source（`bundle:base-v2` 或外部 Profile）、Recovery Profile 身份和所选后端已落盘缓存；
2. 保留 Policy Source 的服务规则顺序（外部 Profile 模式下保留未绑定组）；设备 DNS 继续由所选后端的 Profile/mixin owner 提供，订阅明确指定的节点解析按下述规则投影。内置 bundle 不声明普通 DNS。target-local `routing_rules` 在开头连续的管理链路直连规则之后、其他业务服务规则之前投影为 Mihomo 规则：域名后缀生成 `DOMAIN-SUFFIX`，IPv4/IPv6 CIDR 分别生成 `IP-CIDR`/`IP-CIDR6` 并带 `no-resolve`；目标由 `egress` ID 解析为对应出口主路由单元，或明确指定 `DIRECT`。它们只存在于生成 Profile，不进入后端全局 mixin 或 Recovery Profile。
3. **1:1 扁平路由单元编译**：编译器严格按 **1 个已启用 `egress` = 1 个扁平 `select` 策略组（直接命名为 `eg.DisplayName`）= 1 个 `RouteUnit`（`stableRouteID(eid, nil)`）** 编译生成，彻底消除按 `(capability, provider, region)` 展开的矩阵、`(egress_id, probes)` 隐式分叉，以及 `· 优选` 双层套娃和 `NETFLEET-DIRECT-GUARD` 伪组：
   - 无 `required` 探针的兜底出口（如 `overseas` 海外加速）直接编译为单一扁平 `select` 组（成员为 `DIRECT` + 授权节点列表），由 `prober` 与 `reconciler` 将选出的最优节点直接写入该组，取消 `· 优选` 外壳与 `url-test` 矩阵；
   - 带 `required` 探针的特殊规则出口（如 `gemini`、`openai`、`claude`、`gmail`、`disney`、`netflix`）同样编译为单一扁平 `select` 组，成员为可选 `fallback_egress` 入口（默认指向 `overseas`）、`DIRECT` 与已授权节点；其直接归属服务所启用的全部 `required` 探针合并为该组的 AND 门禁，验证通过后直接将该节点写入组内，确认耗尽时先切至 `fallback_egress`，整条链耗尽后切至 `DIRECT`；
   - 未启用的特殊分组不生成策略组，所属服务顺着 `fallback_egress` 链自动并入 `overseas`，自身探针保持休眠且不带入 `overseas`；全部回退链末端统一为 `DIRECT`，普通海外代理服务不再生成手工 `DIRECT` 选项；用户手动选区按 `egress` 维度直接下发并生效于整组，见[选路合同](selection.md#手动保持地区)。
4. Mihomo provider `exclude-filter` 只做通用输入卫生，正则是 compiler 常量 `PSEUDO_PROXY_FILTER`，不是 policy 字段，也不决定 automatic 资格；未映射节点、未知地区和订阅元数据不得进入自动候选池；
5. 校验引用完整性、重复稳定身份和 `mihomo -t`；
6. 原子写入 staged JSON 与同批 `schema_version: 3` manifest（记录 `egresses`、`route_units`、`services` 与精确规则归属），建立并回读所选后端根目录稳定入口；入口、内部 artifact 摘要和 `mihomo -t` 必须同时一致。

provider 的唯一路径是引用所选后端的 subscription cache。每个 enabled provider 由稳定
section 派生路径；compiler 确认 section owner 与可用 cache 后生成 `type:file` source，
并在对应 Mihomo run 目录内建立指向该 cache 的受控 symlink。只允许在自身命名空间内
原子改向同一后端的合法 subscription cache；普通文件、越界目标或其他 owner 文件拒绝覆盖。
compiler 不下载、合并或复制节点。订阅下载、凭据与内容校验属于唯一 subscription owner，
运行更新则属于下文共享 refresh 事务。

编译从每个启用 provider 的已接受缓存提取节点 DNS，而不从待接受的订阅地址取配置。
只处理实际 `proxies[].server` 域名：优先匹配订阅的节点 DNS policy，再匹配普通 DNS
policy 中的精确域名或 `+.` 后缀，最后使用订阅显式的 `proxy-server-nameserver`。
订阅中的回环 DNS 地址（`127.0.0.0/8`、`::1`、`localhost`）依赖订阅客户端的本机服务，
不作为可移植的节点解析声明导入；同列表的其他 resolver 保留。过滤后没有 resolver 时
不生成该域名的自动规则，继续使用设备既有节点 DNS 配置。设备 owner 显式配置的本地
DNS 不受此过滤影响。
不导入整套普通网站 DNS；IP 节点和通知占位项不产生域名规则。每个域名生成精确的
`proxy-server-nameserver-policy`，同域名的账户声明不同 resolver 时拒绝编译，错误不带凭据。
生成映射随 Profile 保存在私有的 `netfleet-subscription-dns` 字段，原生后端合并手工覆写后
重新应用该映射；没有默认节点 resolver 时使用现有普通 resolver 或 `system`，并保留原
普通域名 policy 作为节点解析的默认策略。自动规则不写回订阅、手工 mixin 或 Recovery
Profile；下一次编译从缓存重建，因此 DNS 凭据变化、节点增删及 provider 停用不残留旧投影。
refresh 复用现有编译、应用、探针及失败回滚；内容及节点 DNS 投影均未变时不额外重启。
已运行的旧 Profile 缺少当前订阅 DNS 投影时，成功刷新后自动重新编译并应用一次，
不要求修改订阅地址或制造策略变更；后续无变化刷新不再重新应用。

选路测速直接消费 `prober` 并发测速的内存节点池，编译器完全废除 `(provider, region)` 哑筛选组、`url-test` 测速组、`· 优选` 双层包装、同出口内分叉路由单元以及 `NETFLEET-DIRECT-GUARD` 伪组；Zashboard 与控制面看到的可见代理组数量严格等于已启用出口数量（例如启用 `海外加速`、`Gemini`、`OpenAI`、`Gmail`、`Disney+` 时只有这 5 个可见分组，另加最多 2 个带 `hidden: true` 的 `NETFLEET-PROBE-SLOT-*` 内部槽位）。

无论是否带 `required` 探针，已启用出口均编译为直接命名为 `eg.DisplayName` 的单一扁平 `select` 策略组：无探针出口通过 `prober` 限流测速与周期选优锁定最快健康节点；带必填探针出口由 `K` 个（默认 2 个）隔离探测槽位并发完成所有组内 `required` 探针实测后直接写入最优合格节点并回读确认；自身全部主备候选确认耗尽后先回退至 `fallback_egress`（默认 `overseas`），整条回退链确认耗尽后再切至 `DIRECT`。

Profile 顺序固定为已启用出口组、其他保留组和 NetFleet 内部探针槽位组；Mihomo 保留的 `GLOBAL` 只代表全局模式控制面，Policy Source 不得再创建大小写近似的 `Global` 业务组。内部探针槽位组设置 `hidden: true` 供支持该字段的客户端使用，但正确拓扑和可见业务组绝不依赖 hidden。`fail_open.probes` 是 enable/select 的通道成功条件；`DIRECT`、Recovery Profile 恢复和 passthrough 只把同一结果作为独立业务证据。`schema_version: 3` manifest 分别保存 Policy Source 和 Recovery Profile 的 ref/digest，并保存 `egresses`（含 `fallback_egress` 链）、`route_units`、`services`、规则归属、Fail-Open stages、provider section、runtime source path 和 policy digest。

内置 `base-v2` 的服务目录引用同一上游 commit 的锁定 MRS 与极少量官方精确域名。Mihomo 按规则数组首条命中，因此具体业务与一阶段直连下载拆分子服务必须在更宽泛的厂商、CN 或非 CN 分类之前：Tailscale/管理链路直连、target-local `routing_rules`、私网 domain/IP -> `gemini`/`openai`（含 `ai-other` 并入，`openai` 关闭时折回 `overseas`）/`apple-intelligence`/`claude`/`gmail`/`disney-plus`/`netflix`（特殊规则分组）-> `github`（海外加速，置于 Microsoft 生态前）-> `domestic-media`/`xbox-cdn`/`steam-cdn`（含 `steam-cn-domain` 与国内下载 CDN）/`game-cdn`/`apple`/`microsoft`/`xbox`/`playstation`/`nintendo`（默认直连生态与一阶段直连下载服务；归属 `direct` 的域名/规则集在编译与 `ApplyMihomoDefaults` 时注入国内 DoH `nameserver-policy`）-> `steam`（商店/社区走海外加速）/`youtube`/`google-drive`/`telegram`/`social`/`google-general`（海外加速；所有显式代理域及 `apple-intelligence-domain`/`steam-domain` 在 `ApplyMihomoDefaults` 时纳入海外 DoH `nameserver-policy` 且不覆写已有 `rcode://success`）-> `cn-direct`（国内媒体/CN）-> 代理侧兜底 `AND,((NETWORK,udp),(DST-PORT,443)),REJECT`（当启用 `block_proxy_quic` 时，确保直连服务已完成匹配后拦截其余海外 UDP/443 回落 TCP）-> `overseas-default`（`geolocation-!cn` + `MATCH`）。IP 规则使用 `no-resolve`，避免为了匹配规则额外解析；没有当前真实分类规则的“下载”等分组不得存在。

显示证据的持久化和可比性见[显示证据](evidence.md)；它不参与编译或选择。用户可见策略与异常降级直接使用内置 `DIRECT`，不再生成隐藏的 `NETFLEET-DIRECT-GUARD` 伪组。

## 规则数据更新

OpenWrt 原生后端的内置 bundle 可启用独立于机场订阅的规则数据更新，默认周期为
604800 秒。scheduler.control 按后端持久保存的最近成功时间调度 rules-refresh，
复用宿主全局 mutation lock；失败至少等待一小时，锁忙不计为执行，不创建另一后台循环。
默认不改变已有设备的启用意图。配置、状态分别投影开关/周期与最近尝试、成功、错误及下次时间。

网关 owner 从内置 lock 的固定上游仓库公开提交 feed 取得一个明确 commit，不依赖匿名 API 配额，再取得该 commit 的 MRS
与 CN CIDR 数据。候选保存到私有 generation，验证完整 Profile 与 IPv4/IPv6 nft 集合后，
在同一事务中重载核心规则和替换自身国内集合。仅覆盖内置规则引用，不改机场节点、业务
规则顺序、selector 或其他 nft 资源。接受的 generation 投影到后续核心启动；包内快照
保留为首次安装输入。Mihomo GeoData 由其原生调度负责，不冒充 MRS 或 nft 集合的更新。

下载、校验或生效回读失败均保留或恢复旧 generation；事务记录在首次替换前持久保存，
中断后先恢复或按已接受 generation 重建，不重复未知结果的写入。失败不推进成功时间。
没有数据变更时只推进成功时间，不重载核心或修改防火墙。状态中的成功必须同时包含
核心规则与国内集合生效证据；文件时间不能代替上游 commit 或生效结果。

### 签名规则包（`rule-bundle.v1`）与直连下载 CDN 优选引擎（`direct-cdn.v1`）

- **签名规则包三级热更新**：`netfleetd` 将内置静态种子（`policy-sources/base-v2.json`、`rulesets.lock.json`、`probes.v1.json`、`direct-cdn.v1.json`）与运行时激活目录分层管理，按 `Cloud 心跳 desired_rule_bundle_version → 官方 Release Feed → 安装包内置种子` 优先级加载。候选包必须通过内置公钥（Ed25519 `usign`）验签、`min_netfleet_version` 兼容校验及各 artifact SHA-256 核对后方可激活；异常包在 `staging/` 拒绝并保留既有 `active/` 或内置种子继续运行。
- **直连下载 CDN 优选与 VIP 302 降级**：当 `main.direct_cdn_opt` 启用（默认开启）且对应生态未切换为 `direct_mode: "plain"` 或 `egress: "overseas"` 时，`netfleetd` 启动无状态 HTTP 302 Responder（非私网占位 VIP `198.19.254.254:80`，OpenWrt 经 `hijack.ut` `direct_cdn_vip`/`direct_cdn_port` 按精确 `ip daddr 198.19.254.254 tcp dport 80` 重定向至本地监听端口，不占用 LuCI 管理口）：仅接受白名单 `source_hosts` 的 `GET`/`HEAD` 请求（未知 `Host` 返回 `421`，非 `GET`/`HEAD` 返回 `405`）；健康池仅在确定缺失资源时按 `fallback_host` 回退国际 CDN，池处于 `degraded_fallback_dns` 降级状态时保留国内 `TargetHost` 重定向目标，避免把可走国内默认 DNS 的流量误送国际源站。
- **WAN/绕过标记直连发现、测速与成对 DNS 反黑洞约束**：IP 池优选器除静态 `candidates_ipv4` 外，还通过绑定物理 WAN 网卡（Linux `SO_BINDTODEVICE`/`SO_MARK` bypass mark / macOS `IP_BOUND_IF`）的直连 UDP DNS 查询（`discovery_domains` + `discovery_resolvers`）动态补充国内最新节点候选，执行两阶段 RTT 与 64 KB Range 吞吐探测；仅在某域名具备有效优选 IPv4（或活跃 VIP）时才在编译产物中成对注入 `hosts[domain]` 与 `nameserver-policy[domain] = "rcode://success"`，严禁空 `hosts` 时单独注入 `rcode://success`；同时 OpenWrt `Gateway.RenderProfile` 在启用 UCI `dns_nameserver_policy` 替换用户策略时保留与生效 `hosts` 配对的 `rcode://success` 条目，防止下载拦截域名失效。候选全灭时自动将该池标记为 `degraded_fallback_dns` 并成对撤回注入退回国内默认 DNS；关闭 `main.direct_cdn_opt`、`disable` 或切换至 `"plain"`/`"overseas"` 时同步清理监听端口、防火墙参数与 `hosts` 注入。

## Activation 与无中断热重载

重新编译时按槽位名称复用有效的探针监听端口与凭据。OpenWrt 以当前有效配置中的
监听器校准探针槽位。新配置由控制器成功加载后发布新 manifest 和探针池。配置应用失败时恢复
旧运行配置、编译 Profile、manifest 和同批 provider 文件，再按有效配置重建探针池。

`netfleetd` 是唯一控制面及写队列 owner。所有接入（`onboarding`）、配置保存应用、订阅管理、首次设置、迁移、启停（`enable`/`disable`）、热重载、选路与恢复均经 Control API v1（`/v1/*`）或 `netfleetd action` CLI 进入同一互斥写锁，不建立第二个状态 writer 或锁外改配路径。

- onboarding 预览与状态查询完全只读；apply 在同一写锁内绑定后端 Profile、订阅缓存与 policy revision，安装软件包本身不触发隐式接管；
- 运行中的配置变更、规则/探针热更新或订阅内容变化均走无中断热重载流程：先保存旧运行身份、artifact 与当前选中节点，在内存中编译校验新配置，经 Mihomo `PUT /configs?force=true` 原地重载并紧接着尽力恢复新配置中仍可用的 `route_unit` selector 旧选择，全程不执行先 `disable` 再 `compile`，不撤销 TProxy/TUN 接管；配置应用或保护探针失败时恢复旧配置与选择。恢复旧选择或其回读失败时记录 warning，继续使用已生效的新配置；
- 独立 `compile` 与跨后端切换仍在非 active 状态或明确迁移事务下生成 staged artifact；`enable` 在切到 NetFleet Profile 并验证核心就绪后立刻完成首批候选选择与保护探针回读，失败先建立出口护栏、再恢复 `RecoveryProfileRef`，原生后端也失败时才执行清理进入 passthrough。

- onboarding preview 完全只读；apply 在同一锁内重新绑定所选后端当前 Profile、subscription cache
  和生成 policy revision。package 安装不触发 apply；只有用户明确确认才进入事务；
- onboarding apply 使用当前原生 Profile 同时作为初始 Policy Source 和 Recovery Profile，
  因此不需要 host 生成 policy、复制订阅或下载内置 ruleset。成功前原始 Profile 不得变化；
- onboarding apply 失败时先使用仍在场的新 policy/manifest 调用同一 disable owner 恢复原生
  Profile，再删除本次生成的 policy/artifact/provider link，并恢复 supervisor 原状态；恢复无法
  证明时返回真实 recovery blocker，不得继续覆盖或报告完成；

- 独立 compile 仅在 NetFleet Profile 非 active 时执行；运行中的配置应用与订阅刷新在
  同一 mutation 锁内保存旧 artifact/manifest 和实际选择后，允许编译候选。
- 运行中的配置应用先证明旧运行身份、选择与业务探针，再直接切换到已校验的候选，
  复用 activation 的初始化、选优和最终回读，不以 Recovery Profile 作为中间运行状态。
  候选失败先恢复旧 policy、artifact/manifest 与实际选择，并验证旧运行状态及业务探针；
  恢复旧运行状态不经过普通 enable 的 Recovery Profile 前置探针。只有旧运行无法恢复
  时才进入现有原生恢复与 DIRECT-first 清理；回滚未成功时保留快照和诊断材料。
- enable 要求所选后端当前 Profile 仍是 RecoveryProfileRef，且 staged 中 Policy Source、Recovery Profile、policy 和 artifact 身份均未变化；`kind=profile` 还回读原入口 selector 供事件解释，`kind=bundle` 不要求 Recovery Profile 存在同名组，失败恢复始终切回完整 Recovery Profile；
- 恢复原生 Profile 时，运行身份回读只计入编译器创建的组。Mihomo 自带的 DIRECT 和 REJECT 在任何 Profile 都存在，使用它们的业务组仍按自己的组名核验。
- enable 先安装完整 artifact，再调用所选后端 Profile 切换与 restart；
- enable 后先给所选后端与 Mihomo 一个有界的 owner-readiness grace，确认 capability group 已发布且包含目标成员后只写一次 selector，再等待所选 provider/地区组出现真实叶子并回读 owner 状态和所有 target-local protected probes；逐个回读已保存的手动意图或自动入口。正常服务时确认优选或有效备用的真实叶子，局部阻断时单独记录出口状态；选定路径后只对该候选组执行一次 Mihomo 原生路径健康确认，刷新组级健康状态，不再并行遍历全部可见分支，结果不参与候选排名或延迟统计。未使用分支或祖先组在重启收敛期暂时报告 `alive=false`，不能推翻已绑定真实叶子、实际链和事务探针的成功 readback；grace 内只等待启动和 provider 收敛，不重试 selector 或健康确认；超时仍恢复原 Profile；
- enable、select 或其异常处理在 active artifact 上失败时，按各出口的故障终点设置活动护栏并逐一回读，再只执行一次保护探针，随后恢复 Recovery Profile。原生 owner/runtime 恢复成功就停止 mutation，并把保护探针结果独立返回，不能因为远端业务探针失败而关闭一个健康的原生 owner；runtime 恢复失败时才调用所选后端 stop/cleanup 进入 passthrough，绝不重新启用已失败的 NetFleet Profile；
- disable 先恢复 RecoveryProfileRef 并验证原生 owner/runtime；恢复成功即完成关闭，`business_ok` 单独返回。只有原生 runtime 无法恢复时才调用所选后端 stop/cleanup；`safe && persistent` 即可完成 passthrough，两项前提任一无法证明时拒绝卸载；
- 原生后端完全停止时，显式 `enable` 和 `config_apply` 先校验候选，再由现有恢复 owner
  启动 Recovery Profile、验证运行与保护探针，随后应用候选。启动失败返回已关闭的
  passthrough；普通订阅刷新不借此启动核心。状态操作入口依据实际运行事实，不能因为
  核心已关闭而隐藏启动，也不能把保存的 NetFleet Profile 名称当成正在接管。
- 平台清理必须尝试撤销全部自身接管，各资源清理结果独立报告，不能因一项失败跳过其余清理。
- SubscriptionOwner 独立持久保存最近尝试、最近成功更新、全量更新调度基准、连续失败次数与逐来源退避状态（`consecutive_failures` / `next_retry_at`）；滚动事件仅供诊断，淘汰事件不清除更新状态。内容未变化且校验成功也算成功更新；失败和回滚不推进成功时间。全量自动更新按上次成功时间加当前周期计算，重启或调整周期后重新读取同一基准；无可靠记录或已逾期时补跑。失败触发指数退避重试（`300s -> 900s -> 3600s -> 14400s -> 43200s`，上限不超过当前订阅刷新周期），按全局与各来源分别持久保存；锁忙则稍后重试，不冒充已经执行。单来源手动更新只推进该来源详情，不改变全局摘要和全量调度；显式手动刷新忽略退避窗口立即尝试所请求的全部来源。
- refresh 是唯一运行应用 writer：全局更新范围由启用 provider、Profile 型 Policy Source、
  Recovery Profile 和当前 subscription Profile 的真实引用去重形成；定期自动刷新只下载并校验已到刷新周期且不在退避窗口内的来源，单个失效或配额耗尽来源按自身退避等待，不反复拖累其余健康来源或触发重载。单项更新只下载指定
  来源；来源已被任一对象引用时仍进入同一运行应用事务，真正未使用的来源只下载并校验缓存。
- 更新调用所选 subscription owner，保存原缓存与订阅元数据。上游不可用不开始更新；单来源失败保留其 LKG，不能擦除其他有效来源。
  全部内容摘要不变且当前节点 DNS 投影一致时只提交成功时间、quota 和来源接受身份，不 compile、restart 或修改 selector。
- 内容变化且 NetFleet active 时，保存 artifact/manifest、原生订阅元数据与全部可见 selector，
  重新编译、重启、恢复用户模式并执行共享 automatic 轮次和 protected probes。优选候选按
  provider/region ID 恢复，不把可编辑的机场显示名作为选择身份。任一编译、
  owner readback、选择或探针失败，恢复更新前 缓存、订阅元数据、artifact/manifest 与原 NetFleet runtime。
  所以“下载成功”不能单独宣称运行更新成功。
- NetFleet inactive 但原生 core 已运行时，被当前 Profile 或其编译输入引用的变更仍须重载
  当前 Profile 并取得 owner readback；失败恢复旧缓存及订阅元数据 和原运行状态。原来未运行的
  core 不因普通 refresh 被启动。更新遵守所选后端的原生 Profile 生命周期边界。
- 订阅状态投影来源、有效缓存、摘要、额度、尝试/成功时间及当前 pending/LKG 状态；
  refresh 事件只记录 section、结果和 digest，不包含凭据或正文。
- 用户已在所选后端切到其他原始 Profile 时，NetFleet 不再把旧派生 Profile 视为 active，不擅自重新接管；
- 默认产品退出与卸载先执行同一 disable 合同并停止 `netfleetd` 守护服务，再通过精确所有权检查清理 NetFleet 生成的 Profile、manifest 和 provider links；恢复失败或所有权不匹配时拒绝卸载，不删除运行文件或第三方 Profile。原生核心包卸载另须停止平台所管理核心并回读接管清理，不能把仍依赖待卸载核心的恢复 Profile 当作终点。
- `reconciler` 与常驻 `netfleetd` 周期循环：自动出口按 `selection_interval_seconds` 选优，手动保持地区的出口仅暂停跨地区切换（不影响其他自动出口，且其带必填探针的路由单元仍可在锁定地区内复验健康节点）。此外每 45 秒对当前处于 `preferred` 路径的去重 `SelectedLeaf` 执行一次短超时 Layer-1 健康检查，同一叶子连续 2 次失败即记录 `egress.failover` 并对受影响出口触发定向重选（受冷却窗口保护）。当任一路由单元处于 `fallback_degraded`（已回退至上级出口）或 `direct_degraded`（直连降级）时，按低频退避周期触发恢复探测。订阅刷新默认每 43200 秒执行，锁忙不算已执行。由 `RuntimeHealthMonitor` 持续跟踪运行就绪状态，连续失联超过 `runtime_grace_seconds`（默认 45 秒）后记录 `runtime.recovery_triggered` 并触发平台恢复；OpenWrt `Gateway.Watch` 另对 `core_running && !ready && attached` 状态独立计时 `HangGrace`（45 秒），确认核心进程挂死时自动清理防火墙/DNS 劫持并停止挂死核心进入直通。进程/controller 失联先恢复 Recovery Profile，平台接入故障若影响所有 Profile 则直接清理接管，恢复后重新回读，不在同轮反复重启。


网络 mutation 必须使用 fresh precondition digest。是否需要分离的 `plan -> apply` 公开接口由第一条真实远程 caller 决定；不得为了没有 caller 的协议预先维护 worker、Host、schema 或 operation history。

部署器的输入、资格与目标端事务见[Fleet 部署事务](../operations/deployment.md)。

## Fail-Open 与三层业务降级分离

业务级候选用尽与平台级核心恢复严格分离：

- **业务级三层回退与直连降级（运行在健康的 Mihomo 核心内）**：采用「特殊规则出口（带必填探针）→ `fallback_egress`（默认 `overseas` 海外加速总兜底）→ `DIRECT`（直连降级）」架构。只有在候选均确认不可用（非 `unknown` 未采样）时才逐级回退，并由 `scheduler.control` 按低频退避周期自动尝试恢复原出口。
- **平台级恢复（核心崩溃、控制面失联或网关接管损坏）**：仍由 `recovery.control` 执行 Recovery Profile 恢复或后端 passthrough 清理，两者状态在 UI 中严格分开展示，业务降级不能伪装或替代核心恢复。

整机恢复由后端接管。`runtime_ok` 表示原生运行身份通过回读。`safe` 表示已清理后端接管和自有资源，`persistent` 表示下次启动能避开失败的产物。`business_ok` 单独报告业务探针结果，无法判定时为 `null`。Recovery Profile 不在 active Profile 内复制；它只在事务失败、disable、supervisor recovery 或用户显式切回原始 Profile 时恢复整个 owner。Mihomo 或运行后端本身异常，或事务回退无法证明 Recovery Profile 可用时，NetFleet 只调用所选后端 `stop`/cleanup 进入 passthrough；增强策略层不自行删除平台网络资源或进程；清理由所选后端的唯一生命周期 owner 执行。业务探针结果不是 cleanup 或持久化的门槛，也不允许伪造成功。

| 故障 | Owner 动作 |
| --- | --- |
| 安装/compile/staged 校验失败或平台上游不可用 | 当前后端 Profile、网络接入和服务完全不变 |
| enable、owner readback 或 protected probe 失败 | 先应用各出口的活动护栏，再恢复 Recovery Profile owner/runtime；runtime 失败才调用所选后端 stop/cleanup。保护探针失败单独报告，绝不重新启用失败的 NetFleet Profile |
| 手动 select 后 protected probe 失败 | 恢复原 selector；selector 回退失败则先应用各出口的活动护栏，再恢复 Recovery Profile，原生 runtime 失败才进入后端 passthrough |
| 控制面重启后接回运行中的 Mihomo | 确认已接管的 Profile 和控制器就绪，读取当前 selector 链和已编译 manifest 恢复路由状态与探针槽位。启用自动化时立即运行一轮选优，补齐新一轮测得的延迟和资格 |
| 软件包生命周期重启 Mihomo | 恢复原 preferred 与可见 selector。原为自动选优时尽力预热其 path 与 guard 健康状态，再用有界的启动保护探针确认恢复。健康的备用路径可以通过最终验证 |
| 单节点或同地区单 provider 失败 | connection refused 立即、其他错误按 `max_failed_times`/timeout 窗口触发原生 health-check；当前叶子失活后下一次选路换叶子，健康叶子只有替代项严格快超过 `leaf_switch_margin_ms` 才换 |
| 当前地区仍可用但替代地区 proxy-path delay 优势小于 `selection.region_switch_margin_ms`（默认 150） | 保持当前地区 |
| 当前地区无合格叶子，或替代地区 proxy-path delay 至少快该门槛 | 选择最快合格地区 |
| Provider 明确 quota exhausted | 下一次 enable、显式或定期 automatic 轮次中排除；不建立独立 quota 轮询。若耗尽造成当前优选链实际失败，Mihomo fallback 先用其余合格 primary，全部失败后才进入 reserve。必要业务资格出口在重新验证前阻断，仅代理出口故障终点为 REJECT |
| 原生 fallback 出口当前地区所有 primary 失败 | 在 manifest 已声明的 primary provider tier 内使用其他健康路径 |
| 原生 fallback 出口全部 primary 失败 | 选择 reserve |
| 原生 fallback 出口的 preferred 地区链失败 | Mihomo 原生 fallback 先使用精确列出的 primary provider tier，再使用 reserve provider tier，最后使用该出口的故障终点；NetFleet 进程和 UI 不参与 |
| preferred 仍通过速度 URL，但 path/guard protected probe 失败 | 激活阶段若 `path_probe_id` 或 `guard_probe_id` 任一确认失败即拒绝提交；运行期 Mihomo 按统一 `guard_probe_id` 在 primary/reserve provider tier 间切换，全部失败时使用该出口的故障终点；定期重排仍按自己的周期运行，不由这次业务失败创建第二轮 |
| 显式轮次全部候选失败 | 当前保护路径健康则保持实际 fallback；否则按各出口的活动护栏 -> Recovery Profile -> 后端 passthrough 恢复 |
| supervisor 或 UI 失败 | UI 失败不改变运行意图；宿主异常时由平台监督机制保留或安全撤销自身运行资源，不能用旧显示宣称仍在运行 |
| 运行后端/Mihomo 连续失联，或平台接管链失效且可能残留 | `scheduler.control` 超过运行 grace 后调用 `recovery.control`；进程/controller 故障先尝试 Recovery Profile，平台接入故障直接调用所选后端 stop/cleanup；锁忙时下一轮继续尝试，调度服务不自行清理平台网络资源 |
| disable/uninstall 原生恢复失败 | 不重新启用 NetFleet；调用所选后端 stop/cleanup。若 `safe && persistent`，关闭/卸载可以成功，即使 `business_ok` 为 `false`/`null`；否则拒绝删除并保留 artifact |

增强算法与调度器不直接修改平台网络资源；清理由所选后端执行，只清理自身持有的对象。若 stop 后直连保护域名本身不可达，系统只能如实报告该物理出口限制；这不表示 cleanup 失败，也不能声称“代理耗尽后仍保证这些域名可用”。

运行期闭环由 `scheduler.control` 编排：NetFleet Profile 是当前 owner 时读取所选后端 enabled、Mihomo 进程、controller、平台网络接入状态；只有整条本地接管链健康才清零失联起点。连续失联超过 `runtime_grace_seconds` 后，在宿主持有的全局 mutation lock 下调用 `recovery.control` 的 `recover` 命令。进程/controller 故障先恢复 Recovery Profile；所有 Profile 共享的 平台接入故障先由后端 cleanup 进入 passthrough。

自动降级不撤销启用意图：`recovery.state` 在设备私有 `recovery.json` 中保存绑定后端和 Recovery Profile 的恢复请求与重试时间，重启后仍有效。调度服务每隔至少 300 秒调用 `activation.control` 的 `resume`，经过上游检查、恢复配置准备、重新编译、启用和业务回读；失败继续保留安全恢复配置或 passthrough，成功清除请求。关闭周期选优不关闭故障恢复。手工 disable 即使当前已降级也清除请求；策略关闭、后端变更或用户切换到其他 Profile 时不自动接管。状态保留真实 `active`，另投影 `recovery`，界面将自动降级显示为“降级恢复中”，不冒充手工关闭。

调度、启动等待、退避恢复状态保留在常驻 `netfleetd` 内存循环中，重启后自动恢复Intent从设备私有 `recovery.json` 与 `subscription-history.json` 重新装载，不再按调用重载脚本或序列化临时定时状态到插件宿主。

# 运行、激活与故障恢复

本文是 compiler、staged/active 转换、activation、supervisor 和 Fail-Open 恢复顺序的
权威合同。对象身份见[产品对象与 Owner](domain-model.md)，选择规则见
[测量、资格与选择](selection.md)。命令路由、服务绑定和代码热替换由
[微内核合同](microkernel.md)负责；下文的周期检查由 `scheduler.control` 执行，
supervisor 只承载内核调用循环。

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

1. 读取 policy、Policy Source、Recovery Profile 身份和所选后端已落盘缓存；
2. 保留 Policy Source 的规则顺序和未绑定组；设备 DNS 继续由所选后端的 Profile/mixin owner 提供，订阅明确指定的节点解析按下述规则投影。内置 bundle 不声明普通 DNS。target-local `routing_rules` 在开头连续的管理链路直连规则之后、其他分类规则之前投影为 Mihomo 规则：域名后缀生成 `DOMAIN-SUFFIX`，IPv4/IPv6 CIDR 分别生成 `IP-CIDR`/`IP-CIDR6` 并带 `no-resolve`；目标由 capability ID 解析为可见 selector，或明确指定 `DIRECT`。它们只存在于生成 Profile，不进入后端全局 mixin 或 Recovery Profile。随后把每个 `entry` 的规则目标及组引用改写到 capability 可见 selector，删除旧入口及仅由该入口可达、现已 caller-zero 的旧 Auto/地区闭包；不依赖 `hidden` 维持用户界面正确性；
3. 每个 capability 生成一个由 `display_name` 命名的可见 selector，成员固定为“本能力自动选优 / 共享地区出口 / DIRECT”。根能力拥有唯一一套可见地区出口；声明 `prefer_region_from` 的跟随能力复用上游能力的地区出口，并按自身允许/排除地区过滤，不再生成只差能力前缀的重复可见地区组。跟随能力仍保留自身 automatic 候选链，以维持独立资格和自动决策。每个 `policy` 业务组保留原名并使用其绑定能力的相同成员，Policy Source 以 `DIRECT` 为首项时只调整默认顺序，不直接暴露机场叶子。这些中文模板以及“主用机场 / 备用机场 / 当前优选 / 自动选优”是当前生成 Profile 的合同，由 compiler 拥有，不是 UI i18n，也不是 policy 字段。地区名称由 policy 的 `flag + display_name` 生成，机场名称来自所选后端 subscription metadata；稳定 ID 只保留在 manifest；
4. Mihomo provider `exclude-filter` 只做通用输入卫生，正则是 compiler 常量 `PSEUDO_PROXY_FILTER`，不是 policy 字段，也不决定 automatic 资格；automatic 模式的 Provider 级 fallback 还必须使用该 Provider 全部已授权 `provider_regions` filter 的并集，未映射节点、未知地区和订阅元数据不得进入 automatic 或机场回退；
5. 校验引用完整性、循环、重复稳定身份和 `mihomo -t`；
6. 原子写入 staged JSON 与同批 manifest，建立并回读所选后端根目录稳定入口；入口、内部 artifact 摘要和 `mihomo -t` 必须同时一致。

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

Provider/地区候选组使用 `checks.latency` 的 Mihomo 原生 `url-test` 负责同目标 delay 和叶子切换；同地区聚合入口先在 primary Provider/地区候选中按同目标 delay 选择，再进入 reserve，最后按出口的故障动作直连或阻断。手动地区聚合组继续使用 `path_probe_id` 的业务健康合同，不拿测速目标冒充兜底资格；`automatic` 能力的单层 `自动选优` `fallback` 及其内部自动 Provider 组、Provider tier 组（`主用机场`/`备用机场`）统一使用 `guard_probe_id`，确保 Mihomo 按 URL 分桶的健康缓存、多节点组内切换、周期热备与外层 `fallback` 判定一致。全部生成 `url-test` 组（地区候选、地区聚合层、Provider 组与 Provider tier 组）显式继承 `fail_open.healthcheck.interval_seconds`，不留空退回 Mihomo 默认的 300 秒重测间隔；`automatic` 能力的叶子级 Provider 组使用 `lazy: false`，保持跨机场备用池周期热备；复合的 Provider tier 组（`主用机场`/`备用机场`）、单层 `自动选优` `fallback` 组以及地区候选与地区聚合层保持 `lazy: true`，避免冷启动时外层组在 `file:` provider 完成加载前抢跑导致提前落入 `NetFleet · 直连护栏`；激活与选路回读阶段先对 `当前优选` 按 `path_probe_id` 确认代理路径，当 `guard_probe_id` 与 `path_probe_id` URL 或 HEAD 预期状态不同时再对 `当前优选` 按 `guard_probe_id` 确认，随后探测 `自动选优` 并对仍处于 `REJECT` 或未就绪的备用 Provider 组及 Provider tier 组按 `guard_probe_id` 执行有界 best-effort 预热。`自动选优` 直接作为单层 `fallback`（使用 `guard_probe_id` 与 `max-failed-times: healthcheck.max_failed_times`），按序包含 `当前优选`、primary tier、reserve tier 以及终端 `NetFleet · 直连护栏`，避免双层 `fallback` 间的异步健康检查竞态导致未穷尽备用机场即提前跳到直连；当某梯队（primary/reserve 或手动地区层）包含多个成员组时，外层 `fallback`（`自动选优`或手动地区聚合组）在对应的 tier/层 `url-test` 之后按序追加该梯队的全部独立成员组，再进入下一梯队或 `NetFleet · 直连护栏`，确保即使该 tier `url-test` 仍缓存刚失效成员，Mihomo `fallback` 也能顺序穷尽同梯队其余健康机场。手动地区聚合组仍保留 `max-failed-times: healthcheck.max_failed_times * (layer_count + 1)`。automatic 模式的每个 Provider 组必须同时应用该 Provider 已生成地区组的授权 filter 并集，不能退回未过滤的机场全集；因此 preferred 与 primary/reserve tier 共享同一地区授权边界。compiler 生成 `visible capability selector -> automatic path | shared region aggregate | DIRECT`；automatic path 固定为 `当前优选 -> primary provider tier -> reserve provider tier -> DIRECT`，每个 tier 内由 Mihomo 在该层精确列出的 provider group 中选择健康路径。买断机场是否作为兜底只由其 provider `role=reserve` 表达。策略来源中的 `policy` 业务组会展开为同一 capability 的自动出口、全部合规共享地区和 DIRECT；原始组以 DIRECT 为首项时继续以直连为默认，否则以自动出口为默认，从而允许国内媒体、Steam、Xbox、PlayStation 和 Nintendo Switch 等业务在 Zashboard 临时改路但不改变其重启后的默认策略。Profile 顺序固定为 capability 出口、策略来源顺序中的 `policy` 业务组、其他保留组和 NetFleet 内部组；Mihomo 保留的 `GLOBAL` 只代表全局模式控制面，Policy Source 不得再创建大小写近似的 `Global` 业务组。内部组仍设置 hidden 供支持该字段的客户端使用，但正确拓扑和可见业务组绝不依赖 hidden。生成物引用节点、订阅、Policy Source 和 Recovery Profile，DNS 仅投影上文的节点解析声明。`DIRECT` 是明确的终端数据面逃生路径。`fail_open.probes` 是 enable/select 的成功条件；DIRECT、Recovery Profile 恢复和 passthrough 只把同一结果作为独立业务证据。artifact manifest 分别保存 Policy Source 和 Recovery Profile 的 ref/digest，并保存稳定 ID、entry/policy 映射、全部显示组、精确有序的 Fail-Open stages、provider section、runtime source path 和 policy digest。

内置 bundle 的业务分类只引用同一上游 commit 的锁定 MRS，不维护第二份按域名手抄的服务清单。Mihomo 按规则数组首条命中，因此顺序固定为：Tailscale/管理链路直连、target-local `routing_rules`、私网 domain/IP、AI、Netflix、YouTube、Gmail、Google Drive、Telegram、社交媒体、Steam/Xbox/PlayStation/Nintendo、Microsoft/Apple/Google、国内媒体、CN domain/IP、`geolocation-!cn`、`MATCH`。其中 `Gmail` 与 `Google Drive` 使用极少量稳定官方域覆盖上游未独立拆出的邮件与网盘流量并默认走 `海外加速`；更具体业务必须在更宽泛的厂商、CN 或非 CN 分类之前；IP 规则使用 `no-resolve`，避免为了匹配规则额外解析。没有当前真实分类规则的“下载”等分组不得存在；需要临时改路的现有业务组统一由 compiler 展开为自动出口、共享地区出口和 DIRECT 的排列组合。

显示证据的持久化和可比性见[显示证据](evidence.md)；它不参与编译或选择。

手动和自动模式都生成 Provider 级 URLTest 组；自动模式的 Provider 级组只包含已授权地区映射，作为数据面机场回退，另生成 Provider/地区 URLTest 候选组供一次 `select auto` 比较。编译仍只引用已接受的订阅 cache，不复制订阅，也不允许未映射节点通过机场回退绕过 automatic 资格。

一个全局、隐藏、只含 `DIRECT` 的直连护栏组专门承接 path/guard 健康检查。保护探针的 delay 只写入该内部组历史，最终数据路径仍为 `DIRECT`，但不得污染 Mihomo 内置 `DIRECT` 在 Zashboard 中的节点延迟。用户可见策略的手工直连仍直接选择内置 `DIRECT`。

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

## Activation

`main.uc` 引导内核按插件 manifest 路由前台命令。`configuration.onboarding`、
`configuration.editor`、`subscriptions.store`、`setup.native`、`setup.migration` 和
`maintenance.editor` 分别拥有接管、配置、订阅、首次设置、迁移及维护事务；
`compilation.control`、`activation.control`、`selection.control`、`refresh.control` 和
`recovery.control` 持有编译、启停、选择、刷新及恢复动作，`models.activation` 只提供纯函数判定。
所有网络 mutation 由宿主串行，不能并行替换运行输入。宿主调用 `scheduler.control.tick`，
调度服务复用共享 `maintain|refresh|recover|resume` 命令，不建立第二个状态 writer。
锁的实现及嵌套调用方式归平台适配器。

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
- enable 后先给所选后端与 Mihomo 一个有界的 owner-readiness grace，确认 capability group 已发布且包含目标成员后只写一次 selector，再等待所选 provider/地区组出现真实叶子并回读 owner 状态和所有 target-local protected probes；所有 `automatic` capability 的可见 selector 必须最终精确回读为其“自动选优”成员，实际数据路径必须是优选或自动 fallback，不能把 `manual DIRECT` 当作启用成功；选定路径后只对该候选组执行一次 Mihomo 原生路径健康确认，刷新组级健康状态，不再并行遍历全部可见分支，结果不参与候选排名或延迟统计。未使用分支或祖先组在重启收敛期暂时报告 `alive=false`，不能推翻已绑定真实叶子、实际链和事务探针的成功 readback；grace 内只等待启动和 provider 收敛，不重试 selector 或健康确认；超时仍恢复原 Profile；
- enable、select 或其异常处理在 active artifact 上失败时，先把全部 active capability guard 切到 DIRECT 并逐一回读，再只执行一次保护探针，随后恢复 Recovery Profile。原生 owner/runtime 恢复成功就停止 mutation，并把保护探针结果独立返回，不能因为远端业务探针失败而关闭一个健康的原生 owner；runtime 恢复失败时才调用所选后端 stop/cleanup 进入 passthrough，绝不重新启用已失败的 NetFleet Profile；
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
- 默认产品退出与卸载先执行同一 disable 合同并停止 supervisor，再通过精确 symlink target
  所有权检查删除 NetFleet 生成的 Profile、manifest 和 provider links；恢复失败或
  生成物所有权不匹配时拒绝卸载，不删除运行文件或第三方 Profile。原生核心包卸载另须
  停止平台所管理核心并回读接管清理，不能把仍依赖待卸载核心的恢复 Profile 当作终点。
  单个功能插件的替换与卸载还须通过服务依赖检查和资源交接；具体准入由[微内核合同](microkernel.md#热替换与资源)负责。
- `scheduler.control` 每轮读取平台就绪结果；自动出口按 `selection_interval_seconds` 选优，
  任一依赖能力手动保持地区或 DIRECT 时暂停该组定期选择。订阅刷新默认每 43200 秒执行，
  锁忙不算已执行。连续失联超过 `runtime_grace_seconds` 后调用同一恢复 owner；锁忙和
  恢复失败不重置失联起点。进程/controller 失联先恢复 Recovery Profile；平台接入故障
  若影响所有 Profile，直接由后端清理接管。恢复后重新回读，不在同轮反复重启。


网络 mutation 必须使用 fresh precondition digest。是否需要分离的 `plan -> apply` 公开接口由第一条真实远程 caller 决定；不得为了没有 caller 的协议预先维护 worker、Host、schema 或 operation history。

部署器的输入、资格与目标端事务见[Fleet 部署事务](../operations/deployment.md)。

## Fail-Open

Fail-Open 的终点是数据面可脱离代理，而不是“所有业务探针都必须成功”。active guard、原生恢复和 passthrough 都把数据面/readback 与 `business_ok` 分开：`DIRECT` guard 以 selector/runtime readback 为安全条件；原生恢复以 `runtime_ok` 为安全条件；passthrough 以 `safe && persistent` 为安全条件。`safe` 表示所选后端 cleanup 已停止其 Mihomo、撤销其持有的网络接管及所创建资源；`persistent` 表示下次后端启动不会再次选择失败的 NetFleet artifact；`business_ok` 表示保护探针结果，可为 `true`、`false` 或 `null`（未执行/无法判定）。远端业务失败不能推翻已经成立的数据面安全终点，也不得触发重启、重新启用或伪造业务成功。

数据面退路顺序固定为：

```text
preferred -> primary provider tier -> reserve provider tier -> DIRECT
```

Mihomo 仍运行时，代理组自行沿该链路选择，`DIRECT` 是明确的终端出口。单层 `自动选优` `fallback` 与其内部自动 Provider 组、Provider tier 组统一按 `guard_probe_id` 判定健康；手动地区聚合组按 `path_probe_id` 判定健康。`自动选优` 按顺序优先使用当前优选组，失效后先在全部主用机场中切换，主用层全部失效后进入备用机场，最后由外层兜底进入 DIRECT。激活阶段先以 `path_probe_id` 确认 `当前优选` 的代理路径，独立护栏时再以 `guard_probe_id` 确认 `当前优选` 与 `自动选优`。全部由 Mihomo 按 policy 的 interval 和失败次数运行。NetFleet supervisor 只调度跨地区轮次和进程失联 grace，不轮询业务 URL，也不介入 Mihomo 数据面 fallback。Fallback 不会重放已经失败的同一个连接：故障瞬间允许一个请求失败，后续连接才使用新的成员。Recovery Profile 不在 active Profile 内复制；它只在事务失败、disable、supervisor recovery 或用户显式切回原始 Profile 时恢复整个 owner。Mihomo 或运行后端本身异常，或事务回退无法证明 Recovery Profile 可用时，NetFleet 只调用所选后端 `stop`/cleanup 进入 passthrough；增强策略层不自行删除平台网络资源或进程；清理由所选后端的唯一生命周期 owner 执行。业务探针结果不是 cleanup 或持久化的门槛，也不允许伪造成功。

| 故障 | Owner 动作 |
| --- | --- |
| 安装/compile/staged 校验失败或平台上游不可用 | 当前后端 Profile、网络接入和服务完全不变 |
| enable、owner readback 或 protected probe 失败 | active guard 先切 DIRECT 建立即时安全护栏，再恢复 Recovery Profile owner/runtime；runtime 失败才调用所选后端 stop/cleanup。保护探针失败单独报告，绝不重新启用失败的 NetFleet Profile |
| 手动 select 后 protected probe 失败 | 恢复原 selector；selector 回退失败则先切 active guard 到 DIRECT，再恢复 Recovery Profile，原生 runtime 失败才进入后端 passthrough |
| 软件包生命周期重启 Mihomo | 恢复原 preferred 与可见 selector。原为自动选优时尽力预热其 path 与 guard 健康状态，再用有界的启动保护探针确认恢复。健康的备用路径可以通过最终验证 |
| 单节点或同地区单 provider 失败 | connection refused 立即、其他错误按 `max_failed_times`/timeout 窗口触发原生 health-check；当前叶子失活后下一次选路换叶子，健康叶子只有替代项严格快超过 `leaf_switch_margin_ms` 才换 |
| 当前地区仍可用但替代地区 proxy-path delay 优势小于 `selection.region_switch_margin_ms`（默认 150） | 保持当前地区 |
| 当前地区无合格叶子，或替代地区 proxy-path delay 至少快该门槛 | 选择最快合格地区 |
| Provider 明确 quota exhausted | 下一次 enable、显式或定期 automatic 轮次中排除；不建立独立 quota 轮询。若耗尽造成当前优选链实际失败，Mihomo fallback 先用其余合格 primary，全部失败后才进入 reserve。必要业务资格出口在重新验证前阻断，仅代理出口故障终点为 REJECT |
| 当前地区所有 primary 失败 | 在 manifest 已声明的 primary provider tier 内使用其他健康路径 |
| 全部 primary 失败 | 选择 reserve |
| preferred 地区链失败 | Mihomo 原生 fallback 先使用精确列出的 primary provider tier，再使用 reserve provider tier，最后使用 DIRECT；NetFleet 进程和 UI 不参与 |
| preferred 仍通过速度 URL，但 path/guard protected probe 失败 | 激活阶段若 `path_probe_id` 或 `guard_probe_id` 任一确认失败即拒绝提交；运行期 Mihomo 按统一 `guard_probe_id` 在 primary/reserve provider tier 间切换，全部失败时进入 DIRECT；定期重排仍按自己的周期运行，不由这次业务失败创建第二轮 |
| 显式轮次全部候选失败 | 当前保护路径健康则保持实际 fallback；否则按 active guard DIRECT -> Recovery Profile -> 后端 passthrough 恢复 |
| supervisor 或 UI 失败 | UI 失败不改变运行意图；宿主异常时由平台监督机制保留或安全撤销自身运行资源，不能用旧显示宣称仍在运行 |
| 运行后端/Mihomo 连续失联，或平台接管链失效且可能残留 | `scheduler.control` 超过运行 grace 后调用 `recovery.control`；进程/controller 故障先尝试 Recovery Profile，平台接入故障直接调用所选后端 stop/cleanup；锁忙时下一轮继续尝试，调度服务不自行清理平台网络资源 |
| disable/uninstall 原生恢复失败 | 不重新启用 NetFleet；调用所选后端 stop/cleanup。若 `safe && persistent`，关闭/卸载可以成功，即使 `business_ok` 为 `false`/`null`；否则拒绝删除并保留 artifact |

增强算法与调度器不直接修改平台网络资源；清理由所选后端执行，只清理自身持有的对象。若 stop 后直连保护域名本身不可达，系统只能如实报告该物理出口限制；这不表示 cleanup 失败，也不能声称“代理耗尽后仍保证这些域名可用”。

运行期闭环由 `scheduler.control` 编排：NetFleet Profile 是当前 owner 时读取所选后端 enabled、Mihomo 进程、controller、平台网络接入状态；只有整条本地接管链健康才清零失联起点。连续失联超过 `runtime_grace_seconds` 后，在宿主持有的全局 mutation lock 下调用 `recovery.control` 的 `recover` 命令。进程/controller 故障先恢复 Recovery Profile；所有 Profile 共享的 平台接入故障先由后端 cleanup 进入 passthrough。

自动降级不撤销启用意图：`recovery.state` 在设备私有 `recovery.json` 中保存绑定后端和 Recovery Profile 的恢复请求与重试时间，重启后仍有效。调度服务每隔至少 300 秒调用 `activation.control` 的 `resume`，经过上游检查、恢复配置准备、重新编译、启用和业务回读；失败继续保留安全恢复配置或 passthrough，成功清除请求。关闭周期选优不关闭故障恢复。手工 disable 即使当前已降级也清除请求；策略关闭、后端变更或用户切换到其他 Profile 时不自动接管。状态保留真实 `active`，另投影 `recovery`，界面将自动降级显示为“降级恢复中”，不冒充手工关闭。

调度插件只向宿主返回失联起点、选择期限、上一轮就绪状态和等待时间；代码在下一轮重新加载，这些定时状态保留在宿主内存。订阅刷新期限每轮从 SubscriptionOwner 的持久记录计算，不保存在宿主内存中。插件不修改后端 respawn 参数、不捕获每个进程事件、不轮询远端业务 URL；平台就绪检查与业务探针分别解释，业务验证仅发生在恢复事务内。自动恢复意图与运行事实不依赖该内存状态。

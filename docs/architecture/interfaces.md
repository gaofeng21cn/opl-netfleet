# 公开接口与 UI

本文定义共享业务接口、状态投影、配置与操作的共同边界；平台传输、实际方法名、认证、
资源加载、缓存周期与请求预算归 [OpenWrt](../platform/openwrt.md#管理接口与浏览器宿主)
和 [macOS](../platform/macos.md#本机接口)。视觉和交互归[界面设计](../design/ui.md)。

## 控制面 API 契约与管理边界

所有界面（OpenWrt LuCI、macOS Desktop、Cloud Sync）与 CLI/验收测试均消费统一、强类型版本化的 **Control API v1**（Unix Socket HTTP `/v1/*`，契约见 `core/contracts/control-api-v1.schema.json`），不再允许直接耦合内部文件格式、直接调用平台脚本或提交动态模块路径。三类叶子数据更新与管理遵守[模块与叶子扩展](extensions.md)。私有配置读取需要管理权限；写入绑定新鲜配置 revision，校验、预览、提交和实际生效分别回读。

关键接口端点按职责分为四组：
- **只读投影与诊断**：`GET /v1/health`、`GET /v1/status`（含 `service_cards` 通用业务卡片投影、临时接管剩余 TTL、`direct_cdn` 优选引擎摘要与 `rule_bundle` 当前生效包版本/来源）、`GET /v1/extensions`（含 `rule_bundle` 快照）、`GET /v1/events`、`GET /v1/connections`、`GET /v1/policy`、`GET /v1/subscriptions`；
- **运行控制与选路**：`POST /v1/probe`、`POST /v1/service-probe`、`POST /v1/compile`、`POST /v1/enable`、`POST /v1/disable`、`POST /v1/egresses/{id}/select`、`POST /v1/select-auto`、`POST /v1/service-cards`、`POST /v1/service-cards/{id}`、`POST /v1/subscriptions/refresh`；
- **配置、接入与维护**：`POST /v1/config/validate`、`POST /v1/config/apply`、`POST /v1/onboarding/discover`、`POST /v1/onboarding/apply`、`POST /v1/network/*`、`POST /v1/maintenance/*`；
- **云配对与同步**：`GET /v1/cloud`、`POST /v1/cloud/enroll`、`POST /v1/cloud/bind`、`POST /v1/cloud/sync`、`POST /v1/cloud/adopt`、`POST /v1/cloud/disconnect`。

## 当前运行接口

### OPL Mini App 连接模块

`opl-netfleet-connector` 是独立 NetFleet App 的轻量连接模块，由已安装 descriptor
声明 `service_status` 视图与固定打开动作。它不管理 NetFleet 安装、进程、网络或订阅。
摘要仅包含当前平台、运行模式、网络接入方式、核心是否运行、是否已配置、是否需要恢复、
本机 App 是否可打开及读取时间。安装可打开与 owner 当前可读是独立事实；连接模块按
owner 的读取时间给出新鲜、过期或不可用状态，超过 15 秒的观测或超过 5 秒的未来时间
不能显示为当前运行模式。过期摘要保留观测时间，不沿用其中的运行、配置或恢复结论。
未知和不可读分别返回明确状态，不使用私有文件补全。
摘要不含设备标识、地址、端口、订阅、节点、policy、日志或凭据。

打开动作只接受空输入，由连接模块调用平台原生能力打开固定 NetFleet App。执行前重新检查本机
安装，返回 `accepted` 仅表示系统接受打开请求，不代表窗口已经呈现、代理启动或网络就绪。
其他运行与配置操作仍在专业 App 中完成。具体本机传输见
[macOS 本机接口](../platform/macos.md#本机接口)。

`status`、`events`、`probe`、`service-probe`、`compile`、`enable`、`disable`、`select`、`refresh` 路由到
同一组业务服务。读取不测速或选路；`probe` 是通道保护探针的显式有界探测；`service-probe` 对已启用的 HTTP、TLS 及流媒体地区资格探针（可按 `egress` 或 `service` 筛选）通过本机代理并发实测并返回脱敏结果，只读不写配置或切换选路；`compile` 只生成候选；
enable 和 select 需完成真实运行与业务回读；disable 按恢复合同退出增强。
refresh 的下载范围和运行应用由共享刷新事务决定，不接受界面自行生成的节点或 Profile。

诊断页提供网站诊断：输入只在浏览器中规范化为域名或 IP，用于筛选 Mihomo 已返回的
活动连接，不发起任意目标请求、不重做规则匹配、不持久保存输入或连接。域名只匹配自身和
子域名，IP 精确匹配；无匹配、截断、读取失败和实际运行异常分别呈现，未捕获到连接不能
推断网站不可达。DNS 与透明代理就绪仅说明当前监听及接管状态，不证明指定网站解析成功、
请求成功或速度达标。实际链路缺失不能推断直连；当前出口状态不改写连接已经命中的链路。
诊断刷新复用现有 status/events/connections 读取，空闲不增加轮询或新 RPC。
`events` 默认只读取持久事件；仅核心日志消费者显式指定 `include_logs=true`
（命令行为 `events logs`）时读取有界核心日志。普通页面仅在展示事件时请求 events。
同页重复状态读取共享在途请求；配置写入后的强制回读必须等待旧读取结束后重新读取，
不能被旧请求合并。卸载页面不再消费异步结果。Dashboard 连接信息只在用户打开时读取，
只保留在本次页面内存，不进入展示缓存。

操作确认按真实行为说明影响：保存订阅元信息和更新面板资源不重启核心；使用中订阅内容
变化、策略应用、网络接入变更和核心/基础包升级可能中断连接。无变化结果明确显示未重载，
完成操作后的读取失败显示为“操作已完成，状态读取失败”，不能将其混同为执行失败或自动重试。
网络接入应用前展示变化分类及影响，不在摘要中回显密码。恢复成功不代表原操作成功。

`status.recovery` 由 `status.control` 投影 `recovery.state` 持有的自动降级恢复请求；存在请求时允许用户执行 disable 取消恢复，界面显示“降级恢复中”。`active` 仍只表示当前实际接管状态，恢复原因与重试时间不能由界面自行推断。

## 首次设置与策略配置接口

首次发现返回预览、阻断原因和发现身份，不覆盖已有有效 policy。确认后重新发现并拒绝
漂移；初始 Policy Source 与 Recovery Profile 的选择归配置 owner。平台可以只准备配置，
或通过明确的接入事务建立基线；准备完成不代表代理启动。

结构化配置提交携带草稿起始 revision。共享配置模型校验当前资源、完整引用、能力依赖
和至少一个启用主用 provider，保留未知字段；配置保存与运行应用的区别必须在界面说明。
未开放运行中应用的平台应拒绝，而不能降格成保存成功。订阅凭据由独立来源 owner 保存，
不混入 policy；文件导入也必须经过校验，不能绕过已有配置应用链。

配置读取的只读字段 `health_probes_shared` 表示 path/guard 是否引用同一个 probe ID，
不进入配置写请求。探针地址的编辑、冲突校验与保留规则见[配置来源与应用解释](management.md#配置来源与应用解释)。

高级配置允许用户在设备已经存在的资源边界内维护 `schema_version: 3` 结构：从当前后端已有稳定命名 subscription 新增或移除 `providers`；使用同一共享地区目录维护 `provider_regions`；新增、移除和命名 `egresses`，设置其 `mode`、资源范围 `scope`、切换门槛与可选 `fallback_egress`（无环回退链，末端固定为直连）；维护 `service_overrides`（将指定服务改绑到已启用 `egress` 或 `direct`）；外部 Profile 模式下维护 `legacy_bindings`；新增或移除 `domain_suffix` 或 `ip_cidr` 的 target-local `routing_rules`（目标为已启用 `egress` 或 `direct`）；以及维护按 `service` 归属的业务实测探针 `service_probes`（HTTP 状态/正文断言、TLS 握手/证书验证、SSH 横幅校验、Disney+/Netflix 地区资格）。配置 owner 同时提供只读 v2 → v3 迁移预览接口，返回服务归属变化、手工 `DIRECT` 移除、探针新归属与回退链差异。规则字段与校验由[产品对象](domain-model.md#配置解耦合同schema_version-3)负责。新增 provider 的稳定 ID 固定使用当前后端 subscription section，地区 filter 固定来自设备 owner 返回的共享目录，浏览器不能提交自定义正则。所有结构变化仍先经过完整 v3 policy validator，并且必须保留至少一个启用的主用 provider 与至少一个已启用出口。

### 手动地区操作

`select_region` 接受稳定 `egress` 和 `region` ID，以及可选布尔值 `reconnect`。选中后同时约束该出口下的全部路由单元，并关闭明确归属本出口且仍走其他地区路径的连接。在同一 mutation lock 内调用单出口定向 `select` 事务（仅对目标出口及其获准候选池测速与验资，不重跑其他无关出口，并在新路径收敛后再原子更新策略快照以避免“已锁区但路径仍显示旧地区”的中间撕裂态；编译产物保留出口 `scope` 全部允许节点，使锁定地区与恢复自动均无需重编译即可即时切换）。owner 只接受当前 active manifest 对该出口授权的地区 ID，拒绝组显示名、`auto` 和直连控制值；写入前仍验证 policy、运行态及保护探针。
status 每个已编译 `egress` 的 `selectable_regions` 来自 active manifest，`can_select_region` 结合当前 policy 开关及 owner 可写状态；UI 不从全局地区目录推断权限。`manual_region_id` 按出口持久保存并投影，用于区分用户锁定地区与实际耗尽降级路径。恢复自动使用 `select_auto` 接口（同样仅重算目标出口，界面在处于 `manual_region` 时直接于“指定地区”旁提供“恢复自动”按钮），遵守[选择合同](selection.md)。


## 浏览器宿主与读取边界

产品界面使用统一固定导航（概览、出口、机场、地区、配置、诊断），按真实平台支持范围呈现能力，不再依赖运行期动态发现可变页面树。各端宿主仅提供窗口/路由挂载、会话认证与受限请求转发，所有状态投影与操作权限直接来自 Control API v1 返回值（OpenWrt 经薄 `rpcd` 代理至 `netfleetd.sock`；macOS 经本机鉴权 HTTP/Unix Socket 直连 `netfleetd`）。读取失败保留已有显示、标明错误并暂停写入；不按前端缓存延续操作授权。

## 展示缓存与操作授权

产品界面可以把最近一次成功读取的 `status`、去除核心原始日志后的 `events`、读取时间
和耗时保存为带 schema 版本的浏览器只读展示缓存。再次打开页面时先显示缓存，同时
读取当前 status/events；成功后原地替换，失败时保留缓存并显示旧数据年龄和刷新失败。
展示缓存不包含 connections，不参与编译、排序、候选资格、回滚、探测、mutation
前置校验或按钮授权。缓存启动和实时刷新失败时禁用 mutation；损坏或 schema 不匹配
的缓存直接忽略，无有效缓存时等待实时读取。缓存不持有插件清单、可执行代码或私有配置。

缓存能力、存放位置和读取时机由平台声明。共同底线是缓存只能延续显示，不能延续写入
授权；读取失败保留可解释的旧数据并停止提交。状态字段与显示含义见[状态呈现](ui-state.md)。

概览的“最近决策”只从成功的 `enable|select|disable` 事件中选取最新记录，同秒按 owner 写入顺序取最后一条；enable 失败保留为诊断事件，不覆盖最近成功决策。失败事件显示 error ID、失败阶段、已记录的选择组/叶子、探针与运行路径摘要，以及 owner 确认的恢复结果。`refresh` 是订阅操作摘要，不覆盖选路决策。事件列表对订阅更新显示实际变化数、失败数和更新结果，延迟标为“不适用”。关闭事件收到明确的 `native_restored` 时显示“已恢复原生配置”；缺少路由字段只代表未记录，不能推断回退。退出直通按实际恢复原因显示“已恢复网络直通”，不显示测量缺失；订阅触发的选优标为“订阅更新后选优”。

## 组件与操作进度

操作结果绑定本次操作身份；父子操作只有身份匹配才合并展示。子操作完成不代表整个
更新结束，恢复成功也不代表原操作成功。运行中、已完成、失败、恢复失败和中断未确认
分别呈现；返回有界脱敏错误，不返回秘密或完整命令输出。进度来自实际执行阶段，
无变化时不虚构后续阶段或百分比，终态时间来自 owner，不能使用读取时间代替。
平台提供哪些进度字段和后台操作接口，见对应平台文档。
组件更新区分替换前准备、正在替换、已取消、已延后和恢复结果。取消请求不等于取消完成，
收起提示也不等于取消；只有 owner 确认恢复成功才显示旧版与运行状态已保留。
用户提示解释原因、当前影响和下一步，原始错误码折叠为技术详情。
配置页面分别呈现本地草稿、设备保存值和运行应用状态；不得从草稿与保存值相同推断已生效。
运行模式切换同时呈现请求的模式、正在执行的阶段和最终确认的实际模式；失败时区分操作失败与网络恢复结果，不能把恢复到原生代理或直连报告成切换成功。收起进度只改变展示，不取消设备操作。

生成拓扑见[编译合同](runtime-and-recovery.md#compiler)，显示聚合见[显示证据](evidence.md)。

## 分流数据更新状态

OpenWrt 原生内置 bundle 的配置 automation 包含 rule_refresh_enabled 和
rule_refresh_interval_seconds（默认 604800，允许 86400–2592000）。status.rule_refresh
投影 supported、enabled、interval_seconds、last_attempt_at、last_success_at、last_ok、
last_error、next_run_at、upstream_commit 与 pending；浏览器不计算调度期限。
rules-refresh 是由现有 scheduler 调用、宿主串行的内部写命令。运行和恢复合同见
[规则数据更新](runtime-and-recovery.md#规则数据更新)。

## 设备维护、自更新与云端同步接口

OpenWrt 控制面通过统一 ubus `opl-netfleet` 命名空间直接暴露设备维护、自治升级与云端同步接口（不再经由外部 plugin host 或 CGI 传输助手）：

- **网络与维护维护接口**：`network_get` / `network_validate` / `network_apply`、`maintenance_get`、`profile_get` / `profile_save` / `profile_delete`、`backup_export` / `backup_restore`、`core_action`、`diagnostics_get` 与 `dashboard_get`，均经过 `netfleetd` 单一写入队列、schema/revision 校验与 Fail-Open 事务执行；
- **组件与自治更新接口**：`components_get`、`components_check`、`components_update`、`components_rollback`、`components_policy_set` 与 `operation_get`。策略保存在 `/etc/opl-netfleet/updater.json`（支持 `notify_only` / `auto_patch` / `manual`、维护窗口与检查周期）；升级同时兼容 OpenWrt 25.12+ `apk` 与 OpenWrt 24.10 / iStoreOS `opkg`（消费 `manifest.json` 中的签名 `.apk` 或伴生 `.ipk`，先通过本地 `/usr/bin/netfleetd` SHA-256、归档/签名校验及 `apk add --simulate` / `opkg install --noaction` 预检，再派生与原进程脱离的 `/tmp/opl-netfleet-upgrade/.../netfleetd-worker upgrade _commit` 执行包替换与 60 秒健康守护，超时未恢复立即自动回退上一版缓存包或进入直连兜底）。对应 CLI 入口为 `/usr/bin/netfleetd upgrade <check|apply|rollback|status|policy>`；
- **云端多站点同步接口**：`cloud_status`、`cloud_get`、`cloud_enroll`、`cloud_bind`、`cloud_sync`、`cloud_adopt` 与 `cloud_disconnect`（`components_get.site_sync` 与 `subscriptions_get.site_sync` 同源返回当前连接状态），对应 CLI 入口为 `/usr/bin/netfleetd cloud <status|enroll|bind|sync|adopt|disconnect>`（支持 `--grant-stdin` / `--token-stdin` 无头接入）。

## 跨站点控制面

`opl-netfleet-cloud` 提供可选的独立 UniFi 风格多站点 Web 控制面。管理台登录时核验身份与访问资格，签发 `HttpOnly`、`SameSite=Lax` 的签名会话 Cookie，线上 HTTPS 使用 `Secure`。浏览器与服务端都从登录时起保留会话 7 天，日常请求不续期。退出登录清除当前浏览器的 Cookie，到期后重新核验身份与访问资格。

数据按稳定 owner ID 分区。控制面支持通过设备端一次性 Gateway 账密登录或 OPL Cloud `device:enroll` 短时授予（`POST /api/v2/client/service-grant` -> `POST /api/v1/agent/enroll`，见 `scripts/netfleet-cloud-enroll.sh`）配对，按稳定 `device_id` 幂等签发单站点 `device_token`（服务端仅保存哈希，路由器不落盘保存用户密码，亦支持 `netfleetd cloud bind --token-stdin` 复用既有设备凭证），并支持设备自主解绑（`POST /api/v1/agent/unenroll`）与云端站点改名（`PUT /api/v1/sites/:id`）。

设备通过 HTTPS 上报 Heartbeat：除脱敏速率、配额、运行模式与 RTT 外，同时向已认证的账号本人投影与 OpenWrt 界面一致的可读中文名称（已启用出口分组、分组探针资格 `qualification`、所属服务、地区与国旗、机场名、选中节点名、选路模式及回退至海外加速/直连降级态）、可用地区列表、本地订阅脱敏清单（严禁携带订阅 URL）、`applied_policy_revision`、`applied_rule_bundle_version`、`rule_bundle_source`、`direct_cdn_degraded_pools`、`policy_summary`（`providers` 主备与启用状态、`egresses` 及 `fallback_egress`/地区筛选、`service_overrides` 生态直连/`direct_mode` 或海外覆写、`service_probes`、`safety` 全局开关 `block_proxy_quic`/`tailscale_bypass`/`direct_cdn_opt`/`rule_bundle_pin`、业务分流规则与自动化策略）及指令回执；未来若扩展免登录局域网展示面仍必须剥离真实 `node_name`。订阅池通过 AES-256-GCM 信封加密存储 `url` 与可选 `info_url`，管理端列表仅返回指纹，并支持经 `POST /api/v1/agent/adopt-subscriptions` 一键将路由器存量本地订阅导入云端池且自动授权当前站点；下发接口 `GET /api/v1/agent/subscriptions`（`authoritative: true`）同时原子同步 UCI 订阅与 `policy.json` 的启用机场集合及主备角色，同时提供 `GET /api/v1/agent/rule-bundle` 与 `GET /api/v1/agent/rulesets/:name` 用于签名规则包和锁定 `.mrs` 镜像下发。 校验失败的订阅逐条跳过并记录 warning。只要收到有效订阅就同步该批有效条目，部分有效的响应保留现有本地集合。

云端同时提供租户级统一策略控制面 `GET / PUT /api/v1/policy`（`fleet_policy`）与设备同步端点 `GET /api/v1/agent/policy`：管理员在云端「统一策略」配置特殊规则分组开关与地区排除、组内业务探针开关与门禁/观测模式、直连生态与全局网络能力开关（`tailscale_bypass`、`block_proxy_quic`、`service_overrides`）、统一分流规则与自动化周期后，心跳响应下发 `desired_policy_revision`，在线站点在 5 秒突发周期内自动拉取并通过本地 `ValidateWithServices`、原子编译、OpenWrt nftables 例外同步与选优接管统一收敛，同时完整保留各站点私有的 `providers`、本地订阅缓存、`recovery_profile`、`fail_open` 与单站临时 `manual_region`。针对机场并发连接/IP 限制，订阅模型支持 `max_concurrent_ips` 与 `billing`（`subscription` | `buyout`），由控制面跨网关站点（`1` IP/站）与处于激活态的移动端选择性合成订阅（`GET / POST /api/v1/mobile-bundles`、`PUT / DELETE /api/v1/mobile-bundles/:id`、`POST / DELETE /api/v1/mobile-bundles/:id/token`，按 `reserved_ips` 计席位）统一执行原子并发席位核算，超限时拒绝分配并返回 `409 subscription_ip_limit_exceeded`。每个激活的移动合成包通过独立 43 字符凭据提供免会话拉取端点 `/api/v1/mobile/:token/stash.yaml`（及 `profile.yaml?target=mihomo`）、`/api/v1/mobile/:token/providers/:sub_id.yaml`（严格限制在 `bundle.grants` 子集内，越权请求返回 `403`）与 `/api/v1/mobile/:token/rulesets/:name.mrs`，支持双主用 `smart` 零后台探测优选 + 按量灾备 `lazy` 零流量待命及回家 Wi-Fi `ssid-policy` 直连释放席位。云端亦提供单站点 `PUT /api/v1/sites/:id/config`、`POST /api/v1/sites/:id/actions`（订阅分配、机场主备、出口切区/自动、运行模式切换、立即刷新/选优、软件检查/升级）与跨站点批量动作 `POST /api/v1/sites/actions`（向名下在线/纳管站点一键下发 `check_software_update` / `apply_software_update` 并过滤离线或已最新站点），并在 `POST /api/v1/agent/command-receipt` 收集回执；待执行期或改配后 90 秒窗口内心跳自适应加密至 5 秒，空闲恢复 60 秒。

`site-sync` 由 Go `netfleetd` 主守护进程（`core/internal/sitesync`）托管并默认随平台安装启用（未绑定云端前保持静默空闲、不发起外联）。配对、订阅收编、手动心跳同步与解绑可直接通过 LuCI 主导航的「系统与更新 → 云端多站点同步」卡片、`cloud_*` RPCD、Control API v1 `/v1/cloud/*` 或 `/usr/bin/netfleetd cloud <status|enroll|bind|sync|adopt|disconnect>` 命令执行；多账户订阅来源在 `status` 与 `subscriptions_get` 中统一以 `Name · Alias` 格式化展示并与云端下发结构保持一致。云端网络请求在设备网络变更锁之外运行；全部下发配置与订阅写入均服从设备 owner 的配置 revision、网络变更锁、本地 Fail-Open 编译与保护探针检验，远程切换运行模式到 `mihomo`/`openwrt` 若导致云端 15 秒内不可达且未显式允许离线断开，会自动回滚以防失联。站点专属底层网络、上游 DNS 与 `reboot`/`sysupgrade` 等不可逆固件动作继续由设备本地持有，不向云端开放。

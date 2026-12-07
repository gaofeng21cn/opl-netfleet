# OpenWrt 平台实现

本文拥有 OpenWrt 的运行宿主、网关与接管、配置和私有存储、管理传输、页面资源、软件包
及系统集成机制。共享对象、业务算法和恢复顺序归[当前架构](../architecture/overview.md)，
共同交互归[界面设计](../design/ui.md)，能力适用性归[能力表](../product/capabilities.md)。

## 平台组合

核心控制面源码位于 `core/`（静态编译 Go 二进制 `/usr/bin/netfleetd`）；OpenWrt 平台适配位于 `core/internal/platform/openwrt` 与 `openwrt/`，保留基于 GPLv3 Nikki `mixin.uc`/`hijack.ut` 的原生网关与 nftables TProxy 模板（[ADR 0006](../decisions/0006-nikki-gplv3-boundary.md)），模型、选择、热重载、订阅与 API 合同由 `netfleetd` 统一拥有，不依赖 UCI/procd 复制业务规则。evidence 仅写持久路径 `/etc/opl-netfleet/evidence.json`，订阅更新记录独立保存到 `/etc/opl-netfleet/subscription-history.json`（私有权限同目录原子替换）。

## 软件包、更新与部署输入

### 软件包组合与二进制交付布局（`manifest.v3` / `direct-binary`）

默认 OpenWrt 产品收敛为**按 CPU 架构静态交叉编译**的签名包组合（`opl-netfleet` 与 `luci-app-netfleet` 标为目标架构，如 `aarch64_generic`），配合单一架构匹配的代理核心包 `mihomo-meta`，彻底废除纯源码 Release Bundle、`noarch` 23 插件体系及 zero-SDK `.ipk`：

- **`opl-netfleet`**：内含静态编译 Go 常驻控制面 `/usr/bin/netfleetd`（`CGO_ENABLED=0`）、init 脚本（`/etc/init.d/opl-netfleet`、`/etc/init.d/opl-netfleet-core`）、thin `/usr/libexec/rpcd/opl-netfleet`（转发 Control API v1 Unix Socket 请求）、Nikki GPLv3 网关模板（`/usr/share/opl-netfleet/nikki/{hijack.ut,mixin.uc}`）及纯数据基线（`/etc/opl-netfleet/{policy.example.json,probes.v1.json,policy-sources/base-v2.json,rulesets.lock.json}`），依赖系统运行时工具（`curl`、`ca-bundle`、`flock`、`ip-full`、`nftables-json`、`kmod-nft-socket`、`kmod-nft-tproxy` 及仅供 Nikki 模板渲染使用的 `ucode`/`utpl`），不再依赖 `yq` 或微内核 UCode 扩展包。
- **`luci-app-netfleet`**：声明 `+luci-base` 与 `+opl-netfleet`（APK 目标附带可选 `luci-app-attendedsysupgrade` 与 `uclient-fetch`），通过 `stage-assets.sh` 安装按产品版本号目录隔离的纯静态前端资源（`/www/luci-static/resources/netfleet/<version>/` 与 `/www/luci-static/resources/view/netfleet/`）、菜单及 rpcd ACL。
- **三类纯数据叶子扩展边界**：仅支持业务资格探针包（`probes.v1`）、服务目录与锁定 MRS 规则集（`base-v2`/`rulesets.lock.json`）与独立前端/Zashboard 静态资产，不运行第三方可执行插件。服务契约与叶子边界见[模块与叶子扩展](../architecture/extensions.md)。

### 版本化分发

`scripts/netfleet-package-build.sh` 通过 OpenWrt SDK 构建按目标架构静态编译的签名包与索引，产出符合 `opl-netfleet-package-manifest.v3`（`delivery_model: "direct-binary"`）的候选目录：

- **OpenWrt 25.12+（`apk`）**：通过 `openwrt/Makefile` 构建签名 `opl-netfleet-*.apk`、`luci-app-netfleet-*.apk` 与 `mihomo-meta-*.apk`，以及同私钥签名的 `packages.adb`、`index.json` 和 `opl-netfleet-apk.pem`。

NetFleet 自有包的 `PKG_VERSION` 由 `product-version.json` 维护并通过 `scripts/prepare-product-release.py` 同步，不再维护多插件版本矩阵或 `.ipk` 发布。

`scripts/install-netfleet.sh` 用于签名包源引导与安装/升级：安装签名公钥 `/etc/apk/keys/opl-netfleet-apk.pem` 与 `/etc/apk/repositories.d/opl-netfleet.list`，先预下载并验签目标 `.apk` 与签名索引 `packages.adb` 到临时本地仓库再优先尝试 `--no-network` 离线升级（升级前校验数据面干净退出，升级后恢复原核心 `opl-netfleet-core` 启停意图并保持常驻控制面 `opl-netfleet` 启用与就绪）。该脚本不写入 policy、订阅或 Nikki mixin，也不隐式接管网络；当目标机已安装 `mihomo-meta` 或存在 `/etc/init.d/nikki` 时不主动替换已有核心。

OpenWrt 默认 package lifecycle 会启动新安装或升级后的 init script；因此首次安装时仅启用常驻控制面 `opl-netfleet` 并显式停止与禁用数据面 `opl-netfleet-core`，升级则预先快照，并在 `postinst` 按原有核心启停意图恢复 `opl-netfleet-core`（运行态轮询等待就绪）的同时始终保持控制面 `opl-netfleet` 启用和就绪。

### 原生固件更新

网页固件安装由 OpenWrt 的 ASU 与 sysupgrade 完成，Feed 元数据同时兼容 owut；不调用虚拟化宿主，也不属于
NetFleet 代理运行命令。LuCI 的系统更新扩展复用已安装的 Attended Sysupgrade 页面和
官方构建服务，补充第三方 repository 与公钥；明确的系统更新权限与安装点击才允许刷写。
包的普通安装、更新和 NetFleet 恢复命令不触发固件升级。

APK Feed 同时提供从同一签名索引生成的 `index.json`，
供 owut 读取候选包版本。JSON 是发现投影，包信任仍由 APK 签名索引与受信任公钥建立。
发送给公共构建服务的 repository 必须是无凭据的 HTTPS URL；私有输入留在设备备份中。

升级保留 NetFleet 当前配置、订阅缓存、独立更新的核心程序和服务启用意图。镜像构建前
排除的已安装 Argon 包只允许从上游精确 Release 的 SHA-256 取得原归档，随配置备份离线
恢复；其他缺失包由 ASU 拒绝，不跳过依赖或签名。首次启动在网络 owner 启动前核对保留
输入、恢复这三个限定包及服务意图，避免首次安装脚本重置主题或启用已禁用的 Nikki。
升级前检查实际备份空间；备份或恢复条件不满足时不写固件。自动恢复旧固件依赖设备自身
能力，本扩展不承诺通用双分区回退。实例的可选宿主备份仍由私有运维流程拥有。

空白设备所需的 `mihomo` 由同一签名 feed 中的 `mihomo-meta` 提供；包名、虚拟依赖和
`/usr/bin/mihomo` alternatives 复用 Nikki 的约定。核心来自官方固定版本预编译资产，
`openwrt/mihomo-meta/source.json` 是版本、架构、下载摘要和对应 GPL 源码的唯一来源，
VM 与 SDK 都消费它。SDK 只校验、解压和封装，不编译 Go。核心包安装来源记录，
发布 manifest 同时提供固定源码入口和包装实现入口；不把 Nikki 服务作为依赖安装。
同一官方静态 ARM64 核心可封装为 `source.json` 明确列出的 `aarch64_generic` 与
`aarch64_cortex-a53` 包；APK 元数据必须与目标 `/etc/apk/arch` 一致，不把编译器
`apk --print-arch` 的通用 CPU 名称当作设备包架构。`scripts/netfleet-package-build.sh` 默认为 `build_target_arch`（`aarch64_generic`）生成主 Feed（`packages.adb` / `index.json`），同时为 `source.json` 中声明的其他兼容架构（如 `aarch64_cortex-a53`，可通过 `--extra-arches` 覆盖或置 `none`）分别用 `NETFLEET_PKG_ARCH` 与 `NETFLEET_CORE_ARCH` 重编并签名对应架构的 `opl-netfleet-<ver>-<arch>.apk`、`mihomo-meta-<ver>-r1-<arch>.apk`、`packages-<arch>.adb` 与 `index-<arch>.json`，统一登记在 `manifest.json["arch_variants"]` 并由 `scripts/verify-netfleet-release.py` 全量校验。`scripts/install-netfleet.sh` 会自动识别设备 `/etc/apk/arch`（支持 `NETFLEET_APK_ARCH` 覆盖）：主架构设备直接使用主 Feed，其他已宣告变体架构自动下载校验对应 `packages-<arch>.adb` 与架构变体 APK，按标准包文件名暂存并离线验签后安装升级。构建入口的 `--core-only --core-arch`
只封装这一核心，不重建其他组件；架构变体必须独立验签、验证安装与回退，并证明核心
字节与已获运行资格的固定资产一致。静态 `CGO_ENABLED=0` Go `netfleetd` 在兼容同 `GOARCH`（如 `arm64`）变体间安全复用；其他目标必须先增加对应经验证资产，不能
把 ARM64 核心标为 `noarch`。已安装的 `mihomo` 提供者满足依赖时，NetFleet 定向升级不升级或替换它，核心更新仍是独立显式操作。

### 设备端组件维护

LuCI 的“系统与更新”及 Control API v1 `/v1/components/*` 入口统一展示核心软件版本（`opl-netfleet`、`luci-app-netfleet`、`mihomo-meta` 运行与安装版本、内置 Zashboard）、自动更新策略及系统软件源与 OPL NetFleet Cloud 多站点同步状态；软件包自身升级由原生 `apk`、`scripts/install-netfleet.sh` 或设备自治升级事务（`netfleetd upgrade apply` 派生 `netfleetd-worker _commit` 并带 60 秒健康守护与自动回退）完成，`openwrt/Makefile` `preinst` 在停用并确认服务后清理旧版薄壳软链接；核心与规则数据受签名与 SHA-256 校验保护，安全与 fail-open 边界见[打包合同](../architecture/packaging.md#更新与恢复)。

首次安装与升级不改变既有配置或隐式接管网络；已有 Nikki 的设备可复用当前原生 Profile 和有效 subscription cache，空白设备由原生网关维护订阅和配置，用户确认后才创建 `/etc/opl-netfleet/policy.json` 并启用。`postinst` 仅刷新 `rpcd` 并在超时低于 300 秒时同步调整 `rpcd`/`uhttpd` 执行上限、在原运行状态下等待 `netfleetd` `ready=true`。`policy.example.json`、`probes.v1.json`、`policy-sources/base-v2.json` 与 `rulesets.lock.json` 为包拥有的只读基线；用户 `policy.json`、订阅、mixin、生成 Profile 与 `evidence.json` 保留在私有目录，package 升级不覆盖。

原生核心使用 NetFleet 自有 init/procd 服务，首次安装停止并禁用。卸载前置脚本先停止并回读本包注册的 procd 核心；
存在不匹配的服务身份或无法确认停止时拒绝卸载。没有 Nikki 配置或服务的设备不调用
Nikki 退出事务；有 Nikki 时仍执行原有恢复与卸载检查。`/etc/opl-netfleet/native/` 的
来源、缓存与 stage 属于用户私有输入，不进入 package，卸载不删除这些数据。

官方 SDK 解压后尚未生成 `.config`。发布准备入口只执行 `defconfig` 并回读目标 package
架构，不下载或扫描 feeds。LuCI package 仅包含插件宿主、传输适配、菜单和 ACL，
使用标准 OpenWrt `package.mk` 显式安装这些文件，不依赖 `luci.mk` 或 LuCI host build
dependencies。准备完成的 SDK 才能交给 package builder，因此首次发布不承担无关 feed
clone 和 package index 成本。
这些 package 只有脚本、静态资源与官方预编译核心，定向构建使用 SDK 的 `NO_DEPS=1`，
不重建整套内核模块；APK 的运行依赖仍完整保留，由设备包管理器从签名 feed 解析安装。

GitHub candidate workflow 必须先把用户选择的 `source_ref` checkout 为一个精确提交，再以
该 checkout 的 `HEAD` commit/tree 构建；workflow event 自身的 `GITHUB_SHA` 不能冒充
package source。workflow 只产生短期候选，不直接创建 Release。候选必须在同一 commit/tree
的干净 ARM64 OpenWrt VM 中通过候选目录提供的临时 feed 和同一 bootstrap 完成签名安装及
重复升级事务，再完成数据库回读、installed bytes、LuCI/RPC、首次设置、
退出恢复和卸载验证，之后才允许发布入口创建不可变 Release。发布入口重新读取远端主线，
只接受已被该主线包含的候选提交；后续无关提交不要求重建已经通过资格验收的同一候选。发布完成后必须从公开 Release
重新下载全部文件，校验文件集合、逐文件摘要以及 manifest 中的 source commit/tree，才可
报告发布成功；已有 Release 不允许覆盖资产。VM 的 HTTP feed 覆盖只允许用于本机受控资格
验证，公开安装入口默认只接受 HTTPS。NetFleet 主包随架构静态编译封装，发布验收与升级优先匹配 `manifest.json` 的 `build_target_arch` / `package_arch`，并在非主架构设备上由 `install-netfleet.sh` 精确消费经校验的 `arch_variants[arch]` 变体索引与签名 APK。

术语固定：OPL Instance 是用户私有 desired-configuration 权威；deployment bundle
只是从该权威生成、供部署器消费的四文件产物，不是第二个 Instance，也不得手工维护。
当前 CLI 的 `--instance <dir>` 是既有参数名，只读取 deployment bundle。

deployment bundle 只服务于多设备 Fleet、精确复现或需要预先声明平台参数的运维场景，由本机私有 renderer 准备：公共 provider/subscription/platform 声明与
命名 target overlay 合并，并在本机秘密边界内生成部署器现有的
`policy.json`、`subscriptions.json`、`nikki-mixin.yaml`、`platform.json` 四文件。公开仓库
不定义实际 target 名称、数量、地址或拓扑；共享机场、policy、能力和地区与 target-local
身份、网络和上游 DNS 差异由 private Instance 分别拥有。Nikki 后端仍由 Nikki 拥有订阅
URL/token、下载、缓存和 metadata，NetFleet 调度官方 refresh；原生后端使用 NetFleet
自有订阅路径，两者不同时维护同一份运行输入。渲染结果仍交给 canonical deploy
owner 完成校验、snapshot、compile、activate、rollback 和 target-local
readback。部署器可从已校验的 package 目录或 GitHub Release 本机缓存读取同一代码
载体；目标端按 `apk/opkg` 安装，声明式路径仍由同一部署事务负责 snapshot、compile、activate、
rollback 和 owner readback。代码包与 deployment bundle 相同重放时不得刷新订阅或切换数据面；
跨目标只复用 package，不复用设备状态。

部署性能合同：package 模式必须在一次包管理器事务中安装完整 NetFleet 产品集合，
避免重复进程、锁和依赖解析；host 部署器必须输出准备、传输加目标事务和总耗时，
这些指标只用于运维观测，不参与选择或激活决策。重复部署在身份和文件校验通过后
直接返回 `already_installed`，不得重新安装 package。

### 固定架构包维护

独立固件与签名包升级均由原生 `apk` 在系统包管理器事务内执行：升级前 `preinst` 与 `prerm` 检查运行状态及数据面干净退出，安装完成后 `postinst` 刷新 `rpcd`、按升级前记录恢复数据面核心 `opl-netfleet-core` 启用意图（原运行态下轮询等待就绪），并保持无副作用的常驻控制面 `opl-netfleet` 启用与就绪。所有私有配置、订阅缓存、规则锁与证据保留在 `/etc/opl-netfleet/` 与对应数据目录。

源码部署与本地开发候选共享相同的 `/usr/bin/netfleetd` 二进制与只读叶子基线；代码升级不要求重新生成 deployment bundle 或刷新订阅。实际耗时以目标机包管理器与 owner 回读为准，完整 VM qualification 时间不是设备升级耗时。

## 运行后端、网关与迁移

后端选择和 namespace 见[产品对象](../architecture/domain-model.md#后端与订阅归属)。两种后端共用相同的编译、热重载（`PUT /configs?force=true`）与选择流水线。Nikki 模式调用官方 `/etc/init.d/nikki` 服务；原生模式由 `/usr/bin/netfleetd gateway` 子命令及 `/etc/init.d/opl-netfleet-core` 管理，不增加第二控制器。

原生服务使用固定版本的 Nikki `mixin.uc`、`hijack.ut` 和所需辅助模块。上游来源与
许可证保留，UCI namespace 和受控路径映射到 NetFleet。gateway 从当前 Profile、
私有 JSON mixin 与 UCI 投影生成 effective config；按开关替换列表和对象后再合并，
不能把原生配置与派生配置的 DNS 或规则列表重复累加。

当前支持 IPv4/IPv6 的 TCP 与 UDP TProxy，以及路由器本机和 LAN 的 DNS 接管。
默认使用 redir-host；TUN、auto-route、auto-redirect 和 redirect 模式不在当前支持面。
这是 NetFleet 的 OpenWrt 接管、排他与清理边界，不是 Mihomo 缺少这些功能；当前
配置界面也不提供未经该生命周期适配的模式切换。
不满足监听器、后端排他或路由身份前提时拒绝接管，不借机修改 WAN/LAN 地址或默认路由。

`prepare` 只读取已选 Profile 并生成候选 JSON，经真实 `mihomo -t` 后原子安装到
`/etc/opl-netfleet/native/run/config.yaml`；扩展名供既有适配器使用，正文仍是 JSON。
procd 直接持有 Mihomo 子进程，并提供有限 respawn。gateway 通过精确命令、真实 PID、
私有 Unix controller 和服务 cgroup 确认运行 owner；LAN controller 仍由 API secret 保护。
同服务的轻量生命周期实例订阅 procd 的真实 service 通知，在通知回调退出后调用同一
加锁 reconcile：核心退出时清理截获，新核心就绪后重新 attach，重试耗尽时保持直通。
它不测速、不选路，也不构成核心存活证据。正常 restart 等待旧核心退出后才启动新核心。

`attach` 给原生核心最多 120 秒加载地理规则和发布控制器。等待期间流量继续走现有网络，控制器就绪后立即继续。

`attach` 在核心就绪后渲染上游 nft 模板，先检查规则语法、既有 table/路由冲突，再写入
本 owner 的 IPv4/IPv6 策略路由和 `inet netfleet` table。cgroup 排除避免核心流量再次
进入自身代理。路由身份、受影响地址族与原 bridge 参数写入私有 ownership 对象，
只用于本 owner 的清理，不作为另一个网络配置源。

本机 TCP Reset 若没有所属 socket，必须沿原始出口发送，不能被本机 TProxy 再次
截获。否则旧上游连接收不到内核对无效 ACK 的 Reset，源端口复用时新连接可能一直
重传 SYN。该例外只处理无 socket 的 Reset；有 socket 的 Reset 与正常 TCP/UDP
仍遵循原有选路。规则由基础 gateway 的模板生成，不修改 DSCP、用户规则或上游连接的业务内容。

停止和失败收口先删除拦截，再撤销本 owner 的策略路由并恢复其修改的 bridge 参数。
发现不明来源 table、身份不匹配或无法回读清理结果时报告失败，不清除其他 owner 的状态。
服务正常退出、崩溃后的恢复与停止都必须取得实际运行或清理证据；不能用 procd 注册、
配置文件或源码存在代替就绪。VM 只证明其隔离环境内的路径，真实设备与发布包另行验收。

维护边界由常驻 `netfleetd` 写队列及 `openwrt/Makefile` 生命周期钩子统一拥有：升级或停止前先保存原运行状态与选择并确保核心与网关安全退出，恢复后验证同一配置身份与运行状态；Nikki 运行独立原生 Profile 时只暂停/升级 `opl-netfleet` 控制面而不中断 Nikki。

网络表单、配置备份恢复和显式核心维护均经 Control API v1 进入同一 `netfleetd` 写队列，不直接手写生成 nft/路由对象。失败恢复原文件和运行状态，无法证明恢复时停止核心并执行正式清理。Zashboard 资源更新只交换经校验的静态目录，不重启核心或修改连接凭据；各事务边界见[设备独立管理](../architecture/management.md)。

### Tailscale 旁路与系统防火墙边界

- **NetFleet 负责代理与 TProxy 旁路层（`policy.main.tailscale_bypass` 与固定直连 CIDR 内核同步）**：开启 `tailscale_bypass`（默认开启）时，编译期注入 `tailscale-direct` 直连规则（`tailscale.com`、`tailscale.io`、`ts.net`、源/目的端口 `41641`、Peer Relay `UDP/40000` 与 `UDP/3478`），并在运行时自动同步 OpenWrt UCI `netfleet.proxy.tailscale_bypass=1`、`bypass_dscp=4` 与 `router_access_control` 的 `services/tailscale` cgroup 白名单；`table inet netfleet` 内核模板排除 `100.64.0.0/10`、`fc00::/7`，不将 `tailscale0` 纳入 `lan_inbound_device`，并跳过 `UDP 3478/40000/41641` 流量（仅非常规自定义端口需另行调整 `proxy_udp_dport`）。同时，`enable`、本地 `config_apply` 与云端 `fleet_policy` 热重载会把策略 `routing_rules` 中 `kind: "ip_cidr"` 且 `target: "direct"` 的 IPv4/IPv6 网段自动同步至 UCI `netfleet.proxy.direct_bypass_ip` / `direct_bypass_ip6`，并在 `table inet netfleet` 中投影为 `@direct_bypass_ip` / `@direct_bypass_ip6` 绕过规则，若 `nft -c -f` 校验或重载失败则随事务原子回滚。此外，`netfleetd gateway attach` 会自动查询 `lan_inbound_device` 对应的 IPv4 网段并在 TProxy 路由表写入 `throw <cidr>`（记录于 `ownership.json`，停止/清理时对称删除），确保当 Tailscale 开启 `net.ipv4.conf.all.src_valid_mark=1` 时，带 TProxy `fwmark` 的 LAN 入站包反向源地址校验能退回主路由表而不被误判为 martian 丢弃。
- **OpenWrt `fw4` 负责 `tailscale0` 系统防火墙入站与跨区转发**：Linux nftables 对同钩子上的多张表独立求值，`table inet netfleet` 的旁路与 `tailscaled` 自建的 `table ip filter` 规则都无法覆盖 `table inet fw4` 默认的 `input`/`forward` `REJECT`。是否允许经 `tailscale0` 管理路由器或访问 LAN 属于操作系统防火墙安全策略，且必须在 NetFleet `disable`、卸载或故障清理回到 DIRECT-first 时持续生效，因此 NetFleet 不修改 `/etc/config/firewall`；`diagnostics_get` 仅在检测到已启用的 `tailscale*` 接口缺少 OpenWrt `fw4` 规则时返回只读告警 `tailscale_fw4_zone_missing` 提示排查。
- **标准 OpenWrt `fw4` 基线**：在 OpenWrt 25.12+ 启用 Tailscale 入站管理或宣告子网路由时，应在 `/etc/config/firewall` 配置独立 `tailscale` 区域（`list device 'tailscale0'`、`input 'ACCEPT'`、`output 'ACCEPT'`、`forward 'REJECT'`）及 `tailscale ↔ lan` 双向转发；不在 `tailscale` 区域开启 `masq '1'`（保留 `tailscaled` `ts-postrouting` 对 `tailscale0 → br-lan` 的 SNAT），非 Exit Node 场景不配置 `tailscale → wan` 转发；提交前以 `fw4 check` 校验再执行 `/etc/init.d/firewall reload`。

### 首次设置与迁移

`setup.native` 为空白设备提供 `native-setup-get`，只读检查依赖、现有 owner、私有配置和可达上游 DNS。
显式 `native-setup-apply` 绑定该 revision，建立私有 UCI、随机 controller secret、
订阅与 DNS 配置，下载并验证订阅后启动正式 gateway。只有 gateway 与共享 onboarding
发现都可回读时才启用开机服务；成功结果明确 `onboarding_required=true`，随后由用户
确认共享接管预览。它不覆盖已有 Nikki/native 配置，不让软件包安装隐式启用代理。

`migration-get` 只读识别正在工作的 Nikki、当前 policy、订阅、恢复 Profile、私有 mixin、
Profile 引用的资源与 Dashboard。准备目录中保留完整订阅和所需资源，只映射当前受控
Nikki 路径到原生目录；不会从品牌名猜配置，也不靠重新下载取代已有可用输入。

`migration-apply` 必须明确确认且 revision 未变。它在共享设备锁内保存原 UCI、
后端选择、policy/evidence/events、服务与开机状态；先通过源业务探针，再暂停 supervisor，
停止并清理 Nikki，安装私有原生投影后切换 selector。原生恢复配置就绪后执行同一个
`compile -> enable -> status/probe`，全部通过才启用原生开机服务和 supervisor。
成功后 Nikki 不再运行或自动启用，原配置仍保留，不建立双写或运行时自动回落后端。

迁移失败先确认原生拦截已清理，再恢复原文件、selector 和 Nikki 启动状态，使用已接受
缓存恢复旧 runtime 并回读 Profile 与业务。清理或恢复不能证明时保留隔离恢复目录，
返回真实 blocker，不删除证据或重启设备。首次设置失败同样恢复设置前状态，不伪造
一个原本不存在的旧运行 owner。

## OpenWrt 运行模式

`activation` 的 `set-mode` 使用 `openwrt`、`mihomo`、`netfleet` 三个值，分别映射共享运行合同的直连、原生代理与增强代理。请求绑定当前模式、代码 revision、写权限和网络锁；重复选择已确认模式不重启核心。
候选组缓存重置通过 Mihomo 官方 DELETE 接口执行。瞬时连接失败或服务暂不可用允许一次幂等重试；认证、缺失组及不支持的请求直接失败，不跳过失败组继续激活。失败详情保留候选组、HTTP 状态、传输错误码和尝试次数，禁止仅以通用重置错误丢弃断点证据。

## 故障清理与就绪检查

- 基础 gateway 清理必须尝试撤销全部自身接管，确保不遗留 DNS、TPROXY 或策略路由劫持。

LAN ingress 以 effective `allow_lan`、TCP/UDP `7892` wildcard listener 和所选后端 nft TProxy rule 为准；DNS 接管以 effective `dns_enabled`、TCP/UDP DNS listener 与所选后端要求的 DNS redirect chains 为准。原生后端还通过进程内 UDP socket 在一秒内查询自身 DNS 端口：gateway 在生成配置中为保留命名空间 `health.opl-netfleet.invalid` 添加 `+.health.opl-netfleet.invalid: rcode://name_error` nameserver policy；该内部规则不进入用户可编辑的域名规则，TXT 查询经过正常 DNS resolver 并在本地返回 NXDOMAIN，不访问上游。探针校验响应 ID、问题与完整报文，只把该预期应答当作本地处理链健康；它不代表外部域名解析或业务成功。Nikki 后端仍使用保护探针域名经路由器 resolver 的解析证据。一次 backend 回读共享 `/proc/net` 监听快照和 nft table 快照，并直接调用既有 gateway service，不启动第二个宿主进程，也不复用跨轮缓存。

原生健康读取从 procd 回读核心命令身份，并复用本次 nft 表快照核验 DNS/TProxy；快照保留表、链与规则表达式，但不展开健康判断不消费的集合元素。需要成员证明的接管与选路读取仍保留集合内容；状态页不为就绪判断重复计算完整配置摘要。显式 gateway 状态仍提供配置摘要，观察之间不缓存健康结果。

服务状态读取使用文件 API 和有界 ubus 调用；自启动选择仍由 rc.common 的 enabled 动作确认。同次状态或调度观察复用已读取的核心身份，下一次调用重新读取，不缓存健康结论。

## 平台适配边界

OpenWrt 端由常驻 Go 守护进程 `/usr/bin/netfleetd`（`/etc/init.d/opl-netfleet`）统一承担模型、订阅、编译、并发探针、选路、内存调度与 Control API v1 服务（监听 `/var/run/opl-netfleet/netfleetd.sock`）。系统专用细节保留在极薄适配边界内：

- **网关与拦截模板**：`core/internal/platform/openwrt/gateway.go` 调用内置固定的 Nikki `hijack.ut` / `mixin.uc` 模板及系统 `utpl`/`ucode`/`nft`，继续遵循 [ADR 0006](../decisions/0006-nikki-gplv3-boundary.md)，不复制或重写 nft 规则引擎；
- **UCI 与服务控制**：`core/internal/platform/openwrt/platform.go` 与 `daemon.go` 通过标准系统命令接口读取 UCI 配置、操作 `procd` init 服务及校验核心运行时，不引入外部 `yq` 工具或跨进程 `pending.json` 锁状态；
- **CLI 与离线生命周期兼容**：`/usr/bin/netfleetd action [--socket ...] [--state-dir ...] <action>` 同时支持在线转发至守护进程与核心停机期的离线声明式维护（如 `validate`、`compile`、`prepare-recovery`、`disable`），供 `openwrt/Makefile` 钩子与 `deploy-openwrt-remote.sh` 调用。

## 管理接口与浏览器宿主

### 薄 `rpcd` 代理与访问边界

`/usr/libexec/rpcd/opl-netfleet` 与 `/usr/share/rpcd/acl.d/luci-app-netfleet.json` 仅作为 ubus 访问控制与 HTTP 转发薄层，将 LuCI 提交的 `status`、`events`、`connections`、`probe`、`config_*`、`enable`、`disable`、`select_auto`、`refresh` 等标准方法转发至 `/var/run/opl-netfleet/netfleetd.sock` 对应的 Control API v1 接口。所有写请求在 `netfleetd` 单写入队列中顺序执行，并返回带新鲜 revision 与脱敏错误信息的强类型响应。

前端资源由 `openwrt/luci-app-netfleet/stage-assets.sh` 在构建期放入带产品版本号的路径（`/www/luci-static/resources/netfleet/vX_Y_Z/`）并在 `overview.js` 中按版本精确加载，保证软件升级后浏览器自动避开旧版静态缓存；组件与扩展契约见[模块与叶子扩展](../architecture/extensions.md)。

`native_setup_get / native_setup_apply` 为没有已配置后端的设备提供首次接入：预检只读，
apply 接受绑定 revision 的明确确认和一份私有订阅输入，完成来源下载、原生核心与数据面
就绪后进入现有 onboarding。已有 Nikki 或原生 owner 时拒绝覆盖；已有 Nikki 的迁移使用
独立 `migration_get / migration_apply`，不能借首次接入隐式替换运行 owner。

`subscriptions_get / subscriptions_set` 是当前经过 LuCI 认证的原生订阅管理接口，分别用于读取
和保存单项来源或删除。`get` 返回 `managed_by`、revision 和来源列表，包括当前
`url/user_agent/info_url` 编辑值、缓存身份、节点数、更新时间、配额及 pending 状态，不返回节点正文。
`set` 的私有请求为 `{revision, source:{id,name,url?,user_agent?,info_url?,prefer?}, delete?}`；
编辑表单显示当前真实地址和 User-Agent；未提交的字段由 owner 保留。来源修改不立即重启或下载，
运行继续使用上次可用缓存，`pending_update/cache_current/using_previous_cache` 明确区分待更新
与已接受缓存；只有显式更新成功后新来源才生效。`subscriptions_refresh` 只接受稳定来源 ID，
未被 policy、恢复配置或当前 Profile 引用的来源只下载并校验缓存，不重启；使用中的来源复用完整 refresh 事务，
只下载指定来源；全局更新才遍历相关机场。LuCI 每项更新先确认，成功后重读订阅和配置资源选项。
删除仍被 policy、当前 Profile 或运行配置引用的订阅必须拒绝。Nikki 模式继续打开 Nikki
原有订阅管理，不能同时写两份来源配置。

LuCI 在机场页和配置的机场区提供同一个订阅管理入口，新增、编辑、删除均调用上述 owner。
订阅来源持久保存在设备 UCI，接受后的正文保存在设备私有缓存；打开管理器不下载或测速。
页面预读取管理来源列表，仅在当前页面内存中复用，返回和再次打开直接显示；保存、删除、更新后
失效并读取 owner 新状态。浏览器不持久保存凭据，也不复制一份可写来源配置。
配置的基础接入区提供后端迁移：`migration_get` 返回 ready、revision 和缺失条件；
`migration_apply` 接受 `{revision,confirmed:true,backend:"native-mihomo"}`，执行当前后端
迁移事务。成功后重读真实 status/config；失败必须显示 owner 返回的 rollback 结果，不把
请求结果后重读真实 status/config；失败必须显示 owner 返回的 rollback 结果，不把
请求结束、浏览器超时或旧数据显示为迁移成功。上述管理请求与配置文件/备份传输统一通过 rpcd 进入 `netfleetd` 同一全局 mutation lock 与维护 owner 校验。

### 独立设备管理接口

管理对象与恢复边界由[设备独立管理](../architecture/management.md)负责。
`network_get` 按需返回当前
原生网络配置、revision 和已有接口资源；`network_validate / network_apply` 接受
`{revision,settings}`，其中 `settings` 分为 `dns / lan / router / listeners / advanced`。DNS 包括
普通、引导、代理节点与直连解析上游，以及精确域名和域名后缀的解析覆盖；LAN 包括入口接口与
按 IPv4/IPv6、MAC 匹配的代理和 DNS 接入规则；监听包括 HTTP/SOCKS/mixed 端口与认证。
读取不返回密码，只显示是否已配置；编辑未提交密码时保留原值。该接口不接受代理模式、
WAN/LAN 地址、默认路由或任意 UCI 字段，也不修改 policy。校验与应用拒绝旧 revision，
应用结果区分已保存、已重启回读及失败恢复，不能以 HTTP 请求完成代替网络就绪。

`maintenance_get` 按需返回本地 Profile 清单、引用与可编辑状态、revision、核心可执行
维护动作和备份格式，不返回文件正文或凭据。`profile_get/save/delete` 与
`backup_export/restore` 共用维护 owner；保存、删除、恢复携带 revision，备份恢复另须
明确确认。当前被策略来源、恢复配置或运行选择引用的 Profile 拒绝覆盖与删除。

LuCI 直接通过版本化 ubus `opl-netfleet` RPC 读取与保存 Profile 正文、导出与恢复 JSON 备份，由 `netfleetd` 在单写入队列和路径/大小/MiHomo `-t` 预检下原子落盘；root CLI 与 RPC 调用同一后端实现，不将下载正文或秘钥放入展示缓存。

`core_action` 接受 `{revision,action:"restart"|"reload",confirm:true}`，只执行所选原生
运行 owner 的维护事务；`diagnostics_get` 返回最多 120 条有界、脱敏的 Mihomo 与核心服务启动、运行
日志、核心和 controller 可用性，以及只读系统环境告警 `warnings`（例如已启用的 `tailscale*` 接口缺少 OpenWrt `fw4` 防火墙规则）。诊断不依赖 controller 成功响应，按用户进入或刷新
诊断核心页自动读取，不成为另一个日志持久化 owner。

### 当前运行接口

`product-pages.js` 负责页面生命周期、读取和写入交互；`product-views.js` 负责状态渲染，`management.js` 与 `advanced.js` 负责配置表单。它们属于同一个产品 UI 插件，不独立保存业务状态。
LuCI 服务菜单直接打开宿主视图，只显示一条产品主导航；已有 overview 深链接打开同一视图，不另生成同名导航标签。宿主不重复显示 NetFleet 品牌标题，页内标题与刷新、选优及 Zashboard 共用紧凑工具栏，版本详情归基础组件页。
默认产品页面按插件 revision 共享资源工厂的下载和编译结果；切页重新创建页面绑定、
权限守卫与作用域。加载失败允许重试，取消一个页面不取消其他页面共用的资源请求。
私有配置与 API 响应不进入这个工厂缓存。

`status.runtime.backend` 返回当前后端的 `id/display_name`，`backend_enabled` 表示其服务
启用状态；配置投影的 `backend` 来自同一 owner。UI 不保留 Nikki 专用状态字段别名，
恢复文案使用实际后端名称，不能把“NetFleet 原生后端运行”描述成 Nikki 运行。

`runtime.lan_runtime` 的 `lan_proxy_enabled`、`router_proxy_enabled` 和
`dns_hijack_enabled` 投影后端当前配置要求的接管范围，与 `transparent_proxy_ready`
和 `dns_ready` 的实测结果分开。路由就绪检查在同一次有界只读命令内核对所需地址族的
策略规则和本地路由，不跨请求缓存健康结果。

`status.operating_mode` 是[用户运行模式](../architecture/runtime-and-recovery.md#用户运行模式)的只读投影，
未知或不一致时为 `null`。概览使用三项单选与切换按钮；`activation` 插件的 `get-mode`
返回同一运行判定，`set-mode` 接受 `{mode, expected_mode}`。写请求通过 `plugin_call`
绑定 default 实例、插件 revision 和确认；模式过期时拒绝写入。成功或失败后都重新读取
设备状态，超时不自动重试。服务自启动与实际运行均须满足所选模式，缓存不授权切换。

root CLI 的管理动作与 RPC 经内核路由到相同功能服务：`subscriptions-get/set/refresh`、
`native-setup-get/apply`、`migration-get/apply`、`network-get/validate/apply`、
`maintenance-get`、`profile-get/save/delete`、`backup-export/restore`、`core-action`、
`diagnostics-get` 和 `dashboard-get/check/update`。涉及私有结构化输入
的 CLI 读取设备私有文件，不通过命令行参数传递订阅地址。核心启停和网关配置由
[正式运行 owner](openwrt.md#运行后端网关与迁移)负责，浏览器不直接调用
gateway 的准备、附加或清理动作，不建立第二条核心生命周期。原生 init 与首次设置使用
内部 `subscriptions-update-result` 命令更新尚未进入运行应用事务的来源；运行中被引用的
订阅仍须经 `refresh.control`，不能借内部入口绕过刷新恢复合同。

LuCI 的默认产品界面插件是这些业务接口的公开 caller，除上述接入与管理接口外提供：

- `status`：一次读取 policy、manifest、最近一次 evidence、服务状态、package 自有 build identity（source 部署时回退部署器原子持久化身份），以及 Mihomo `/proxies` 和 `/providers/proxies` 各一次；安装身份只投影经过格式校验的 NetFleet 版本、source commit 和 source tree，供用户确认当前设备字节并用于静态资源缓存失效，不参与运行决策；`apk upgrade` 后 package identity 必须优先于可能仍属于上一次声明式部署的 `installed.json`，避免状态页继续报告旧代码；当前已承载流量的 capability 以健康的生成 URLTest 组、组内当前成员和 manifest 绑定 source 中唯一的真实代理身份投影当前叶子，下一轮候选使用指定测速 URL 的独立健康记录，`/providers/proxies` 的节点全局 `alive` 只用于机场/地区库存健康显示，不能用可能滞后的单节点健康位推翻当前组和独立 protected probes 已证明的实际路径；机场节点库存按 manifest 绑定的 source 从 `/providers/proxies` 读取、按节点名去重并独立投影 `available_node_count/node_count/node_count_known`，不能把跨 capability 的地区候选组 `available_count/candidate_count` 标成节点；同一读取还经 SubscriptionOwner 投影顶层 `subscriptions`：每个已启用订阅只返回 `section`/`ref`、`display_name`、`cache_present`、`cache_sha256`、原始 `node_count`、`quota`、`last_attempt`、`last_success` 和 `last_result`，用于解释订阅条目与 Mihomo 已加载节点的差异；`last_success` 优先取最近一次 NetFleet 成功刷新事件，尚无事件时回退到设备上当前后端订阅缓存的实际修改时间，不使用测量时间或摘要推断；机场投影通过 `subscription_section` 明确引用对应条目，UI 不按显示名猜测绑定；不得返回 URL、token、节点名称或订阅正文；本轮候选的测量和排除结果以 [measurement](../architecture/evidence.md) 投影，历史延迟不能冒充本轮结果；该读取不测速、不探测、不修改 selector；
- `events`：读取有界 NetFleet 决策事件和当前后端 core log 中最近与 NetFleet 业务组或 `NETFLEET-` 相关的行，字段为 `core_lines/core_lines_persistent`；不轮询、不修改 owner；
- `probe`：执行与设备 owner CLI 相同的一轮有界保护探测并返回真实结果；只读网络状态，不刷新订阅、不测速选优、不修改 selector、Profile 或服务；
- `enable`：在同一个 target-local mutation lock 内依次调用现有 `compile -> enable` owner；原生核心完全停止时由 activation 复用恢复 owner 建立已验证基线，再启用候选。实时状态仍提供启动入口；不接受浏览器上传的 policy、Profile 或候选；
- `select_auto`：只接受 status 已公开且当前可执行的 automatic 根 capability ID，调用现有 `select <capability> auto` owner 执行一次有界轮次，并把可见 selector 恢复到“自动选优”；
- `refresh`：不接受 URL、section 或订阅内容，只调用同一个 policy-driven refresh owner；来源凭据修改由独立 subscriptions_set 完成，浏览器不解析订阅内容；
- `disable`：调用与 CLI 相同的 native Profile owner/runtime 恢复并独立返回 `business_ok`；只有 runtime 无法恢复时才转入官方 cleanup passthrough，并返回 `safe`、`persistent`、`business_ok`。

### 浏览器宿主与读取边界

LuCI 入口直接按构建版本号加载 `/www/luci-static/resources/netfleet/vX_Y_Z/` 静态资源并在切页与卸载时清理作用域；`ui/` 保留桌面前端与共享组件模型及其 Vitest 单测覆盖。

概览、出口、机场、地区、配置、系统与更新、诊断七个原生页面统一由同一产品前端模块实现，复用原生 LuCI 组件与 `E()` 渲染，不再维持运行期动态插件宿主。Zashboard 在产品工具区与系统页提供独立外链；配置页把网络接入和配置文件
与备份作为独立管理分区，不混入 policy 草稿的应用按钮。首次设置向导复用适用字段组件。
视觉语言、主题与组件规则由[UI 设计合同](../design/ui.md)负责。

设备页的控件形状由 `product-ui` 的 `native.css` 根块定义一次，不散落在页面规则里：
`--nf-radius-control` 与 `--nf-radius-surface` 均为 `6px`，`--nf-radius-bar: 2px`，
`--nf-radius-pill: 999px`，`--nf-control-height: 34px`，`--nf-check-size: 16px`；容器与分隔线
分别取 `--nf-border` 和 `--nf-border-subtle`，页面规则不再内联 `rgba()` 边框色。控件本体的
边框、焦点与原生外观归 LuCI 基础样式，产品样式只声明尺寸与布局，不给表单控件重画边框或
圆角；需要时才由产品层绘制自有控件的外观。`max-width: 700px` 的触控断点只覆盖
`--nf-control-height: 44px`，形状 token 不随宽度改写。该约束由
`tests/test_mvp_layout.py` 的控件规范守卫机械检查：形状字面值、内联边框色或对表单控件的
边框重画都会让检查失败。

LuCI 不再运行周期性插件发现轮询；页面按当前路由挂载与用户交互从 ubus `opl-netfleet` 读取所需状态。

实时只读桥接的目标只从本机环境变量取得，只允许固定读取 `status`、`events`、`config_get`、`connections`、`components_get`、`operation_get`、`network_get`、`maintenance_get` 和 `diagnostics_get`，浏览器不持有 SSH 凭据，也不能通过该桥接调用任何 mutation；桥接结果必须显示目标、连接状态、最后读取时间和读取耗时。组件、网络配置、文件清单和核心日志按需独立读取，不并入常规网络快照。网络投影隐藏解析 URL 的凭据和私有路径，不返回认证密码；文件清单不包含正文或备份。`connections` 只在用户打开或刷新“诊断 → 网站诊断”时从 Mihomo 当前 `/connections` 读取最多 50 条活动连接，投影目标 host/IP、目标端口、网络、命中规则、规则载荷和实际代理链；不得返回 source IP、进程、连接 ID、流量计数或其他不必要字段，也不得写入事件 owner、fixture 或浏览器展示缓存。该诊断使用 Mihomo 已执行的真实首条命中结果，不在 NetFleet 或浏览器中重做规则匹配。事件页以 NetFleet 持久化选路事件为主，活动连接只在网站诊断分栏的辅助区显示；瞬时连接快照不能累计或外推为规则组触发频数，除非未来真实 owner 提供可去重、可定义生命周期的持久计数。fixture 仅用于离线、异常和边界场景，可在内存中模拟命令后的投影变化；它必须遵守当前接口形状且不得包含订阅、完整节点清单、设备地址或其他私有 target 数据，不是运行事实，也不能被生产 LuCI 页面读取。

#### Dashboard 打开与资源版本

NetFleet LuCI 在页面标题的工具区提供独立的“Zashboard”外链，不作为内部标签页，以 `dashboard_get` 返回的
可用性、controller 端口、协议、可选 UI 名称和 secret 打开独立完整的 Zashboard。
浏览器只使用当前页面 hostname 构造 `/ui/` 路径与上游认可的连接参数，通过 `#/setup`
让 Zashboard 校验并选用本次连接，避免已有浏览器后端记录继续使用旧凭据；不加载 `tools.nikki`，
也不需要 `luci.nikki.profile` 权限。Nikki 模式的资源与 controller 仍来自当前后端 owner；
原生模式使用 NetFleet 的资源与 controller，不创建第二控制器。Mihomo 未运行、controller
不可读或局域网条件未就绪时禁用入口。

页面预读取 Dashboard 连接信息，仅在内存中构造真实链接，点击直接打开目标，不先打开
空白页再等待 RPC。交互 RPC 使用 LuCI `nobatch` 立即发送，不能依赖后台标签页的动画帧
刷新队列。状态读取不等待配置资源发现；配置独立加载，原生 JSON 使用直接结构化读取，
只有 YAML 输入才调用转换器。只读性能优化不改变写入校验与故障恢复前置条件。
状态页的 DNS 就绪取自监听和转发规则，不在页面读取中执行 DNS 网络探针；运行 owner、
supervisor 与显式 probe 的保护探测保持不变。

LuCI 宿主与传输适配使用包版本命名空间；插件页面资源位于
`/luci-static/resources/netfleet/plugins/<id>/<revision>/resources/`。入口、静态 import
子模块和样式使用同一 revision 目录中的相对资源，完整模块图随版本改变 URL。软件包与
源码部署共用投影入口，revision 与内核安装清单一致；不依赖只给入口增加查询参数或用户
清理缓存。文件布局与版本归属见[软件包合同](openwrt.md#软件包组合)。

NetFleet 沿用 Nikki/Zashboard 的带凭据新标签页连接方式，controller secret 只用于本次
URL 构造，不得进入 NetFleet status、日志、展示缓存或文档。Zashboard 保留上游完整功能；
其中 selector 切换、连接关闭属于 Mihomo 当前运行态，不替代 NetFleet 的持久配置、订阅
编排、启停和恢复 owner。两种后端都保持独立完整页面，不嵌入或复制控制器。长期定位见
[设计白皮书](../product/whitepaper.md)和 [Zashboard 决策](../decisions/0005-zashboard-observation-surface.md)。

#### 展示缓存与操作授权

已配置的默认业务页面首次挂载各读取一次 `status` 和 `events`，后续按页面进入、用户
刷新和操作完成读取，不建立全局 status 定时轮询。插件清单的五秒发现周期、运行中操作
的进度读取与业务状态读取分别管理；supervisor 周期不触发浏览器业务请求。
`connections` 不随页面首次加载或展示缓存刷新读取。

LuCI 的启用、单次选优、立即更新订阅、关闭和配置应用都必须二次确认，mutation 完成后经 Control API v1 重新读取状态投影。React 的实时设备桥接仅用于开发环境只读预览；前端缓存只能延续显示，不能延续操作授权。所有涉及网络的写操作均串行经过 `netfleetd` 单写入队列，不形成并行 writer。

### 组件、自治升级与云端同步

RPC 是调用设备 `netfleetd` owner 的薄适配器，不维护第二份网络状态。`components_get` 只读当前核心包（`opl-netfleet`、`luci-app-netfleet`、`mihomo-meta`）安装与运行版本、本地回退可用性、自动更新策略 `/etc/opl-netfleet/updater.json`、Release Feed 状态、`dashboard` 只读信息及内嵌 `site_sync` 状态。`components_check` 显式拉取签名源 `manifest.json`（同时兼容 OpenWrt 25.12+ `apk` 与 OpenWrt 24.10 / iStoreOS `opkg` 伴生 `.ipk`）；`components_update` 启动带 SHA-256 与包校验（`apk verify` / `.ipk` 归档与 `apk --simulate` / `opkg install --noaction`）及 `netfleetd-worker _commit` 60 秒健康回退保护的后台升级事务；`components_rollback` 回退本地缓存的上一版 APK/IPK；`components_policy_set` 持久化自动更新模式（`notify_only`/`auto_patch`/`manual`）、检查间隔与维护窗口。云端多站点控制面由 `netfleetd` 内置 `site-sync` 承担，通过 `cloud_get`、`cloud_enroll`、`cloud_sync` 与 `cloud_disconnect` 完成配对、心跳及修订同步。更新与安全边界见[软件包合同](../architecture/packaging.md)。
`dashboard` 不作为独立维护包，跟随核心运行环境投影：Zashboard 资源状态随核心内置目录就绪投影，在页面工具区及“系统与更新”提供外链入口，不修改核心连接凭据，也不在打开概览时额外联网。
`operation_get` 返回运行模式切换（`mode`）、配置应用（`configuration`）、订阅、选优和组件操作的最新进度：标识、状态、阶段、开始/更新时间、已处理数、
总数、当前对象显示名、脱敏错误码及恢复结果 `recovery`；选优子操作的 `parent_id`
由订阅更新执行者传入并绑定本次订阅操作标识，独立选优为 `null`。UI 只合并身份匹配的
父子操作，以“机场订阅更新”显示下载、测速选优、运行确认及最终结果；测速阶段在该条
反馈内显示子阶段和出口进度，不再重复显示独立测速框。独立选优保持自己的反馈；父操作
仍运行时不得以子操作完成冒充整个更新完成。
模式切换复用同一操作 owner，记录 `requested_mode` 和经运行回读确认的 `actual_mode`；实际模式不可确认时为 `null`。执行者按检查、暂停周期任务、准备配置、重载核心、清理候选状态、测速、逐出口选优、网络验证和恢复的真实步骤更新进度。失败终态保留原始错误及恢复结果（`native`、`direct`、`failed` 或 `unchanged`）；页面收起不取消执行，连接中断后先读取同一操作与当前模式，不重复提交。
恢复结果区分已恢复、恢复失败和网络直通，未发生恢复时为 `null`，不能把恢复成功当作原操作成功。不返回 URL、凭据、命令
输出或无限增长的操作历史。
订阅下载、校验、编译、重载、选优、探测和回滚阶段由实际执行者写入；没有内容变化时直接
返回真实结果，不伪造后续阶段或百分比。执行进程消失但没有终态时显示中断未确认，不冒充成功。
初次加载与进入机场、组件页时读取一次当前操作；只在存在运行中操作时每秒读取独立进度，
结束后停止轮询并刷新受影响的数据。操作标识绑定执行结果，旧操作终态不能确认新请求完成。
成功结果仅在会话跟踪过该操作时短暂显示，通知生命周期见[界面设计](../design/ui.md)。
终态结果可在浏览器会话内关闭；此显示偏好不修改 operation owner，不取消执行或隐藏当前
运行故障。完成时间使用设备 `finished_at`，缺失时不得把当前读取时间当作完成时间。

### 首次设置与策略配置接口

未配置设备额外暴露 `onboarding_get / onboarding_apply`。`onboarding_get` 只读当前后端
Profile、稳定 subscription cache 和节点地区，返回脱敏预览、阻断原因及绑定发现 revision；
不得返回订阅 URL、token 或节点正文。`onboarding_apply` 必须携带同一 revision 和显式确认，
在全局 mutation lock 内重新发现并拒绝漂移，然后由 `configuration.onboarding` 写入初始
policy，复用编译和激活服务、启动 supervisor 并回读。已有有效 policy 时 onboarding 接口只返回
`required=false`，不能覆盖现有配置；失败时必须恢复原生 Profile、服务状态和本次创建的文件。

设备端配置由 `config_get / config_validate / config_save / config_apply` 四个结构化 RPC 暴露。浏览器每次配置操作先读取 fresh `config_get`，并携带 policy SHA-256 revision；陈旧 revision 必须拒绝，展示缓存不得授权配置 mutation。唯一 target-local 配置 owner 发现当前后端已有稳定命名订阅、订阅 cache 中可识别的地区、当前 Policy Source 策略组和内置 Policy Source，把白名单结构化选择 merge 到现有 canonical policy、校验全部引用，并用同目录临时文件原子替换。`config_save` 只允许在 NetFleet 未接管时更新 policy，不改变数据面；active 配置必须使用 `config_apply`，后者先返回可解释变更供 LuCI 二次确认，再在全局 mutation lock 内快照旧 policy/artifact/manifest、选择器与保护探针，通过 activation owner 的 active-replacement 入口切换；失败恢复旧字节、旧运行身份和选择器，旧运行无法恢复时才进入 Recovery Profile 或直通。

policy 配置 owner 不接受 raw policy、订阅 URL/token、节点正文、DNS/nft 命令、浏览器生成的 Profile、自定义 provider cache 路径、自定义地区正则或 quota metadata 映射。订阅凭据单独提交给 subscriptions owner，不混入 policy；原生 DNS、代理范围和监听设置通过独立 network owner 的受限结构编辑。配置文件通过 maintenance owner 校验，不能借文件导入建立另一条配置应用链。OpenWrt flow-offload、WAN/LAN 地址和任意防火墙参数不属于这些管理表单。

### 请求时限与显示分工

配置应用复用同一同步事务，依次记录校验、快照、退出旧配置、写入、编译、启用与运行检查、
最终回读及必要回滚阶段；进度记录不包含配置正文。收起弹窗或切换页不取消已提交请求，
新页从同一 `operation_get` 恢复跟踪；浏览器断开后以设备执行者身份与终态为准。

LuCI 同步 mutation 与 rpcd/uhttpd execution timeout 使用 300 秒有界预算，覆盖启动收敛、测速、owner readback 和必要回滚；成功路径不会等待到上限。package post-install 和 deployment owner 都只在 rpcd 或 uhttpd 当前上限低于 300 秒时提升到 300，保留更高值并重启、回读 RPC surface，deployment owner 还必须把 `/etc/config/rpcd` 和 `/etc/config/uhttpd` 原字节纳入同一部署回滚。不得通过后台 worker、第二选择器或伪造提前成功规避这个 owner 事务。

事件与显示聚合见[显示证据](../architecture/evidence.md)，生成拓扑见[编译合同](../architecture/runtime-and-recovery.md#compiler)。

字段的用户解释、库存计数、空态和展示排序由[状态呈现](../architecture/ui-state.md)维护；
历史聚合由[显示证据](../architecture/evidence.md)维护。

#### 手动地区操作

## 网络配置与维护机制

### 网络接入

`network_get`、`network_validate`、`network_apply` 由独立设备网络配置 owner 提供，
不是 policy 的附加任意字段。LuCI 的配置页增加“网络接入”，管理 DNS 上游及精确域名
或域名后缀覆盖、LAN/本机代理范围、设备访问规则，以及必要的代理监听和认证。其他上游
规则键（`geosite:`、`rule-set:`）与保留命名空间仍不进入该表单。实际字段只投影
当前 gateway 消费的 UCI/mixin，不接受 shell、nft、路由表或 WAN/LAN 地址写入。

读取结果绑定当前私有配置 revision；校验和应用拒绝旧 revision。应用前保存原始配置及
当前运行选择，验证候选配置，再复用原生服务的重载或重启和 owner 回读；失败恢复原配置
与运行状态。已有未公开的 UCI/mixin 字段必须保留，不将少量表单值覆盖成整份默认配置。
空的上游列表表示继承 Profile 或核心默认值：Profile 未提供 `nameserver` 时，设备当前
运行的就是核心默认解析，表单不得因该字段为空而拒绝保存；已配置的上游不能经该入口被
清空为默认值。
尚无原生后端的设备显示不可用原因，不暗中修改 Nikki。

### 高级核心配置与生效解释

网络配置 owner 同时管理常用网络设置与高级 Mihomo 参数。高级设置覆盖 DNS 行为、
嗅探、连接与 GeoData；每项可显式覆盖或继承 Profile/核心默认值。读取返回参数定义、
配置值、来源以及实际运行配置中的值；核心默认值未知时明确标注，不猜测内置默认。
专家编辑使用同一组已声明参数的 JSON 对象，与表单共享草稿和同一校验、应用事务。
未知参数和网关持有的接管、监听、控制接口、生成出口及路由对象不能通过该入口写入。

参数修改在私有 mixin 中保存，同时移除该参数对应的旧 UCI 覆写，避免保存后被再次覆盖；
未修改参数和未表示的私有字段保持原样。恢复继承时删除本地覆写，由当前 Profile 或核心
默认提供结果。候选校验返回逐项配置差异和核心重启影响；应用后比较实际渲染结果，
不一致进入原有失败恢复事务。配置值与运行值分别展示，停止状态不宣称运行生效。
旧私有嗅探协议表继续按原有深合并语义处理；高级编辑器明确保存完整协议表时，在私有
mixin 中记录 `netfleet-replace-sniff`，网关据此替换该表并在输出核心配置前移除标记。
原生网关在有效嗅探已启用，且使用 DNS 映射或强制域名嗅探时，将有效 TLS 协议的
`override-destination` 设为 `true`。Mihomo 的反查缓存可能为共享 IP 保留另一域名；
真实 TLS SNI 必须同时确定规则匹配和拨号目标，不能只更新嗅探域名却继续向反查别名拨号。
此约束只作用于生成的运行配置，不修改原 Profile、私有 mixin 或其他协议；协议端口、
`skip-domain` 等排除项仍由原配置决定。
嗅探协议表使用 Mihomo 的 `ports` 字段。此前保存的错误 `port` 字段在读取每一配置层时
转换为 `ports`，再按原层次合并；已有 `ports` 优先，不改写私有输入。编辑器只接受并
保存 `ports`，原生网关与网络编辑候选复用 Mihomo 插件内同一个纯投影，保证校验、
应用回读和实际启动配置一致。
网关内部直接复用该模块，编辑器通过已有的 `mihomo.profile-storage` 服务调用；
新增投影能力不依赖聚合主包升级，
避免聚合包与其组成插件形成循环版本依赖。调用者仍通过真实 APK 版本约束绑定提供者。
配置输入没有变化，但运行投影落后时，应用请求仍执行原有配置事务并校验运行回读；
只有配置与运行投影都一致，才返回未变化。失败继续由同一事务恢复原配置和出口选择。

### 配置文件与维护

配置维护面负责本地 Profile 的导入、下载、删除与受控编辑；Profile 标识绑定原生私有目录，
不能接受任意设备文件路径。导入 JSON/YAML 必须经现有结构化转换及核心配置验证，
生成内容采用同目录临时文件后原子替换，使用中的文件必须经过完整应用事务或拒绝覆盖。

NetFleet 备份只包含自身声明配置、订阅来源、必要缓存、本地 Profile 与私有覆写；不包含
固件、整个系统配置、日志或进程状态。备份含凭据，只有经认证的显式导出才能获得，浏览器
不保存至 localStorage 或展示缓存。恢复必须验证格式、白名单路径、大小、对象引用与
当前运行身份，失败保留原配置；不能借恢复改写其他服务或系统网络。

组合备份同时保存私有 `system.json`、已安装插件的接口身份，以及
`/etc/opl-netfleet/plugin-data/` 下的私有持久文件。恢复前验证所需插件和所有实例的依赖图，
缺失或不兼容的插件会在写入前拒绝；不会从备份执行插件代码或自动安装包。插件代码由
签名软件包交付，插件持久数据使用上述统一目录，目录外的外部服务数据不由此文件备份。
网络备份旧格式仍可导入，导入时保留当前插件组合与数据。新格式恢复插件组合时纳入同一
原子写入、资源排空和失败回滚事务。

核心重启/重载仅调用已选择的 runtime owner。日志入口提供有界、脱敏的核心启动和运行
诊断，在 controller 不可用时仍可读取，不能依赖 Zashboard 才能排查启动故障。

### 规则与运行面

policy 的本地业务规则支持域名后缀和 IPv4/IPv6 CIDR，目标明确为 capability 或直连，
由同一个 validator/compiler 生成有序 Mihomo 规则。浏览器不解释规则匹配、不生成运行
配置。复杂上游格式留给受控 Profile/覆写，不新增通用规则语言。

Zashboard 继续为独立完整页面；“系统与更新”按核心当前可用性展示内置 Zashboard 状态，不额外发起独立上游轮询，不重启代理核心、不修改其连接凭据。

### UI 与验证

网络接入、配置文件与备份入口归配置页；核心维护和启动日志归诊断；软件版本、自动更新策略与云端多站点同步归“系统与更新”。不增加并行后台循环，也不把七页导航扩展成每个操作一个页面。
React 本机参考面消费真实脱敏状态并允许本地草稿，秘密输入和所有设备写入只由经认证
的 LuCI 完成。新增 RPC 必须同步声明、ACL、包内容和真实调用测试。

修改配置、恢复或运行服务的候选必须先经完整 OpenWrt VM 验收，再在单独授权的真实设备
验证。VM 覆盖合法应用、旧 revision、非法输入、失败回滚、私有字段保留和停止后清理；
真实设备回读网络 owner、控制接口、DNS、透明代理及业务探针。


## 界面渲染与主题

生产界面使用原生 LuCI `view.extend`、`E()` 和 scoped CSS，不加载 React、组件库、远程字体
或额外运行时。React/Vite 是 OpenWrt 的只读参考面，两者按共享界面合同对齐语义与视觉，
不共享组件代码，也不要求逐像素一致。DOM children 必须平铺，测试不得递归展开数组
掩盖原生 E() 的字符串化行为。卡片标题清除 LuCI 主题额外 padding。

LuCI 壳与 CSS 使用同一界面包版本目录，插件业务资源按完整 payload revision 组织，
不能使用设备 runtime 版本代替界面版本，也不要求手工清浏览器缓存。

### 颜色与宿主主题推荐

设备端颜色从 LuCI 语义主题变量投影到 NetFleet 瑞士极简 token，并在宿主未提供变量时回退至与 NetFleet Cloud 一致的瑞士工程蓝与冷灰墨色体系：

| 用途 | NetFleet token | LuCI 来源或默认值 |
| --- | --- | --- |
| 选择、焦点、主操作 | `--nf-accent` | `--primary` -> `--primary-color-high` -> `#006fff` |
| 浅强调背景 | `--nf-accent-soft` | `--primary-color-low` -> `rgba(0, 111, 255, 0.08)` |
| 正文 | `--nf-text` | `--text-color-high` -> `#0f172a` |
| 辅助文字 | `--nf-muted` | `--text-color-medium` -> `#475569` |
| 页面与容器背景 | `--nf-page` / `--nf-surface` | LuCI background token -> `#f8fafc` / `#ffffff` |
| 边界 | `--nf-border` | `--border-color-medium` -> `#e2e8f0` |

OpenWrt 25.12+ 推荐搭配官方 `luci` 软件源内置的 **`luci-theme-footstrap`** 作为宿主主题：
- **架构与升级友好**：仅依赖 `luci-base`，位于 OpenWrt 官方签名源内，原生兼容 Attended Sysupgrade / `owut`，无需像第三方树外主题那样配置升级排除与离线恢复；
- **零侵入与纯平瑞士美学**：内置仅极少量全局覆盖，遵循“不干预应用自有样式”原则，无毛玻璃、背景壁纸或发光投影，天然契合 NetFleet 的 `1px` 细线网格与中性白/深灰工作台；
- **性能与色彩同构**：内置轻量 `#view` 客户端路由局部刷新，在路由器上切页延迟显著低于传统整页重载，且原生输出标准 LuCI HSL 语义变量（`--background-color-*`、`--text-color-*`、`--border-color-*`、`--primary-color-*` 及 `[data-darkmode="true"]`），支持配置 `#006fff` 瑞士蓝主色与亮暗模式即时联动。
在沿用 `luci-theme-bootstrap` 或 `luci-theme-argon` 的设备上，NetFleet 同样通过语义变量探测、响应式 `MutationObserver` 暗色同步及按钮纯平去阴影规则保持无割裂的宿主融合体验（若使用 Argon，建议关闭壁纸模糊并将主色对齐 `#006fff`）。


### 面板入口条件

入口可用性来自同一次 status 的 Mihomo 运行、controller 可读和 `dashboard_lan_ready`；任一条件不满足时使用原生 disabled 状态，并在标题中给出最深可解释原因。Zashboard 保留上游完整功能，页面内临时选择、连接管理和其他 controller 操作按 Mihomo 当前运行态处理；NetFleet 自有页面继续独占持久 policy、订阅编排、服务启停和故障恢复。OpenWrt 的 React 参考面只预览入口的位置、状态和反馈，不持有设备 controller 地址或密钥，也不伪造可用的 Zashboard 页面。

Nikki 后端使用 Nikki 已安装的资源和 controller；原生后端由 NetFleet 管理资源和 controller。URL 由同一个 NetFleet 入口按当前后端返回的连接信息构造，两种后端保持相同入口和独立完整页面，不建立第二 controller。


### 原生管理控件

- 订阅管理：原生后端在认证后的编辑弹窗显示设备当前订阅地址、用量地址和 User-Agent；User-Agent 使用 LuCI 可自定义下拉框，提供 `clash / clash.meta / mihomo` 预设并保留自定义值。弹窗有独立样式作用域和可收缩控件列，不复用配置页的宽列最小尺寸；地址只在页面内存中使用，不写入浏览器持久展示缓存。Nikki 后端仍跳转其订阅管理页；
- 网络接入：原生后端显示 DNS 上游与域名覆盖、LAN/本机代理范围、设备规则、监听端口和认证。TProxy 为当前适配模式，不提供未经接管与恢复验证的模式切换；不把 WAN/LAN 地址、任意路由或 nft 编辑放入该表单。已保存的密码只显示配置状态，修改凭据使用明确输入；


### 首次接入交互

未配置设备不显示伪造的概览零值，也不因 `status` 缺少 policy 而整页报错。页面先调用只读
onboarding preview，显示识别到的原生恢复配置、机场数量、真实可用地区和将接管的入口组。
预检通过时主操作为“按推荐配置开始接管”，旁边提供“检查详细配置”；主操作必须二次确认，
明确说明会由所选后端应用运行配置并接管网络。预检不通过时逐项显示可行动阻断原因且不出现可用的接管按钮。
浏览器不解析节点或生成 policy，所有发现、revision 和事务结果来自设备 RPC。


## 后端与订阅命名空间


`/etc/opl-netfleet/backend.json` 是唯一后端选择，值为 `nikki-mihomo` 或
`native-mihomo`；缺省使用前者。选择器是 root 私有 JSON，不能通过普通配置保存
静默切换。安装软件包不启动数据面；切换必须进入显式迁移或首次设置事务。

| 运行边界 | nikki-mihomo | native-mihomo |
| --- | --- | --- |
| UCI namespace | `nikki` | `netfleet` |
| Profile、订阅与运行目录根 | `/etc/nikki` | `/etc/opl-netfleet/native` |
| Mihomo 生命周期 | Nikki 官方 init | `opl-netfleet-core` procd 服务 |
| mixin 与网络接管 | Nikki 官方实现 | 固定版本的 Nikki mixin/nft 模块，由 NetFleet gateway 编排 |
| 订阅编辑与下载 | Nikki；NetFleet 只投影并编排官方更新 | `subscriptions.store`，共用现有设备 mutation lock |

原生订阅使用稳定的 UCI `subscription` section，保留 `name/url/user_agent/info_url/prefer`
和额度、到期、更新元数据语义；policy 只引用 section ID，不保存凭据。缓存路径为
`/etc/opl-netfleet/native/subscriptions/<section>.yaml`，正文保存完整订阅的 JSON 对象，可供同一份编译输入、
恢复 Profile 和 Mihomo file provider 使用。目录 `0700`、私有文件与 UCI 配置 `0600`；
URL、凭据和响应头只经过私有输入文件，不进入命令行、公共状态、日志或 Git；经过认证的
订阅编辑界面可以读取当前来源地址，具体传输与缓存边界见[公开接口](#管理接口与浏览器宿主)。

编辑与运行应用分开：保存 URL/UA 不下载、不停服务、不替换当前有效缓存。来源身份改变后
投影为 `pending_update`；仍在使用旧有效缓存时标明 `using_previous_cache`，不能把它
标为当前新来源已接受。旧额度和最近成功时间属于该有效版本；失败更新保留这些事实。
删除必须同时检查 policy、当前 Profile 和 live file-provider 引用，任何真实引用仍存在
都拒绝删除。显示名变化不改变来源或内容身份。

下载支持 HTTP/HTTPS 与独立 info URL，使用系统 CA、私有 curl 配置、有界时间和大小。
使用 Mihomo 默认 MMDB 的订阅可复用设备维护者存放在校验缓存目录 `native/subscription-validation/` 的官方 `geoip.metadb`（root 拥有、文件模式 `0600`）。校验只操作临时副本。设备配置备份不收录这份可重新下载的公共资源。订阅显式指定 MMDB 来源时使用其自身来源。
完整响应经只读 YAML 转换和真实 `mihomo -t` 后才原子替换；相同内容不重写缓存正文或
mtime，成功时间与额度可以更新。缓存正文摘要与已接受来源身份共同决定
`cache_current`，不能仅凭文件存在声称新来源就绪。更新、重编译、恢复用户模式和失败
回滚由 `refresh.control` 负责，详见[运行事务](../architecture/runtime-and-recovery.md#activation)。

月重置日的语义归[订阅对象](../architecture/domain-model.md#后端与订阅归属)，OpenWrt 以订阅 UCI 字段保存。

## 内置分流数据周期刷新

原生网关在私有 /etc/opl-netfleet/native/run/rule-data 保存候选、已接受 generation 和
中断恢复记录。内置 MRS 与同 commit 的 CN CIDR 均通过固定上游 HTTPS 来源取得；
完整 Profile 先通过 mihomo -t，IPv4/IPv6 集合使用 nft JSON 批次检查并原子替换。
更新只替换 netfleet 表内已有的 china_ip 与 china_ip6，不改其他表、链或接管设置。
后续 prepare/attach 从同一已接受 generation 投影规则文件和国内地址集合。
包内 geoip_cn.nft / geoip6_cn.nft 保持安装初始快照，不由运行更新改写包资源。
周期与失败语义见[规则数据更新](../architecture/runtime-and-recovery.md#规则数据更新)。

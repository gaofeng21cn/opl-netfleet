# 三端同构控制核心与 Apple `NetworkExtension` 统一隧道方案

## 背景与核心决策问题

NetFleet 已在 OpenWrt（LAN 透明网关）与 macOS（AppKit 宿主 + 本地 `netfleetd desktop` + 特权 Helper）两端共享 `core/internal/*` 控制面，并在 `opl-netfleet-cloud` 完成并发 IP 席位账本与移动端选择性合成订阅（Stage 0）。

进入原生 iOS 客户端（Stage 1）时，面临的核心架构取舍是：

1. **iOS 苛刻约束能否反向赋能 macOS 与 OpenWrt？** iOS `NEPacketTunnelProvider` 强制单进程运行（禁止派生 `mihomo` 子进程）、内存硬上限 **50 MB**（越界即遭系统 `jetsam` 瞬时强杀）、且随时面临休眠唤醒与蜂窝/Wi-Fi 切换。
2. **三端应当如何同构才能同时满足「零性能/功能妥协」与「最小化代码分叉」？**

结论采用**同心圆三层同构模型**——既不把 OpenWrt 降级到 iOS 用户态虚拟网卡路径，也不为 iOS 另起炉灶维护第二套选路大脑，而是将 iOS 倒逼出的内存与并发纪律**100% 下沉回共享 `core/`**，并在 Apple 生态将 **iOS 与 macOS 收敛到同一套 `NEPacketTunnelProvider` + `NetFleetCore.xcframework` 隧道架构**。

## 同心圆三层同构边界

| 层级 | 覆盖平台 | 代码占比 | 职责与同构策略 | 性能与功能影响 |
| --- | --- | --- | --- | --- |
| **L1 · 共享智能控制核心** (`core/internal/*`) | **OpenWrt + macOS + iOS**（三端 100% 同构） | ~80% | `policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`rulebundle`、`sitesync`、`evidence`、`api`、`runtimeprofile`。统一 1:1 扁平路由单元、6 桶同区黏性选路、按需 `.mrs` 规则集裁剪与 `HealthTable.CompactMemory` 跨版本缓存紧缩 | **三端共同受益**：裁剪未引用 `.mrs` 与清理过期 `PolicySHA` 探针缓存直接降低嵌入式软路由与桌面端常驻 RSS，零吞吐损失 |
| **L2 · Apple 嵌入式单进程隧道层** (`core/appletunnel` + `apple/corebind` + `NetFleetCore.xcframework`) | **iOS + macOS**（Apple 双端 100% 同构） | ~12% | 单进程 Go 控制面 + 库级嵌入 Mihomo 数据面（独立 `apple/corebind` 模块，保持 `core/go.mod` 零重依赖污染），运行于 `NEPacketTunnelProvider`；零 TCP 端口内存态 `DispatchAPI`（经 App Group `sendProviderMessage` 暴露完整 Control API v1 `/v1/*`）、`NWPathMonitor` 网络切换重验与受信 Wi-Fi SSID 免代旁路 | **消除 macOS 历史包袱**：可渐进替代自定义 root `NetworkHelper` 安装脚本与 `/bin/ps` 轮询；macOS 注入 `Desktop` 预算保留本机 `mixed-port` 与多探针并发，不受 50 MB 限制 |
| **L3 · OS 原生数据面与宿主薄壳** | **OpenWrt 原生** vs **Apple 原生**（按 OS 最优解分化） | ~8% | **OpenWrt**：保留 Linux 内核 `nftables`/`TPROXY`、独立 `mihomo` 进程故障隔离、`directcdn` 局域网 DNS/302 加速与 `ubus`/LuCI；**Apple**：`NETunnelProviderManager`、`NEOnDemandRule` 硬件级 SSID 规则、SwiftUI/AppKit 宿主 | **零妥协**：OpenWrt 保持多千兆局域网线速转发、源 IP 可见性与控制面无损自升级；iOS 严格运行于 50 MB Jetsam 红线之内 |

## 三端 `RuntimeProfile` 资源包络参数化（同构不分叉）

三端运行完全相同的 `compiler`、`prober` 与 `reconciler` 代码，仅通过 `core/internal/runtimeprofile.Budget` 注入不同运行包络，避免源码级 `if ios` 分支扩散：

| 预算维度 | `Gateway` (OpenWrt) | `Desktop` (macOS) | `MobileExtension` (iOS 50 MB) |
| --- | --- | --- | --- |
| Go 软堆上限 (`GOMEMLIMIT` / `GOGC`) | `32 MiB` / 默认 | `64 MiB` / 默认 | `12 MiB` / `GOGC=30`（复用 `.mrs` zstd 解压窗口，防热重载双份峰值） |
| 决策事件环容量 (`EventCapacity`) | `256` | `256` | `64` |
| 批探针槽位数 (`MaxProbeSlots`) | `2–4` | `2–4` | `1`（且省略回环 TCP 监听端口，走进程内 `URLTest`） |
| Layer 1 全局 / 单机场并发 | `8` / `2` | `8` / `2` | `3` / `1` |
| 每路由单元最大探针候选数 | `8` | `8` | `4` |
| 资格缓存条目上限 (`CompactMemory`) | `1024` | `1024` | `192`（内存告警时瞬时紧缩至 `96` 并 `FreeOSMemory`） |
| 未引用 `.mrs` `rule-providers` 裁剪 | 开启 | 开启 | 开启 |
| DNS 增强模式默认投影 | `redir-host` / 网关策略 | `redir-host` | `fake-ip` (`198.18.0.1/16`) |
| `external-ui` 静态面板挂载 | 开启 | 开启 | 关闭（宿主原生 SwiftUI 直接经内存 IPC 渲染） |

## Stage 1B C-ABI 与 `NetFleetCore.xcframework` 模块隔离架构

为保证 OpenWrt `netfleetd` 二进制保持极简体积与毫秒级单测速度，Apple 嵌入式数据面采用双模块分层：

1. **`core/appletunnel`（纯控制面协调器，零 Mihomo 依赖）**：定义 `Dataplane`、`DelayMeasurer`、`TrafficProvider`、`TUNController` 接口，承载内存态 `DispatchAPI`、进程内 6 桶 `ProbeAndSelect`、可信 SSID 旁路状态机与 `RuntimeMetrics` / `OnMemoryWarning` 自救机制。
2. **`apple/corebind`（独立 Go 模块 + C-ABI 导出层）**：通过 `replace` 指向本地 `../../core`，并与 `scripts/macos/dependencies.json` 严格锁定同一上游 `github.com/metacubex/mihomo` 版本（由 `tests/test_apple_xcframework.py` 门禁强校验）：
   - `dataplane/mihomo.go`：基于 `executor.ParseWithBytes` + `executor.ApplyConfig`、`tunnel.Proxies()` / `tunnel.Providers()`、`outboundgroup.SelectAble` 与 `statistic.DefaultManager` 实现零端口内存选路、进程内 `URLTest` 测速与流量统计；在 iOS `DisableProcessScan` 模式下启用编译产物 SHA-256 幂等短路与热重载前 `tunnel.UpdateRules(nil, nil, nil)` 单副本先行释放，杜绝新旧 `.mrs` 基数树同时驻留内存。
   - `dataplane/utun_darwin.go`：基于 Darwin 公开 `<sys/socket.h>` `AF_SYSTEM` / `UTUN_OPT_IFNAME` 套接字选项自动发现 `NEPacketTunnelProvider` 持有的 `utun` 文件描述符，零私有 Objective-C KVC 调用。
   - `include/NetFleetCoreC.h` + `module.modulemap` + `capi.go`：导出 `NFVersion`、`NFDiscoverUtunFD`、`NFEngineCreate`、`NFEngineConfigureTUN`、`NFEngineStart`、`NFEngineDispatchAPI`、`NFEngineProbeAndSelect`、`NFEngineNetworkChanged`、`NFEngineMemoryWarning`、`NFEngineMetrics`、`NFEngineClose`、`NFFreeString` 共 12 个 `int64_t` 句柄安全 C-ABI 符号，供 Swift 直接 `import NetFleetCoreC` 调用。
3. **三切片构建与 Swift 实测命令**：
   ```bash
   python3 scripts/apple/build-xcframework.py --smoke-test-swift
   ```
   单命令产出覆盖 `ios-arm64`（`iphoneos`）、`ios-arm64_x86_64-simulator`（`iphonesimulator` 通用胖静态库）与 `macos-arm64`（`macosx`）的 `.build/apple/NetFleetCore.xcframework` 及含 SHA-256 溯源的 `.build/apple/build.json`。Swift 真机架构冒烟实测 `HeapInuse` 仅 **3.13 MiB**。

## Stage 1C 多平台共享宿主工程与 50 MB Jetsam 极限压测

1. **零外部依赖多平台工程生成与三端 Release 编译**（`scripts/apple/generate-xcodeproj.py`、`scripts/apple/build-host.py`）：
   - 纯 Python 标准库确定性生成 `apple/OPLNetFleetApple.xcodeproj`（`OPLNetFleetHost.app` + 内嵌 `PlugIns/OPLNetFleetTunnel.appex`，`SUPPORTED_PLATFORMS = "iphoneos iphonesimulator macosx"`），已在 Xcode 27.2 下一次性通过 `iphonesimulator`、`iphoneos`、`macosx` 三端 Release 编译链接。
2. **三大系统级机制落地**（`apple/Shared/*`、`apple/Extension/*`）：
   - **可信 Wi-Fi 硬件级零耗旁路**（`OnDemandRuleBuilder.swift`）：首条 `NEOnDemandRuleDisconnect` 命中家庭/实验室网关 SSID 时直接卸载扩展进程（0 MB 内存、0 重复机场 IP 席位占用），离开局域网后自动拉起。
   - **零端口双模 IPC 与锁屏保护**（`AppGroupIPC.swift`）：在线走 `sendProviderMessage` 直通 `NFEngineDispatchAPI`，离线/冷启动走 `NSFileCoordinator` 原子快照 + Darwin 通知总线，并施加 `.completeUntilFirstUserAuthentication` 支持锁屏后台按需唤醒。
   - **Mach `phys_footprint` 两级紧缩守卫**（`JetsamMemoryMonitor.swift`）：直接采样内核 `TASK_VM_INFO` `phys_footprint`，在 38 MiB（Warning）与 44 MiB（Critical）分级触发 `NFEngineMemoryWarning` 及 60 秒主动测速冷却。
3. **180 节点多机场 + 29 个真实 `.mrs` 规则集极限压测实测**（`scripts/apple/bench-jetsam.py`）：
   - 模拟重要设备完整合成拓扑（`doggy_a` 60 节点 + `doggy_b` 60 节点 + `mojie` 60 节点共 180 节点、7 大业务出口、加载全部 29 个引用 `.mrs` 二进制规则集），连续执行全量节点测速选路、50 轮高频 API 切换、网络迁移及策略变更热重载：
   - 未启用 `GOGC=30` 与单副本先行释放前，热重载双份 `.mrs` 解压窗口曾将峰值 `phys_footprint` 推高至 `57.08 MiB`（越过 50 MiB 红线）；落地上述两项内核级优化后，冷启动就绪 `phys_footprint` 降至 **26.61 MiB**（Go `HeapAlloc = 5.27 MiB`），50 轮高频切换与真实热重载全周期峰值 `phys_footprint` 稳定封顶在 **28.45 MiB**，距 50 MiB Jetsam 红线留有 **21.55 MiB** 净安全余量。

## Stage 1D 原生多平台 SwiftUI 客户端与 macOS 架构收敛

1. **Go 控制面 Cloud 双向同步与自动策略合成**（`core/appletunnel/cloud_adapter.go`、`engine.go`）：
   - 完整实现 `sitesync.DeviceAdapter`、`sitesync.ServiceCardAdapter` 与 `sitesync.RuleBundleAdapter` 并挂载至 `appletunnel.NewEngine`，打通内存态 `/v1/cloud`、`/v1/cloud/enroll`、`/v1/cloud/bind`、`/v1/cloud/sync`、`/v1/cloud/adopt` 与 `/v1/cloud/disconnect`，并在同步云端 `FleetPolicy` 时自动保留未过期的本机临时业务卡片覆盖。
   - 新增内存态 `POST /v1/apple/synthesize` 端点：扫描 `AppGroupDir/subscriptions/*.yaml` 节点列表，复用 `policy.DefaultRegionTemplates` 自动发现 10 大标准地区并识别不限时按量流量包（`buyout`），保留本地 `ServiceOverrides` 与 `CustomServices` 热编译下发。
2. **双路径共享控制面与 OPL Cloud 选择性移动订阅导入**（`apple/Shared/ControlPlaneModels.swift`、`MobileBundleImporter.swift`、`TunnelManagerController.swift`）：
   - **在线零端口 IPC + 离线 App Group 投影双路径**：扩展在线时经 `sendProviderMessage` 直通 `NFEngineDispatchAPI`；当命中家庭/实验室可信 Wi-Fi 被 `NEOnDemandRuleDisconnect` 硬件旁路卸载时，自动切换至 `LocalAppGroupProjector` 原子读写 `group.com.onepersonlab.netfleet` 下的 `policy.json` 与 `base-v2.json`，待机与旁路状态下仍可随时调整 1:1 出口地区与业务分流卡片。
   - **选择性移动合成订阅一键导入**：注册 `opl-netfleet://import?url=...` 深度链接，解析 `/api/v1/mobile/<token>/<slug>.yaml?target=mihomo` 并仅拉取当前设备被授权的 `proxy-providers` 节点源（严守并发 IP 席位上限），自动同步 `bypass_ssids` 至 `OnDemandPolicySpec.trustedWiFiSSIDs`。
3. **五栏自适应 SwiftUI 原生界面与 macOS `NetworkExtension` 渐进收敛**（`apple/App/*`、`apple/Shared/MacEngineConvergence.swift`）：
   - iPhone 采用紧凑 5 栏 `TabView`，iPadOS 与 macOS 采用宽屏 `NavigationSplitView` 侧边栏，完整覆盖「总览」「1:1 出口选路」「业务分流卡片（含默认主干改写、30m–24h 临时独立分流 TTL、常驻独立分流、自定义域名/CIDR 卡片创建）」「云端与订阅」及「网络与系统」五大工作台。
   - macOS 收敛中心支持在「单进程 `NetworkExtension` 同构架构（可选开启本地 `127.0.0.1:7890` `mixed-port` 供终端 CLI 使用）」与「传统独立守护进程兼容模式」之间平滑切换，具备旧版 `runtime.pid` 存活互斥检测与 `~/Library/Application Support/OPL NetFleet`（策略、订阅 YAML、云同步凭证）一键无损迁移能力。

## 分阶段落地进度

- **Stage 1A（已完成）**：`core/internal/runtimeprofile`、编译器未引用 `.mrs` 自动裁剪、`HealthTable.CompactMemory` 缓存紧缩及 `core/appletunnel` 同构控制面协调器。
- **Stage 1B（已完成）**：`apple/corebind` 库级嵌入 Mihomo 数据面、公开套接字 `utun` 发现、12 符号 `NetFleetCoreC` C-ABI、三切片 `NetFleetCore.xcframework` 自动化构建流水线与 Swift 链接冒烟测试。
- **Stage 1C（已完成）**：`apple/OPLNetFleetApple.xcodeproj` 双端共享宿主与 `NEPacketTunnelProvider` 扩展三端编译通过、可信 Wi-Fi `NEOnDemandRule` 硬件旁路、App Group 零端口 IPC，以及 180 节点 + 29 `.mrs` 规则集 50 MB Jetsam 极限压测优化闭环。
- **Stage 1D（已完成）**：交付对齐 NetFleet 业务分流卡片、1:1 出口选路、OPL Cloud 选择性移动订阅一键导入与站点双向同步的完整多平台 SwiftUI 原生客户端，落地 macOS 向 `NetworkExtension` 统一架构的渐进收敛开关与无损迁移，并通过三端 Release 编译与 50 MB Jetsam 复测验收（峰值 `phys_footprint = 28.45 MiB`）。

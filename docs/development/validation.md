# 开发验证

本文负责选择和执行仓库已有验证入口。它不记录通过次数、设备快照或测试完成状态；
当前行为由架构 owner 定义，具体测试以源码入口为准。

## 控制面与 Go 核心验证

Go 控制面常驻核心与共享算法通过标准竞态与契约测试直接验证，无需跨进程胶水脚本：

- `cd core && go vet ./... && go test -race -count=1 ./...`：覆盖 `policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`api`、`platform/openwrt`、`platform/macos` 与受控端到端路径。
- `netfleetd check --policy ... --bundle ... --probes ...`：验证策略 schema v3、服务目录 `base-v2` 与 `probes.v1` 合约。
- 并行跨栈快速入口为 `scripts/check-fast.sh`；严格集成入口为 `scripts/check-platform.sh [shared|macos]`（要求 `go`、`python3` 与 `bun` 齐备）。

## 双平台修改与集成

日常开发使用 `scripts/check-fast.sh`，缺少工具会明确列出未执行项；集成使用
`scripts/check-platform.sh shared`，要求 `go`、`python3` 与 `bun` 齐备，
缺失直接失败。两者复用同一套源码检查，不维护第二份用例名单。

| 改动 | 必需验证 |
| --- | --- |
| 共享模型、编译、选择、恢复或 API 合同 | `go test -race ./...` 与严格 shared 检查；改变 OpenWrt 行为时取得同源码 QEMU 资格 |
| 平台实现、宿主和系统集成 | 对应平台完整入口；共享契约变化再覆盖另一端 |
| 共同界面词汇、状态或交互 | UI 测试（`check-ui.sh`）与 Cloud/桌面渲染；实际页面交互不能由 fixture 成功代替 |
| 仅文档归属 | 回读唯一 owner、相对链接与锚点、示例及空白检查 |

`.github/workflows/netfleet-check.yml` 在 main 提交与 PR 中执行核心 Go 竞态检查、UI/Cloud 检查、Python 套件与 macOS arm64 构建验证。macOS 完整入口为 `scripts/check-platform.sh macos`，覆盖资源构建、`.app` 签名/Sparkle 契约与 `netfleet-network-helper --self-test`；远端 CI 不发布安装包，也不部署设备。

共享控制面源码统一位于 `core/`；不能按平台目录名判断修改仅影响单一平台。平台适配层不重写业务算法或策略合并。

## 源码、UI 与部署测试

在仓库根目录运行 `scripts/check-fast.sh`，并行检查：

- `git diff --check` 空白检查；
- Python 单元测试分片并发全集（`tests/test_*.py` 动态分片并发执行：`test_release_tools.py`、`test_deploy_openwrt.py` 与其余测试套件并行）；
- `core` 目录下的 `go vet ./... && go test -race -count=1 ./...`；
- `scripts/check-ui.sh`（TypeScript、Vitest 桌面/公共 UI 与构建产物）；
- `cloud` 目录下的 Cloud 依赖完整性检查与测试。

`scripts/check-full.sh` 用于执行含部署与扩展校验在内的完整本地回归。只改文档时检查相对链接、引用资产、示例命令是否存在与 `git diff --check`。

## 隔离 OpenWrt

原生固件维护的宿主合同由 `python3 -m unittest tests.test_native_openwrt` 验证。
在一次性 OpenWrt guest 中安装候选 LuCI 载荷及其依赖后，执行
`NETFLEET_DISPOSABLE_GUEST=1 sh tests/native_firmware_device.sh`，验证真实解释器、下载身份拒绝、
配置篡改拒绝、服务禁用意图与 sysupgrade 备份往返。该夹具创建合成配置与 Nikki init script，
只用于空白 disposable guest，不运行于已配置 target。此检查不写固件，不代替同候选的
完整软件包资格及实际固件升级后的启动验收。

运行 `scripts/openwrt-vm.sh --help` 确认当前命令与模式；qualification 入口在
`scripts/openwrt-vm/qualify.sh`。Apple Silicon macOS 路径使用原生 ARM64 QEMU/HVF 与
官方 OpenWrt armsr/armv8 镜像；ARM64 Linux 使用可用的 KVM，缺少 KVM 时使用 TCG。
所有路径执行同一 guest 测试并在回执中记录实际 accelerator。一次性镜像可以扩容，
原缓存镜像及设备磁盘不改写。宿主需要 `mtools`；入口在一次性 EFI 分区中为内核显式指定
`ttyAMA0` 主控制台，避免不同 EFI 固件将交互终端选到 `tty0`。
receipt 绑定精确 commit/tree、runner/guest 架构、QEMU、accelerator 和阶段结果；
不能用测试文件存在或 VM 启动替代完整 qualification。
固定规则集由宿主机按 lock 下载和缓存，随校验过的载荷传入 VM；运行夹具再次核对
大小与摘要，避免网络故障演练中重新依赖公网下载。
入口默认由宿主通过 HTTPS 从 OpenWrt 官方站点读取本版本的 APK 和索引，在本次资格中缓存，
供独立 guest 复用。宿主完成 TLS 下载，guest 通过隔离网络读取缓存，APK 继续验证官方原字节和签名。
已有镜像可通过 `NETFLEET_VM_PACKAGE_MIRROR=http://192.168.1.2:<port>` 指定。
这只修改 VM 的官方包源传输，回执记录使用了本地镜像，
不能作为真实设备的公网链路验收，也不能关闭签名校验。

默认完整 suite 在隔离端口与独立虚机磁盘目录下**并发**启动 `--release-lane native`（源码注入 `netfleetd` 与基线验证 TProxy/fail-open/crash_cleanup/RSS 与控制面就绪）与 `--release-lane package`（从签名包仓库实际 `apk add` 安装并验证启停、热重载期间 Mihomo PID 与探针监听端口保持一致（`hot_reload_slot_sync`）、升级检查 `updater_check`、升级回读与卸载清理），也支持单独运行其中一条通道或通过 `NETFLEET_VM_PARALLEL=0` 顺序执行；`--diagnostic` 支持针对 `25.12.5` 执行定向引导排查。这些都是 synthetic platform proof；真实 provider、DNS、TPROXY、硬件和应用验收按
[Canary 推广与复原](../operations/canary-promotion.md)独立完成。

runtime 检查在 guest 内持续采样守护进程内存与运行指标，确认 `yq_required == false`、`netfleetd` 控制面 API 就绪且常驻内存 RSS 保持在目标约束（< 30 MiB）内，不作为路由器吞吐上限结论。

## 实体设备性能评估

在同一设备、相同策略与网络条件下比较候选和基线，记录硬件、核心版本、机场/地区/节点数量及并发负载。控制面测量覆盖状态查询、内存并发节点延迟采样、`K` 槽位隔离批探针、热重载耗时以及常规 RSS/CPU 占用。

数据面独立测量 IPv4/IPv6、DNS、TCP/UDP TProxy、吞吐、并发连接和关键业务长连接，同时观察 `netfleetd` 与 Mihomo 进程树的内存、文件描述符、连接数及临时空间。实体设备范围依照[canary 流程](../operations/canary-promotion.md)。

## 发布与签名验证

签名与包验收由 `python3 scripts/verify-netfleet-release.py --directory ... --source-commit ... --source-tree ...` 与对应架构 APK 安装/升级/卸载契约覆盖（`test_release_tools.py`、`test_deploy_openwrt.py`）。`scripts/netfleet-package-build.sh` 通过宿主机/容器共享 `mihomo-apk-cache` 按 `mihomo-meta` 源码锁摘要复用已构建的核心 APK，避免重复编译并记录在 `.build-timings.json` 的 `reused_packages` 中；复用包的最终签名、索引与校验仍在每次打包时完整重签与验证。发布前须在同一 `HEAD` 上通过 `check-fast.sh`、macOS 构建自检、SDK 打包校验以及 QEMU OpenWrt 双通道（`native` 与 `package`）验收。

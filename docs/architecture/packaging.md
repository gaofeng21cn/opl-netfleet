# 交付物与配置输入

本文定义代码交付物、用户私有配置和生成部署输入之间的共同边界。平台包格式、安装布局、
更新机制与命令见 [OpenWrt](../platform/openwrt.md#软件包更新与部署输入)和
[macOS](../platform/macos.md#打包与签名)；操作入口见[README](../../README.md)。

## 代码与私有状态

代码交付物绑定可回读的源码身份和依赖，不能包含用户 policy、订阅地址、节点、凭据、
运行快照或设备日志。安装代码与启用网络是不同操作；安装不得隐式接管网络或覆盖私有输入。
磁盘上的版本、正在执行的版本和已验证行为分别报告，不能用其中一项代替另一项。

## 平台交付与版本身份

两个平台共享主线、产品版本与 annotated `vX.Y.Z` 源码 tag。`product-version.json`
维护统一产品版本 `version`；`scripts/prepare-product-release.py` 校验版本单调关系并同步 OpenWrt 包版本（`openwrt/Makefile`、`openwrt/luci-app-netfleet/Makefile`）与 macOS `desktop/app/Info.plist`（含 `CFBundleShortVersionString` 与单调递增 `CFBundleVersion`）。各平台分别验收自己的制品，未通过的平台保持待验收；已经发布的制品通过同一 tag 追溯。发布不触发安装或网络接管。

交付身份由平台版本、构建修订、完整 `source_commit` 和 `source_tree` 共同确定。
安装产品通过唯一 `build` 投影向界面提供版本、修订、渠道、提交与 tree；读取位置由各平台
提供（设备读包内构建记录与部署器写入的已安装身份，macOS 读应用包内 `build.json`），
字段名允许包格式差异，缺少任一必需字段时投影为未记录而不是猜测。
版本号只在对应平台或组件内比较，不以版本号相同推断代码相同，也不为保持数字一致而
发布未变更的平台。源码提交表示来源，产物身份及安装回读表示实际交付；三者分别记录。
正式交付源码必须已被最新远端主线包含；主线后续前进不改变已冻结候选的身份，
也不使其同源码、同产物验收失效。正式交付不得把未提交字节标成干净提交的产物。允许开发快照，但必须显式标注，不能充当
已交付版本的验收证据。平台版本的权威位置和产物记录归对应平台文档，操作流程归
[平台交付](../development/delivery.md)。

## 直接二进制签名包交付（`manifest.v3` / `direct-binary`）

OpenWrt 端已废除 23 插件微内核、纯源码 Release Bundle 与零 SDK `.ipk` 多包矩阵，统一采用**按 CPU 架构静态交叉编译的单一核心包体系**（`opl-netfleet-package-manifest.v3`，`delivery_model: "direct-binary"`）：

- **`opl-netfleet`（架构匹配，如 `aarch64_generic`）**：内含静态编译 Go 二进制 `/usr/bin/netfleetd`（`CGO_ENABLED=0`）、init 脚本（`opl-netfleet`、`opl-netfleet-core`）、Nikki GPLv3 网关模板（`usr/share/opl-netfleet/nikki/`）、默认纯数据策略与探针基线（`policy.example.json`、`probes.v1.json`、`policy-sources/base-v2.json`、`rulesets.lock.json`）。
- **`luci-app-netfleet`**：提供版本化纯静态 JS/CSS 前端页面（构建时版本隔离，不再使用 `current`/`previous` 符号链接目录）、菜单与 rpcd ACL。
- **`mihomo-meta`（架构匹配）**：同源签名 Feed 随附的官方预编译 Mihomo 核心依赖。

包版本统一采用语义化三段数字 `X.Y.Z`，`PKG_RELEASE` 保持单一包身份，不维护多插件版本矩阵。

## 配置权威与部署投影

private OPL Instance 是用户私有 desired configuration 的权威。deployment bundle 是
从该权威生成并供部署器消费的四文件投影，不是第二个 Instance，不手工维护；具体文件和平台
输入见平台文档。跨目标可以复用同一签名软件源或包目录，不能复用运行状态、秘密或验收授权。
相同输入的重复安装不得隐式刷新订阅或切换数据面。

## 更新与恢复

OpenWrt 设备端的软件升级由原生 `apk`（及配置保留机制）完成：`openwrt/Makefile` `preinst` 在校验并停用服务、核对数据面干净后清理旧版薄壳符号链接（如 `/usr/share/opl-netfleet/{nikki,system.json,plugins}` 与 `/usr/bin/netfleetd`）；`scripts/install-netfleet.sh`、部署器或设备自治升级引擎在升级前校验 SHA-256、公钥签名与 `apk add --simulate` 依赖拓扑。设备端页面触发的升级由 `netfleetd-worker _commit` 在独立会话中执行包替换并守护 60 秒健康检查，超时未通过即自动回滚上一版缓存 APK 或退出至直连；`postinst` 在原先运行状态下轮询等待 `netfleetd` 就绪回读（`ready=true`）后再提交状态。

自动规则与内置数据同步（`probes.v1`、`EnsureRulesets` 对 27 个锁定 `.mrs` 规则集的校验补齐，以及多站点 `site-sync` 配置下发）受同一控制面写锁与 SHA-256 校验保护：任何下载或解析校验失败均不写入生效目录，继续保留旧基线；任何状态下均不得把临时 staging 或事务状态文件保留在 `/etc/opl-netfleet/` 私有目录。

可恢复更新必须在停止健康服务前取得候选及回退材料；失败恢复包状态、私有输入与运行意图，逐项回读，不能将包工具返回成功当作网络恢复。

## 验证边界

共享源码检查、平台构建、安装运行和真实网络验收分别成立。发布身份绑定实际构建源码，
不以调度事件身份替代；公开分发还需从真实分发入口回读交付物。
各平台的构建和验收入口归[开发验证](../development/validation.md)，不能把一端通过
扩展为另一端通过，也不能把开发构建解释为已签名公证的公开版本。

各渠道的具体构建、验收与发布命令见[双平台交付](../development/delivery.md)。

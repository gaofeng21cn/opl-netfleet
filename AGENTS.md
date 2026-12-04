# OPL NetFleet

当前产品对象、双层 Go 控制面（`netfleetd`）与安全合同以 [docs/architecture/overview.md](docs/architecture/overview.md) 为唯一架构 SSOT；设计愿景见 [docs/product/whitepaper.md](docs/product/whitepaper.md)，用户与运维入口见 [README.md](README.md)。

## 核心架构与修改边界

- **真实调用链优先**：围绕现有 `netfleetd`、OpenWrt LuCI、macOS AppKit 与 `opl-netfleet-cloud` 演进；无真实消费方时不新增 facade、schema 或兼容别名，退役接口同批清理实现、测试与文档。
- **双端部署职责分离**：宿主机编排器 `scripts/deploy_openwrt.py`（由 `scripts/deploy-openwrt.sh` 调用）负责校验签名包并构建无 xattr 的 deployment bundle；目标路由器端固定使用零 Python 的一次性 POSIX `sh` 脚本 `scripts/deploy-openwrt-remote.sh` + `/usr/bin/netfleetd action` 原子切换。
- **配置与编译安全**：`yq` 仅限只读 `yq -M -p yaml -o json <input>`；所有生成配置先写同目录临时文件，经 `mihomo -t` 与身份校验后原子 `rename`。

## 设备、安全与秘密红线

- **DIRECT-first 硬下限**：任何失败或回滚不得遗留 DNS/nft 劫持或半启用服务；每个设备 target 独立授权、单写者串行并经 target-local readback 验收。
- **禁止破坏性远程操作**：严禁在开发/部署/恢复中执行 `reboot`、`poweroff`、`sysupgrade`、`firstboot` 或固件写入；管理面不可达时立即停止并返回 `needs_local_recovery`。
- **零秘密入库**：设备拓扑、SSH 路由、API key、订阅 token、节点与操作回执仅允许保存在 Git 忽略的 `AGENTS.local.md` 或私有 Instance 中（操作设备前先读取存在的 `AGENTS.local.md`）。

## 验证与交付

- **本地与虚拟机门禁**：日常改动先跑 `./scripts/check-fast.sh` 与对应 Python/Go 单测；涉及 OpenWrt 数据面/服务改动须通过 QEMU OpenWrt qualification。
- **双平台发版**：统一修改 `product-version.json` 并运行 `python3 scripts/prepare-product-release.py` 同步版本；GitHub 新建 commit、PR、Issue 与 Release Notes 统一使用英文（回复他人沿用对方语言）。文档按单一主题 owner 更新并登记于 `docs/README.md`，不保留归档历史副本。

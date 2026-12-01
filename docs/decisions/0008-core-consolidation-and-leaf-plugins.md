# 0008：统一 Go 控制面（netfleetd）、极薄平台层与纯数据叶子扩展

## 上下文

[ADR 0007](0007-microkernel-service-composition.md) 曾以 UCode one-shot 调用和微内核服务组合作为运行底座，并明确约定重审条件：

> 当实测证明逐次上下文创建成为主要性能瓶颈，或真实功能需要跨调用共享的长期服务时，重新评估实例缓存或常驻宿主。

在推进四层业务收敛模型（Services → Egress Policy → Route Unit → Shared Node Pool）及双端全链路联调后，上述重审条件已被多项真实工程证据全面触发：

1. **垂直流水线被物理拆分为分布式单体**：`models`、`compilation`、`selection`、`selection-algorithm`、`activation`、`recovery`、`configuration`、`status` 等模块强耦合同一份 Policy Schema 与运行状态。将它们拆成 23 个独立物理插件并维护 `manifest.json`、版本 catalog 与薄壳服务绑定后，任何核心模型演进都会引发十余个插件与跨端全栈的锁步改造；同时 OpenWrt 已收敛为整包签名 Release Bundle，付出了全插件化的全部装配复杂度，却并不存在单插件独立交付的收益。
2. **弱类型动态脚本叠加跨进程文件状态机放大集成缺陷**：在 one-shot 与每轮重载微内核的执行模型下，异步测速进度被迫落盘为跨进程文件状态（`pending.json`）并依赖路径权限与时间戳 diff；同时 UCode 缺乏编译期类型与契约检查，字段调整极易遗漏在嵌套调用链中直到真机/QEMU 阶段才暴露。
3. **整订阅阻塞测速与全重启切换引发体验与可靠性问题**：调用 Mihomo 整订阅 `provider healthcheck` 易受同步长阻塞、请求合并和节点 `alive` 清空影响；配置生效走核心服务整进程重启会制造短暂断流；部分可控的选路 `unknown` 状态若处理不当容易误抛进通用整机回滚流程。
4. **双端运行时割裂与桌面四重套娃**：OpenWrt 端由 UCode + `rpcd` + 高频外部子进程（`yq`/`curl`/`flock`）承载；macOS 端更在应用包内同时打包了 **Node.js + UCode + Mihomo + yq** 四个运行时（Node 拉起 UCode 子进程、UCode 再通过 Unix Socket 回调 Node），维护与冷启动成本极高。

## 决定

采用**“强类型统一 Go 常驻控制面 + 极薄平台原生适配层 + 纯数据叶子扩展”**的新一代底座架构，承接 [`domain-model.md`](../architecture/domain-model.md) 确立的四层业务领域模型与三层无环回退链，直接重构控制面底座：

1. **核心控制面统一为跨平台单二进制 Go 守护进程（`netfleetd`）**：直接跳过在 UCode 内部做物理合并的过渡阶段，用 `netfleetd`（静态编译、`CGO_ENABLED=0`）按绞杀者模式直接替换核心控制面与调度层。内部保持 6 个清晰单一职责 Go 包（`policy`、`compiler`、`prober`、`reconciler`、`subscriptions`、`api`），以单 Goroutine 写队列与内存态状态机取代跨进程 `flock`、`pending.json`、`yq` 与 `curl` 子进程风暴。
2. **极薄平台适配边界与开源边界复用**：
   - **macOS**：以 `netfleetd` 一次性移除随包 Node.js、UCode 与 `yq`，仅保留 Swift AppKit 宿主（窗口/菜单/Sparkle 2）+ `netfleetd` + `mihomo` + 特权网络 helper。
   - **OpenWrt**：保留极薄原生适配层，继续复用 `procd`、`uci`、`nftables` TProxy 与上游 Nikki `mixin.uc`/`hijack.ut`（遵守 [ADR 0006](0006-nikki-gplv3-boundary.md)，不拿 Go 重写防火墙与 mixin 模板），控制面请求经薄 `rpcd` 鉴权转发至 `netfleetd` 本地 Unix Socket。
3. **扩展面严格收敛为 3 类纯数据/静态叶子扩展**：仅允许业务资格探针声明包（`probes.v1` JSON）、服务目录与分流规则集（`base-v2` / MRS / CN CIDR）以及独立前端/观测静态资源独立热更新，不引入外部可执行探针代码。
4. **轻量化可观测数据面与三层探针/四级容灾边界**：
   - 消灭 `NETFLEET-REGION-*` 哑过滤组、`U×P` 嵌套中间组与冷启动 `REJECT` 黑洞，通过 `override.additional-prefix` 扁平引用并保留无探针共享干线（如 `overseas`）的轻量原生 `fallback` 数据面容灾；
   - 节点 RTT 测速改为 `netfleetd` 令牌桶限流并发调用 Mihomo 单节点 `GET /proxies/{name}/delay` 并实时 `Early Commit`；
   - 业务资格探针通过固定 `K` 个（默认 2 个）独立回环 HTTP listener 槽位物理隔离，同节点多服务并发批测、多节点跨槽位安全并行；
   - 纯策略/规则变更经 `PUT /configs?force=true` 热重载并原地恢复选择，严格隔离数据面切换、业务降级、热重载与平台 `RecoveryProfileRef` / `DIRECT-first` 恢复四层边界。
5. **固化版本化 Control API v1 契约**：所有 UI、Cloud 同步客户端与验收测试统一消费 `/v1/*` 强类型接口。

详细目标架构、拓扑设计、三层探针、四级容灾与分阶段落地计划由[下一代统一控制面与策略/探针/容灾架构方案](../proposals/core-engine-consolidation.md)维护；实现验收完成后吸收进 [`docs/architecture/`](../architecture/overview.md)，届时正式淘汰并删除[`微内核合同`](../architecture/microkernel.md)。

## 后果

- **目标硬件定位与资源代价**：`netfleetd` 面向 ≥512 MB RAM 的现代 ARM64/x86 路由器与 macOS（常态约 12–22 MB RSS、裁剪后单二进制约 8–14 MB、配置 `GOMEMLIMIT` 软限），控制面状态查询、编译与选路响应较短命脚本+子进程模式提速一个数量级以上；同时主动放弃 ≤256 MB RAM 小内存/小闪存入门级硬路由支持，OpenWrt 端由 `noarch` 纯源码交付转回与 `mihomo-meta` 相同的多架构签名二进制构建链。
- **许可证清晰隔离**：Go 核心控制面保持自有协议并与 OpenWrt 侧复用的 GPLv3 Nikki 模板及 Mihomo 进程通过进程/接口边界隔离，继续满足 [ADR 0006](0006-nikki-gplv3-boundary.md)。

## 被拒绝的替代方案

- **继续维持 23 个物理微内核插件**：无法消除跨插件版本矩阵、锁步修改与弱类型运行时装配故障，也无法解决 macOS 多运行时套娃。
- **先在 UCode 内部物理合并 14 插件、再整体重写为 Go**：产生完全冗余的两次代码迁移与两套完整 QEMU 验证成本。
- **长期停留在 UCode 去微内核化而不做 Go 统一**：虽能降低 OpenWrt 端摩擦，但仍保留 macOS 的四重运行时套娃与弱类型缺陷，且 `yq`/`curl` 外部进程胶水难以根除。
- **用 Go 重写 OpenWrt Nikki 防火墙与 mixin 模板**：违反 [ADR 0006](0006-nikki-gplv3-boundary.md) 并带来高昂且无收益的网络兼容性重做债。
- **一刀切禁用 Mihomo 单节点 `/delay` 与主干原生 `fallback`、或开放外部可执行探针代码**：前者会使多协程探测失去并发代理通道并导致数据面失去秒级原生容灾，后者则会引入跨架构分发的沙箱安全风险。

## 重审条件

当产品目标明确需要支持 ≤256 MB RAM / 小闪存入门级硬件，或者存在真实第三方 caller 需要以独立进程替换核心选路或编译流水线时，再重新评估精简运行时方案或进程级核心扩展点。

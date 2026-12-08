# 待实现方案

本目录只保存已经形成产品方向、但尚未进入当前实现和架构合同的方案。proposal 不是当前能力、
发布承诺或任务进度；是否实现仍由真实 caller、owner、最小纵向链和验收证据决定。

方案实现后，应把已经成立的当前合同吸收到 `docs/architecture/`，保留仍有未来决策价值的理由
到 `docs/decisions/`，然后删除对应 proposal。被拒绝的方案仅在能够防止高概率重复错误时保留。

## 提案列表

- [三端同构控制核心与 Apple `NetworkExtension` 统一隧道方案](apple-unified-tunnel-and-ios.md)：定义 OpenWrt / macOS / iOS 同心圆三层同构边界、`RuntimeProfile` 资源包络、Apple 双端共享单进程 `NEPacketTunnelProvider` 引擎与真机 50 MB 内存验收路径。

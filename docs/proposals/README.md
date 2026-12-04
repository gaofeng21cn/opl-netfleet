# 待实现方案

本目录只保存已经形成产品方向、但尚未进入当前实现和架构合同的方案。proposal 不是当前能力、
发布承诺或任务进度；是否实现仍由真实 caller、owner、最小纵向链和验收证据决定。

方案实现后，应把已经成立的当前合同吸收到 `docs/architecture/`，保留仍有未来决策价值的理由
到 `docs/decisions/`，然后删除对应 proposal。被拒绝的方案仅在能够防止高概率重复错误时保留。

## 提案列表

- [`direct-cdn-and-rule-bundle.md`](direct-cdn-and-rule-bundle.md)：直连下载 CDN 优选引擎（`direct-cdn.v1` 无状态 VIP 302 降级、WAN 绑定 IP 测速与自动探测熔断）、双层逃生开关与 Cloud 默认纳管的签名规则包热分发（`rule-bundle.v1`）。

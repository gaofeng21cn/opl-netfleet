# 待实现方案

本目录只保存已经形成产品方向、但尚未进入当前实现和架构合同的方案。proposal 不是当前能力、
发布承诺或任务进度；是否实现仍由真实 caller、owner、最小纵向链和验收证据决定。

方案实现后，应把已经成立的当前合同吸收到 `docs/architecture/`，保留仍有未来决策价值的理由
到 `docs/decisions/`，然后删除对应 proposal。被拒绝的方案仅在能够防止高概率重复错误时保留。

## 提案列表

- [出口、服务路由与探针的统一重构设计](egress-policy.md)：四层收敛模型（`schema_version: 3`、`base-v2` 服务目录、各插件精确改动清单与分阶段落地计划）；核心产品合同已先期固化入 `docs/architecture/` 作为重构 SSOT，待 Phase 1–5 代码实现与灰度验收全部完成后删除本文。

- [`opl-netfleet-cloud.md`](opl-netfleet-cloud.md)：跨多站点集中性能监视与加密机场订阅子集下发的云端控制面（`opl-netfleet-cloud`）及设备同步插件方案。

- [下一代统一控制面与策略/探针/容灾架构方案](core-engine-consolidation.md)：在保留四层业务领域模型的基础上，以跨平台 Go 常驻控制面 `netfleetd`、极薄平台适配层与 3 类纯数据/静态叶子扩展重构底座，并同步升级轻量化策略分组、三层正交探针与四级分层容灾的目标 SSOT 与分阶段落地计划（对应 [ADR 0008](../decisions/0008-core-consolidation-and-leaf-plugins.md)）。

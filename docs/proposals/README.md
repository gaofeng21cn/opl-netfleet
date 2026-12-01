# 待实现方案

本目录只保存已经形成产品方向、但尚未进入当前实现和架构合同的方案。proposal 不是当前能力、
发布承诺或任务进度；是否实现仍由真实 caller、owner、最小纵向链和验收证据决定。

方案实现后，应把已经成立的当前合同吸收到 `docs/architecture/`，保留仍有未来决策价值的理由
到 `docs/decisions/`，然后删除对应 proposal。被拒绝的方案仅在能够防止高概率重复错误时保留。

## 提案列表

- [出口、业务分组与探针的统一设计](egress-policy.md) 定义业务路由、统一选优、服务资格和候选耗尽后的直连降级。

- [`opl-netfleet-cloud.md`](opl-netfleet-cloud.md)：跨多站点集中性能监视与加密机场订阅子集下发的云端控制面（`opl-netfleet-cloud`）及设备同步插件方案。

# 多站点云端控制面与部署边界

本文定义 `opl-netfleet-cloud`（源码位于 `cloud/`）与设备端 `site-sync`（源码位于 `core/internal/sitesync`）的租户隔离、存储抽象、密码学信封、发现鉴权及本地自治边界。具体 HTTP/RPC 路由、心跳白名单字段与统一策略结构归[公开接口与 UI](interfaces.md#跨站点控制面)。

## 产品与生产实例分离

`opl-netfleet-cloud` 承担跨网络多站点监视、租户级统一策略下发与加密订阅子集分发职责，与定位于可信局域网免登录只读展示面的 `opl-fleet-cockpit` 明确区分：

- **公开产品源码（`cloud/` 与 `core/internal/sitesync`）**：只维护通用、可自托管的多租户控制面容器与设备同步实现，严禁写入生产域名、邮箱、站点清单、订阅地址或密钥材料。
- **生产实例治理**：官方多用户生产服务与开源自托管实例均通过外部环境变量、只读密钥挂载和持久化存储注入运行时配置，零代码修改即可独立部署。

## 无状态容器与可插拔持久化（`Store`）

服务端由 Node.js 22+ 与 TypeScript 构建为单一无状态容器镜像（同时托管后端 API 与静态 Web 控制台资源）：

1. **短连接交互**：浏览器与路由器均通过标准短连接 HTTPS 访问，不在服务端维持常驻长连接会话状态，兼容单机 Docker、Kubernetes 与按需缩容至零的无服务器容器平台。
2. **统一 `Store` 接口**：业务层只通过 `cloud/src/contracts.ts` 的 `Store` 接口读写租户目录、监控快照与设备令牌哈希索引，内置两类存储适配器：
   - **`SqliteStore`**：基于 Node 内置 SQLite，适用于单机 Docker、VPS 或挂载持久卷的轻量自托管部署；
   - **`FirestoreStore`**：采用 `tenants/{owner_actor_id}/...` 集合前缀路径与先读后写事务，适用于无服务器托管环境。

## 多租户强制隔离与密文信封

1. **不可变数字主体（`owner_actor_id`）**：所有站点（`sites`）、加密订阅（`subscriptions`）、统一策略（`fleet_policy`）、设备令牌绑定与监控快照均强绑定不可变的数字主体 ID，不以可变邮箱地址作为存储主键。不同租户拥有独立命名空间，允许存在同名 `site_id` 或订阅标识且互不可见。
2. **单站点与单移动合成包独立令牌**：每台配对路由器持有独立随机生成的 43 字符高熵 `device_token`，每个移动端选择性合成订阅包（`mobile_bundles`）亦持有独立随机生成的 43 字符可吊销 `bundle_token`；服务端数据库仅存储单向 SHA-256 摘要并分别绑定 `(owner_actor_id, site_id)` 与 `(owner_actor_id, bundle_id)`。单站或单个移动合成包凭据轮转、挂起或吊销均立即生效，并实时释放或扣减该租户的全局机场并发 IP 席位账本（`max_concurrent_ips`），不影响同账户下其他站点或移动设备。
3. **AES-256-GCM AAD 信封保护与脱敏代理**：订阅 `url` 与可选 `info_url` 在落盘前均使用外部注入的 32 字节主密钥执行 AES-256-GCM 加密，并将 `tenant:{owner_actor_id}:subscription:{subscription_id}` 绑定进附加认证数据（AAD），从密码学层面阻断跨租户或跨订阅密文重放。Web 管理端接口只返回元数据、并发席位占用明细与摘要指纹，永不回传明文订阅地址；移动端默认采用云端有界脱敏代理下发（隐藏原始机场 URL、剥离伪装余量节点与限速参数、附加机场后缀防同名冲突并投影非冲突精确节点服务器 DNS）。

## 双轨鉴权与零手填地址自动发现

1. **OPL Cloud 统一发现与离线验签模式**：
   - 路由器配对与 Web 管理台登录通过统一发现入口申请短期 Ed25519 签名 `grant_token`（区分 `device:enroll` 与 `console:login` 作用域，携带租户配额如 `max_sites`）。
   - 路由器在校验下发 `origin`（强制 `https://`、拒绝私网/回环 SSRF、禁止裸跟随 HTTP 重定向）并换取长期 `device_token` 后，立即销毁内存中的用户密码，不在设备端落盘保存账号密码。
   - `opl-netfleet-cloud` 仅凭公钥或 JWKS 离线校验 `grant_token` 签名、`iss`、`aud`、`scope` 与有效期；配对完成后日常心跳与同步直连 `<origin>`，不依赖发现服务实时在线。
2. **自托管直连兼容模式**：在显式配置自托管身份提供方时，支持直连指定 `<manager-origin>` 完成管理员认证、设备配对与 `fleet-policy` CLI 本地运维。

## 设备端 Fail-Open 自治铁律

- **断云不掉网**：未启用配对的设备保持静默，不发起任何云端外联；已配对设备在云端不可达、证书异常、响应校验失败或下发配置无法通过本地编译与保护探针验证时，严格保留本地既有有效订阅与运行 Profile，维持 DIRECT-first 护栏。
- **远程切模式防锁死**：远程下发切换至 `mihomo` 或 `openwrt` 模式后，设备端保持独立同步探测并在 15 秒云端不可达（且未显式勾选允许离线断开）时自动回滚至切换前模式，防止异地误操作导致网关永久失联。
- **物理与固件禁区**：云端控制面永不提供或触发 `reboot`、`poweroff`、`sysupgrade`、`firstboot` 等设备电源或固件操作，也不接管站点本地 WAN/LAN 地址与上游基础 DNS。
- **签名规则包与镜像转发**：云端托管已签名的 `rule-bundle.v1`（结合站点 `safety.rule_bundle_pin` 计算心跳下发的 `desired_rule_bundle_version`）并代理缓存锁定的 `.mrs` 规则集（`/api/v1/agent/rule-bundle`、`/api/v1/agent/rulesets/:name`），设备端独立校验 Ed25519 `usign` 签名与 `rulesets.lock.json` SHA-256 摘要。

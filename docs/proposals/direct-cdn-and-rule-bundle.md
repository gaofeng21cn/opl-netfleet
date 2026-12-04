# 直连下载 CDN 优选与签名规则包热分发（`direct-cdn.v1` + `rule-bundle.v1`）

- **目标读者**：`netfleetd` 核心维护者、OpenWrt 网关与 macOS 宿主维护者、`opl-netfleet-cloud` 控制面维护者。
- **本文只回答一个问题**：如何在不增加用户日常出口心智负担、不在核心二进制硬编码易过期平台域名、且在上游 CDN 规则突变时可自动熔断或一键回退的前提下，为海外游戏与大型软件直连下载提供网关级原生满速体验。
- **事实源与状态声明**：本文属于 [`docs/proposals/`](README.md) 下的**待实现技术方案**，不代表当前已交付能力或线上合同。当前线上事实仍以 [`docs/architecture/overview.md`](../architecture/overview.md)、[`docs/architecture/domain-model.md`](../architecture/domain-model.md)、[`docs/architecture/cloud.md`](../architecture/cloud.md) 与 [`docs/platform/openwrt.md`](../platform/openwrt.md) 为准；方案落地后应将正式合同吸收回 `docs/architecture/` 与 `docs/decisions/` 并删除本文件。

## 1. 准入证据

按 [`docs/architecture/overview.md`](../architecture/overview.md) 与 [`docs/architecture/extensions.md`](../architecture/extensions.md) 的边界准入要求，本方案回答以下四项前置问题：

1. **当前真实需求是什么**：国内家庭与工作室网络下，PC（Windows Xbox App、Steam、Epic、Battle.net）及主机（Xbox Series X|S、PlayStation 5、Nintendo Switch）存在显著的「控制面与下载面错配」——商店浏览、登录鉴权与联机握手往往受阻，需经 `overseas` 代理出口；而几十至上百 GB 的游戏本体切片支持国内或亚太直连 CDN，若跟随整站规则进入 `overseas` 会迅速耗尽代理流量并受限于单节点带宽，若整站切回直连又会导致商店白屏、无法登录，或因国际 Akamai/Fastly Anycast 绕美欧及双栈 IPv6 抢占而掉速至数 MB/s。现有桌面端开源工具（如 [skydevil88/XboxDownload](https://github.com/skydevil88/XboxDownload)、[BeyondDimension/SteamTools](https://github.com/BeyondDimension/SteamTools) 或 [Steamcommunity 302](https://www.dogfight360.com/blog/18682/)）要求在 Windows 宿主机常驻改写系统 `hosts`、监听本机 `:80/:443` 或注入驱动，既无法无感覆盖局域网内的游戏主机，又容易与反作弊组件产生冲突。
2. **为什么现有 owner 不能直接满足**：
   - 现有 `openwrt/files/etc/opl-netfleet/policy-sources/base-v2.json` 仅将 `steam`、`xbox`、`playstation`、`nintendo` 作为粗粒度整站服务归入 `overseas`，尚未按 `MetaCubeX` 的平台下载规则集（如 [`category-game-platforms-download`](https://github.com/EdisonLe12/MIHOMO_YAMLS/blob/main/OneSmartProMCX.yaml)）及微软分发域名（[`delivery.mp.microsoft.com`](https://learn.microsoft.com/zh-cn/intune/configmgr/core/servers/deploy/configure/troubleshoot-microsoft-connected-cache)、[`5.xb.delivery.microsoft.com`](https://github.com/skydevil88/XboxDownload/blob/master/README_OpenWrt.md)）完成商店控制面与大包下载面的动静分离。
   - Xbox 国服 CDN（`assets1.xboxlive.cn` / `assets2.xboxlive.cn`）对携带国际域名 `Host: assets1.xboxlive.com` 的请求直接返回 `HTTP 403`（见 [ihciah/xbox-nginx 实测说明](https://github.com/ihciah/xbox-nginx/blob/master/README.md) 与 [Microsoft Learn 社区问答](https://learn.microsoft.com/zh-cn/answers/questions/4166838/assets1-xboxlive-cn)），纯靠 DNS 覆盖 IP 无法完成域名级切换；且冷门老游戏在 `.cn` 镜像缺包返回 `HTTP 404` 时，静态 302 规则会导致下载卡死（见 [ahaduoduoduo/xbox-speedup](https://github.com/ahaduoduoduo/xbox-speedup/blob/main/README.md)）。
   - 现有规则集与探针配置随 OpenWrt APK / macOS 安装包静态打入镜像；而上游游戏 CDN 域名切换频繁（例如 [XboxDownload 记录的 2026-11-11 微软新增 `5.xb.delivery.microsoft.com` 事件](https://github.com/skydevil88/XboxDownload/blob/master/README_OpenWrt.md)）。若无独立于二进制发版的签名规则包热分发与显式逃生开关，过期规则一旦失配就会阻碍用户正常下载。
3. **不做会导致哪个验收失败**：
   - 局域网内 Xbox / PC Xbox App 下载海外大作时，要么消耗百 GB 级 `overseas` 代理配额，要么因缺少网关级无状态 HTTP 302 降级、IPv4 优选与域名级 `AAAA` 抑制而无法跑满国内宽带，迫使用户退回在每台 Windows 电脑单独安装下载助手。
   - 一旦上游厂商变更 CDN 域名或回源鉴权逻辑，而设备仍停留在旧版静态规则且缺少界面逃生开关，用户无法在不完全停用 NetFleet 的情况下快速恢复特定平台下载。
4. **最小真实路径如何证明成立**：
   - 在 `rule-bundle.v1` 签名规则包中同时封装 `base-v2.json`（动静分离）、`rulesets.lock.json`、`probes.v1.json` 与 `direct-cdn.v1.json`（声明式 HTTP 302 + IP 优选池），由 `opl-netfleet-cloud` 心跳默认纳管下发并经 `scripts/netfleet_usign.py` 同源的 Ed25519 验签原子激活；
   - 在隔离 OpenWrt 靶机验证：`assets1.xboxlive.com` 解析至专用非私网 VIP `198.19.254.254`，`AAAA` 返回 `NODATA`，命中 `.cn` 资源时返回 `302` 至 `assets1.xboxlive.cn`，模拟 `.cn` 返回 `404` 时自动回退至 `assets1.xboxlive.com.edgesuite.net`，模拟候选 IP 全灭或关闭逃生开关时自动回退至默认国内 DoH 直连且零规则残留。

## 2. 设计原则、可插拔交互模型与非目标

### 2.1 核心架构约束

1. **核心引擎零业务字面量**：遵循 [`docs/decisions/0008-core-consolidation-and-leaf-plugins.md`](../decisions/0008-core-consolidation-and-leaf-plugins.md) 与 `tests/test_mvp_layout.py` 门禁，`core/internal/*` 只实现通用的「直连下载 CDN 优选引擎（Direct CDN Optimizer）」与「签名规则包加载器（Rule Bundle Loader）」，Go 代码、策略字段与控制面 API 均不出现 `xbox`、`steam` 或 `game` 等具体厂商硬编码；所有平台域名、VIP 重定向映射与候选网段全部收敛到声明式数据文件 `direct-cdn.v1.json`。
2. **日常零心智区分 + 异常双层逃生开关**：
   - **概览页与节点页零新增卡片**：直连下载流量本身不经过代理订阅节点，不属于代理出口（Egress），因此在设备概览页、业务卡片网格（`overseas` / `gemini` / `openai` / `claude` / `gmail` / `disney` / `netflix`）与节点选择页不新增任何「游戏下载卡片」，普通用户在日常正常使用时无需感知或配置。
   - **安全与直连策略面板提供双层逃生开关**：针对「上游规则变更早于规则包更新」的运维窗口，在 Cloud 站点策略页（`cloud/src/web/views.tsx` 的 `FleetPolicyView`）与本地高级设置页提供两级确定性逃生控制：
     1. **全局总开关（`main.direct_cdn_opt`，默认开启）**：位于 `block_proxy_quic` 与 `tailscale_bypass` 同级的「全局安全与直连能力」区域，一键停用全部 VIP 302 劫持、优选 `hosts` 注入与 `AAAA` 抑制，仅保留基础规则分流。
     2. **单生态三态开关（复用现有 `DIRECT_ECOSYSTEM_CATALOG`）**：在现有 `apple`、`microsoft`、`steam`、`xbox`、`playstation`、`nintendo` 六项生态行上，将原二态选择器升级为三态——`智能直连优选（默认）`、`普通直连（仅默认 DNS）`、`改走海外加速`。当某一平台（如 Xbox）因上游改版出现下载异常时，用户或管理员只需将该行切至「普通直连（仅默认 DNS）」即可单独绕过该生态的 302/IP 优选逻辑，无需关闭全局保护或消耗代理流量；若运营商本地直连链路本身故障，则切至「改走海外加速」将商店与下载一并切入代理。
3. **规则与二进制解耦（Cloud 默认纳管签名订阅）**：将 `base-v2.json`、`rulesets.lock.json`、`probes.v1.json` 与 `direct-cdn.v1.json` 统一打包为带单调版本号与 `usign` Ed25519 签名的 `rule-bundle.v1`。已接入 `opl-netfleet-cloud` 的设备默认跟随云端最新验签规则包（支持云端一键版本锁定/回滚 `rule_bundle_pin`）；未接入云端的独立设备支持通过官方 HTTPS Release Feed 拉取同一签名包；离线环境无感退回安装包内置种子（Bundled Seed）。
4. **全链路自动熔断与 Fail-Open**：任何签名校验失败、冷门资源 `.cn` `404`、候选 IP 探测全灭、进程超时或执行 `disable`/卸载，均必须自动退回标准默认 DNS 直连，严禁制造黑洞连接或残留 `nftables` 规则。

### 2.2 明确非目标（Non-Goals）

- **不实现联机对战 UDP 专线加速器**：竞技游戏低延迟联机依赖跨境专线选路与 NAT 类型打洞，不在直连 CDN 下载优选范围内；游戏大厅握手与商店鉴权继续复用现有 `overseas` 代理出口。
- **不在路由器伪造 HTTPS TLS 证书**：不生成本地根证书、不拦截任何 `:443` HTTPS 请求，避免破坏主机与客户端证书校验链（对比 [SteamTools 本地反代机制](https://github.com/BeyondDimension/SteamTools)）。
- **不在网关内置大体积本地缓存盘**：不引入类似 [lancachenet/monolithic](https://github.com/lancachenet/monolithic) 的百 GB 磁盘缓存层，以免撑爆软路由闪存并耦合外挂存储管理；局域网若已自行部署缓存服务器，仍可通过现有上游 DNS 协同。
- **不引入抽象空泛的 `"download"` 顶层服务 ID**：严格遵守 `tests/test_mvp_layout.py` 对禁止空泛 `"download"` 服务项的门禁，所有下载规则服务均采用具名标识（`xbox-cdn`、`steam-cdn`、`game-cdn`）并绑定锁定的 `.mrs` 规则集或官方显式域名。

## 3. 数据合同与 Schema 设计

### 3.1 签名规则包合同（`rule-bundle.v1`）

为解决规则时效性与二进制发版周期的错配，新增统一规则包清单 `rule-bundle.v1.json` 及其分离签名文件 `rule-bundle.v1.json.sig`。签名算法完全复用仓库现有 [`scripts/netfleet_usign.py`](../../scripts/netfleet_usign.py) 的纯 RFC 8032 Ed25519 `usign` 格式（OpenWrt 端公钥位于 `/etc/apk/keys/opl-netfleet-apk.pem`，`netfleetd` 二进制同时内嵌同一公钥常量以保证 OpenWrt 与 macOS 双端一致离线验签）。

```json
{
  "schema": "opl-netfleet-rule-bundle.v1",
  "bundle_version": "2026.12.03.1",
  "published_at": "2026-12-03T16:00:00Z",
  "min_netfleet_version": "0.4.0",
  "artifacts": {
    "base_policy_source": {
      "rel_path": "policy-sources/base-v2.json",
      "sha256": "6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b"
    },
    "rulesets_lock": {
      "rel_path": "rulesets.lock.json",
      "sha256": "d4735e3a265e16eee03f59718b9b5d03019c07d8b6c51f90da3a666eec13ab35"
    },
    "probes": {
      "rel_path": "probes.v1.json",
      "sha256": "4e07408562bedb8b60ce05c1decfe3ad16b72230967de01f640b7e4729b49fce"
    },
    "direct_cdn": {
      "rel_path": "direct-cdn.v1.json",
      "sha256": "4b227777d4dd1fc61c6f884f48641d02b4d121d3fd328cb08b5531fcacdabf8a"
    }
  },
  "payloads": {
    "base_policy_source": {},
    "rulesets_lock": {},
    "probes": {},
    "direct_cdn": {}
  }
}
```

#### 存储目录与优先级约束

- **内置只读种子（Bundled Seed）**：继续随安装包提供于 OpenWrt `/etc/opl-netfleet/{policy-sources/base-v2.json,rulesets.lock.json,probes.v1.json,direct-cdn.v1.json}` 与 macOS `Contents/Resources/builtin/`，并附带内置 `seed_bundle_version`。
- **动态热更新目录（Active / Previous）**：
  - OpenWrt：`/etc/opl-netfleet/rule-bundle/active/` 与回退槽 `/etc/opl-netfleet/rule-bundle/previous/`（均纳入 `sysupgrade.conf` 持久化列表，但固件升级后若内置种子版本高于 `active/bundle_version`，加载器自动以更高版本的内置种子为准并清理旧 `active/`）。
  - macOS：私有状态目录 `Application Support/OPLNetFleet/rule-bundle/{active,previous}/`。
- **验签与激活原子性**：下载的 `rule-bundle.v1.json` 必须先在临时目录 `staging/` 完成 `usign` 签名校验、`min_netfleet_version <= running_version` 兼容性检查、内部四个子 payload 的 SHA-256 摘要校验，以及 `rulesets.lock` 所需新增 `.mrs` 文件预拉取与哈希校验后，方可通过原子 `rename` 切换至 `active/` 并保留上一版至 `previous/`。

### 3.2 第一阶段规则动静分离（`base-v2.json` 与 `rulesets.lock.json`）

保持 [`base-v2.json`](../architecture/domain-model.md) 的平台无关性（不含 `proxies`、`dns` 等宿主字段），将原本整站进入 `overseas` 的平台拆分为「下载面优先 `direct` + 商店/鉴权面兜底 `overseas`」，并为每个下载服务标注所属 `ecosystem` 以便单生态覆盖联动：

```json
{
  "rule-providers": {
    "game-platforms-download": {
      "type": "file",
      "behavior": "domain",
      "format": "mrs",
      "path": "./rulesets/game-platforms-download.mrs"
    }
  },
  "services": [
    {
      "id": "xbox-cdn",
      "ecosystem": "xbox",
      "default_target": "direct",
      "dns_domains": [
        "+.xboxlive.cn",
        "assets1.xboxlive.com",
        "assets2.xboxlive.com",
        "xvcf1.xboxlive.com",
        "xvcf2.xboxlive.com",
        "d1.xboxlive.com",
        "d2.xboxlive.com",
        "dlassets.xboxlive.com",
        "dlassets2.xboxlive.com",
        "+.dl.delivery.mp.microsoft.com",
        "+.tlu.dl.delivery.mp.microsoft.com",
        "+.xb.delivery.microsoft.com",
        "assets1.xboxlive.com.edgesuite.net",
        "assets2.xboxlive.com.edgesuite.net"
      ],
      "fake_ip_filter": [
        "+.xboxlive.cn",
        "assets1.xboxlive.com",
        "assets2.xboxlive.com",
        "xvcf1.xboxlive.com",
        "xvcf2.xboxlive.com",
        "d1.xboxlive.com",
        "d2.xboxlive.com",
        "dlassets.xboxlive.com",
        "dlassets2.xboxlive.com",
        "+.dl.delivery.mp.microsoft.com",
        "+.tlu.dl.delivery.mp.microsoft.com",
        "+.xb.delivery.microsoft.com"
      ],
      "rules": [
        "DOMAIN-SUFFIX,xboxlive.cn,{target}",
        "DOMAIN,assets1.xboxlive.com,{target}",
        "DOMAIN,assets2.xboxlive.com,{target}",
        "DOMAIN,xvcf1.xboxlive.com,{target}",
        "DOMAIN,xvcf2.xboxlive.com,{target}",
        "DOMAIN,d1.xboxlive.com,{target}",
        "DOMAIN,d2.xboxlive.com,{target}",
        "DOMAIN,dlassets.xboxlive.com,{target}",
        "DOMAIN,dlassets2.xboxlive.com,{target}",
        "DOMAIN-SUFFIX,dl.delivery.mp.microsoft.com,{target}",
        "DOMAIN-SUFFIX,tlu.dl.delivery.mp.microsoft.com,{target}",
        "DOMAIN-SUFFIX,xb.delivery.microsoft.com,{target}",
        "DOMAIN,assets1.xboxlive.com.edgesuite.net,{target}",
        "DOMAIN,assets2.xboxlive.com.edgesuite.net,{target}"
      ]
    },
    {
      "id": "steam-cdn",
      "ecosystem": "steam",
      "default_target": "direct",
      "dns_domains": [
        "+.steamcontent.com",
        "+.dl.steam.clngaa.com",
        "+.dl.steam.ksyna.com",
        "+.st.dl.eccdnx.com",
        "+.st.dl.bscstorage.net",
        "+.st.dl.pinyuncloud.com"
      ],
      "fake_ip_filter": [
        "+.steamcontent.com"
      ],
      "rules": [
        "DOMAIN-SUFFIX,steamcontent.com,{target}",
        "DOMAIN-SUFFIX,dl.steam.clngaa.com,{target}",
        "DOMAIN-SUFFIX,dl.steam.ksyna.com,{target}",
        "DOMAIN-SUFFIX,st.dl.eccdnx.com,{target}",
        "DOMAIN-SUFFIX,st.dl.bscstorage.net,{target}",
        "DOMAIN-SUFFIX,st.dl.pinyuncloud.com,{target}"
      ]
    },
    {
      "id": "game-cdn",
      "default_target": "direct",
      "dns_rule_sets": [
        "game-platforms-download"
      ],
      "fake_ip_filter": [
        "+.dl.playstation.net",
        "+.d4c.nintendo.net",
        "+.cdn.nintendo.net"
      ],
      "rules": [
        "RULE-SET,game-platforms-download,{target}"
      ]
    }
  ]
}
```

- **域名选取依据**：覆盖 [Microsoft Connected Cache 官方故障排查文档](https://learn.microsoft.com/zh-cn/intune/configmgr/core/servers/deploy/configure/troubleshoot-microsoft-connected-cache) 列出的 Xbox 与 Delivery Optimization 下载域名、[XboxDownload 披露的 `5.xb.delivery.microsoft.com` 与 Akamai CNAME `assets1.xboxlive.com.edgesuite.net`](https://github.com/skydevil88/XboxDownload/blob/master/README_OpenWrt.md)、[uklans/cache-domains](https://github.com/uklans/cache-domains) 维护的 Steam 内容分发节点、[RIPE Atlas 测量的 PlayStation 下载域名 `gs2.ww.prod.dl.playstation.net`](https://labs.ripe.net/author/emileaben/whos-delivering-gta-6-a-ripe-atlas-measurement-story/) 以及 [Netify 记录的 Switch 内容分发域名 `atum.hac.lp1.d4c.nintendo.net`](https://www.netify.ai/resources/hostnames/atum.hac.lp1.d4c.nintendo.net)。
- **规则顺序与编译不变量**：`xbox-cdn`、`steam-cdn`、`game-cdn` 在 `services` 数组中必须排在 `steam`、`xbox`、`playstation`、`nintendo` 之前。编译器对 `target == "direct"` 的服务生成国内明文/DoH `nameserver-policy`（`223.5.5.5` / `1.12.12.12`）以获取国内 ECS 就近调度，同时保留 `steam`、`xbox`、`playstation`、`nintendo` 商店控制面走 `overseas` 与加密 DoH。`rulesets.lock.json` 同步锁定 `game-platforms-download.mrs` 的上游 URL 与 `sha256`，满足 `test_mvp_layout.py` 1:1 对齐校验。

### 3.3 第二阶段直连 CDN 优选配置合同（`direct-cdn.v1.json`）

新增 `core/contracts/direct-cdn-v1.schema.json` 及数据实例 `direct-cdn.v1.json`，声明无状态 HTTP 302 重定向规则与 WAN 侧候选 IP 测速池：

```json
{
  "schema": "opl-netfleet-direct-cdn.v1",
  "vip_ipv4": "198.19.254.254",
  "http_redirects": [
    {
      "id": "ms-xbox-assets-cn",
      "ecosystem": "xbox",
      "enabled": true,
      "source_hosts": [
        "assets1.xboxlive.com",
        "assets2.xboxlive.com",
        "xvcf1.xboxlive.com",
        "xvcf2.xboxlive.com",
        "d1.xboxlive.com",
        "d2.xboxlive.com"
      ],
      "target_host": "assets1.xboxlive.cn",
      "fallback_host": "assets1.xboxlive.com.edgesuite.net",
      "preserve_path_and_query": true,
      "probe_head": {
        "enabled": true,
        "pool_id": "xbox-cn-cdn",
        "timeout_ms": 800,
        "cache_ttl_sec": 1800,
        "max_cache_entries": 256
      }
    }
  ],
  "ip_pools": [
    {
      "id": "xbox-cn-cdn",
      "ecosystem": "xbox",
      "domains": [
        "assets1.xboxlive.cn",
        "assets2.xboxlive.cn"
      ],
      "suppress_aaaa": true,
      "candidates_ipv4": [
        "117.161.109.26",
        "183.216.69.146",
        "58.221.60.190"
      ],
      "probe": {
        "protocol": "http_range",
        "port": 80,
        "host_header": "assets1.xboxlive.cn",
        "path": "/",
        "expected_status": [200, 206, 400, 403, 404],
        "range_bytes": 65536,
        "tcp_timeout_ms": 800,
        "read_timeout_ms": 2000,
        "interval_sec": 1800,
        "top_k": 2
      }
    },
    {
      "id": "xbox-global-cdn-fallback",
      "ecosystem": "xbox",
      "domains": [
        "5.xb.delivery.microsoft.com",
        "dlassets.xboxlive.com",
        "dlassets2.xboxlive.com",
        "assets1.xboxlive.com.edgesuite.net",
        "assets2.xboxlive.com.edgesuite.net"
      ],
      "suppress_aaaa": true,
      "fallback_pool_id": null,
      "candidates_ipv4": [
        "23.45.228.88",
        "104.76.192.210"
      ],
      "probe": {
        "protocol": "tcp_rtt",
        "port": 443,
        "tcp_timeout_ms": 800,
        "interval_sec": 1800,
        "top_k": 2
      }
    }
  ]
}
```

#### 关键网络机制理由

- **为何选用 `198.19.254.254` 作为 302 VIP**：`198.19.0.0/16` 属于 RFC 2544 基准测试保留段，与 Mihomo 默认 `fake-ip-range`（`198.18.0.1/16`）完全正交；同时它不属于 RFC 1918 私网地址段，可避免二级路由或客户端开启 `stop-dns-rebind`（重绑定保护）时丢弃 DNS A 记录响应；且仅在 `nftables` 中对该单一 VIP 的 `tcp dport 80` 执行 `redirect to :<direct_opt_port>`，OpenWrt 自身的网关管理地址 `:80`（`uhttpd` LuCI）完全不受触碰。
- **为何必须做带 `HEAD` 存在性探测的动态 302**：Xbox 下载管线通过明文 HTTP `Range` 分片拉取加密游戏包并由主机校验切片哈希，但 `.cn` CDN 直接拒绝 `Host: assets1.xboxlive.com`（返回 `HTTP 403`，见 [ihciah/xbox-nginx](https://github.com/ihciah/xbox-nginx/blob/master/README.md)），必须通过 `302 Found` 引导客户端改发 `Host: assets1.xboxlive.cn`。对于未同步至国内镜像的冷门老游戏，`.cn` 节点会返回 `HTTP 404`；借鉴 [ahaduoduoduo/xbox-speedup](https://github.com/ahaduoduoduo/xbox-speedup/blob/main/README.md) 的智能回退思路，`netfleetd` 对去重后的包路径前缀向当前优选 `.cn` IP 发起一次 `800ms` 超时的异步 `HEAD` 探测（最多缓存 256 条路径前缀结果），命中 `200/206` 时 `302` 至 `target_host`（`assets1.xboxlive.cn`），遇到 `404` 或超时则自动 `302` 至国际原站 CNAME `fallback_host`（`assets1.xboxlive.com.edgesuite.net`），彻底消除冷门游戏卡死问题。

### 3.4 双层逃生开关与 Cloud 策略/心跳合同

#### 1. 本地策略模型 `PolicyDocumentV3`（`core/internal/policy/model.go`）

保持 `schema_version: 3` 向后兼容（未知字段经 `Extra` 原样保留，缺省值完全兼容旧策略文件）：

- `Main` 新增可选布尔指针 `DirectCDNOpt *bool`（`json:"direct_cdn_opt,omitempty"`），辅助方法 `DirectCDNOptEnabled()` 在 `nil` 时默认返回 `true`（与现有 `TailscaleBypassEnabled()` 模式一致）。
- `ServiceOverride` 新增可选字段 `DirectMode string`（`json:"direct_mode,omitempty"`），合法枚举为 `"smart"`（默认，启用匹配的 `direct-cdn.v1` 规则）与 `"plain"`（仅保留 `base-v2` 默认国内 DoH 直连，跳过该生态下全部 VIP 302 与 IP 池注入）。
- 当用户在单生态选择「改走海外加速」（`service_overrides["xbox"] = { "egress": "overseas" }`）时，编译器自动将 `base-v2` 中 `ecosystem == "xbox"` 的下载子服务（如 `xbox-cdn`）一并路由至 `overseas` 并停用其 `direct-cdn.v1` 规则，确保「切走海外」语义完整生效，不出现商店走了代理而下载仍卡在失效直连链路的情况。

```json
{
  "schema_version": 3,
  "main": {
    "target": "overseas",
    "enabled": true,
    "block_proxy_quic": true,
    "tailscale_bypass": true,
    "direct_cdn_opt": true
  },
  "service_overrides": {
    "xbox": {
      "target": "direct",
      "direct_mode": "plain"
    },
    "steam": {
      "egress": "overseas"
    }
  }
}
```

#### 2. Cloud 站点策略与 UI 三态选择器（`cloud/src/contracts.ts`、`cloud/src/web/api.ts`）

- `FleetPolicySafety` 扩展两个可选字段：
  - `direct_cdn_opt?: boolean`（默认 `true`）：对应界面「全局安全与防回退边界」中的「直连下载 CDN 优选引擎」总开关。
  - `rule_bundle_pin?: string | null`（默认 `null`）：允许管理员在极端情况下将整站或单站点锁定/回滚至指定 `bundle_version`（如 `"2026.11.28.1"`）；为 `null` 时自动跟随云端最新验签规则包。
- `DIRECT_ECOSYSTEM_CATALOG`（`apple`、`microsoft`、`steam`、`xbox`、`playstation`、`nintendo`）保持原有 6 行列表不变，每行下拉控件由二态升级为三态：

| 界面选项文案 | 写入 `service_overrides[id]` 的策略表达 | 实际运行行为 |
| --- | --- | --- |
| `智能直连优选（默认）` | 省略覆盖项（走默认直连 + `direct_mode: "smart"`） | 商店按基线分流，大包下载走国内直连并按需启用 `direct-cdn.v1` 302 降级与 IP 优选 |
| `普通直连（仅默认 DNS）` | `{ "target": "direct", "direct_mode": "plain" }` | **单生态逃生档**：立即剥离该生态的 302 劫持、优选 `hosts` 与 `AAAA` 抑制，纯走默认国内 DoH 直连 |
| `改走海外加速` | `{ "egress": "overseas" }` | 将该生态的商店与 `ecosystem` 关联下载服务全部送入 `overseas` 代理出口 |

#### 3. Cloud 心跳与规则包分发接口（`core/internal/sitesync/types.go`）

- 设备心跳上报 `HeartbeatPayload` 新增：
  - `applied_rule_bundle_version`（例如 `"2026.12.03.1"`）
  - `rule_bundle_source`（`"cloud" | "release_feed" | "bundled_seed"`）
  - `direct_cdn_degraded_pools`（当前触发自动熔断退回默认 DNS 的池 ID 列表，供云端可观测告警）
- 心跳响应 `heartbeatResponse` 新增：
  - `desired_rule_bundle_version`（由云端根据当前最新验签包或站点 `rule_bundle_pin` 计算返回）
- Cloud 新增设备拉取端点：
  - `GET /api/v1/agent/rule-bundle?version=<ver>`：返回 `{ bundle_json, signature_usign, sha256 }`。
  - `GET /api/v1/agent/rulesets/:name?sha256=<hex>`：由部署在香港/边缘的 `opl-netfleet-cloud` 缓存并镜像转发 `.mrs` 二进制文件，`netfleetd` 拉取后按 `rulesets.lock.json` 校验 `sha256`，彻底消除国内路由器直连 `raw.githubusercontent.com` 超时失败的问题。

### 3.5 状态投影与诊断输出（`/v1/status`）

遵循 [`docs/architecture/ui-state.md`](../architecture/ui-state.md) 的后端单一投影原则，`netfleetd` 在 `/v1/status` 新增通用只读摘要块 `direct_cdn` 与 `rule_bundle`（仅在高级诊断抽屉与安全设置副标题展示，不污染首页主视图）：

```json
{
  "rule_bundle": {
    "active_version": "2026.12.03.1",
    "seed_version": "2026.12.01.1",
    "source": "cloud",
    "pinned_version": null,
    "last_checked_at": "2026-12-03T16:30:00Z",
    "last_error": ""
  },
  "direct_cdn": {
    "enabled": true,
    "vip_ipv4": "198.19.254.254",
    "listen_port": 18080,
    "active_redirects": 1,
    "plain_ecosystems": [],
    "pools": [
      {
        "id": "xbox-cn-cdn",
        "ecosystem": "xbox",
        "state": "optimized",
        "selected_ips": ["117.161.109.26"],
        "rtt_ms": 14,
        "bandwidth_mbps": 612.4,
        "updated_at": "2026-12-03T16:25:10Z"
      }
    ]
  }
}
```

## 4. 端到端生命周期

### 4.1 规则维护、签名发布与三通道同步生命周期

1. **单一规则源维护**：默认规则源码统一维护在仓库 `openwrt/files/etc/opl-netfleet/`（或独立 `rules/` 目录并在构建期同步），由 Git PR 审核。CI 定时任务每日校验上游 `.mrs` 哈希与 `direct-cdn.v1.json` 候选网段连通性；当监测到上游域名变更或管理员合入规则修复后，由发布流水线调用 `scripts/netfleet_usign.py sign` 生成带新 `bundle_version` 的 `rule-bundle.v1.json` 与 `.sig`。
2. **三通道运行时获取（优先级从高到低）**：
   - **通道一（默认）：`opl-netfleet-cloud` 云管下发**。已绑定云端的设备在每次心跳（默认 30–60 秒）比对 `desired_rule_bundle_version` 与本地 `applied_rule_bundle_version`。一旦不一致（含新包发布或云端设置 `rule_bundle_pin` 回滚），后台异步拉取签名包与缺失 `.mrs`，验签落盘后触发一次轻量无损 `reconcile`。
   - **通道二（独立设备兜底）：官方 HTTPS Release Feed**。未绑定 Cloud 的设备每 12 小时（或用户点击「检查更新」时）轮询官方签名 Release 清单，使用完全相同的 `usign` 验签与 `min_netfleet_version` 门禁更新本地 `rule-bundle/active/`。
   - **通道三（纯离线兜底）：安装包内置种子（Bundled Seed）**。无外网或前两通道不可达时，直接加载随包安装的只读种子规则，保证离线冷启动 100% 可用。

### 4.2 网关接管与双栈 DNS 成对注入不变量

1. **进程内无状态 HTTP 302 Responder**：当 `main.direct_cdn_opt == true` 且存在至少一条未被单生态 `"plain"` / `"overseas"` 禁用的 `http_redirects` 规则时，`netfleetd` 在 `127.0.0.1:<direct_opt_port>` 启动轻量 HTTP 服务：
   - 仅接受 `GET` / `HEAD` 请求；非 `source_hosts` 白名单中的 `Host` 头一律返回 `421 Misdirected Request`，杜绝开放重定向滥用；
   - 响应固定携带 `Cache-Control: no-store, max-age=0`，确保规则切换或逃生开关关闭后客户端不缓存旧 302 跳转。
2. **防火墙端口重定向与所有权登记**：OpenWrt 在 `/usr/share/opl-netfleet/nikki/hijack.ut` 的 `dstnat`（局域网主机与 PC 流量）和 `nat_output`（本机流量）链注入 `ip daddr 198.19.254.254 tcp dport 80 counter redirect to :{{ direct_opt_port }}`，并将句柄记入 `ownership.json`；macOS 在宿主机网络接管层仅对目标 `198.19.254.254:80` 映射至本地 responder。
3. **Mihomo `hosts` 与 `rcode://success` 成对注入不变量**：根据 [Mihomo DNS 解析管线规范](https://wener.me/notes/service/network/proxy/mihomo/conf)，查询按 `hosts` → `nameserver-policy` → `nameserver` 顺序执行：
   - 当某域名已具备有效优选 IPv4（或已就绪的 `198.19.254.254` VIP）且 `suppress_aaaa == true` 时，`mixin.uc` **成对注入** `hosts[domain] = <ipv4>` 与 `nameserver-policy[domain] = "rcode://success"`，并确保该域名位于 `fake-ip-filter` 中。客户端查询 `A` 记录立即命中 `hosts` 返回优选 IPv4；查询 `AAAA` 记录未命中 IPv6 `hosts`，落入 `nameserver-policy` 立即返回标准空应答 `NODATA`（`rcode 0`），彻底阻断客户端通过运营商直连 IPv6 绕过 302 VIP 或慢速回源（原理对齐 [ahaduoduoduo/xbox-speedup](https://github.com/ahaduoduoduo/xbox-speedup/blob/main/README.md) 与 [SmartDNS 双栈优选策略](https://github.com/pymumu/smartdns)）。
   - **反黑洞铁律**：严禁在 `hosts[domain]` 为空时单独注入 `nameserver-policy[domain] = "rcode://success"`！冷启动首轮探测完成前或某池触发熔断时，必须**成对省略**该域名的 `hosts` 与 `rcode://success`，使其自然回退至第一阶段国内 DoH（`223.5.5.5` / `1.12.12.12`）正常解析。

### 4.3 绑定物理 WAN 的两阶段测速与自动探测熔断

借鉴 [SmartDNS](https://github.com/pymumu/smartdns) 与 [XIU2/CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) 的成熟测速模型，`netfleetd` 内置低开销周期性探测器：

1. **强制绑定物理 WAN 接口**：所有探测拨号（`net.Dialer`）显式绑定物理出口网卡（OpenWrt 使用 `SO_BINDTODEVICE` 绑定 WAN 接口，macOS 使用 `IP_BOUND_IF` 绑定物理主网卡），绕过 Mihomo TUN/TProxy 与自身 `hosts` 映射，测量真实运营商直连质量并避免回环自锁。
2. **两阶段低功耗筛选**：先对池内候选 IP 并发（上限 4 路）执行 `800ms` 超时的 TCP 握手测得 RTT，仅取 RTT 最低的前 3 个候选发起 `Range: bytes=0-65535`（64 KB）读取校验状态码与吞吐，选出最优 IP；仅当新 IP 综合得分优于当前生效 IP 超过 20% 或当前 IP 探活失败时才更新 `/var/run/opl-netfleet/direct-cdn-runtime.json` 并重载，避免频繁抖动连接。
3. **自动探测熔断（Auto Circuit-Breaker）**：若某 `ip_pool` 全部候选 IP 连续探测失败（超时、连接重置或返回非预期状态码），状态机立即将该池置为 `degraded_fallback_dns`，自动撤销该池域名的 `hosts` 与 `rcode://success` 注入（若该池作为某条 `http_redirects` 的主池且无可用 `fallback_host`，同步撤销对应 `source_hosts` 的 VIP 劫持），无需等待人工干预即可在单个探测周期内无感退回默认 DNS 直连。

### 4.4 停用、逃生与卸载清理生命周期

- **切换单生态至「普通直连（仅默认 DNS）」**：编译器在单次 `reconcile` 内剥离对应 `ecosystem` 的 VIP `hosts`、优选 IP `hosts` 与 `rcode://success`，并在无其他活跃重定向时停用本地 `:18080` responder。
- **关闭全局总开关 `main.direct_cdn_opt = false`**：立即停止进程内 HTTP 302 responder、移除 `nftables` 中 `198.19.254.254:80` 重定向规则并清空全部 `direct-cdn.v1` 注入项。
- **执行 `netfleetd action disable` 或卸载软件包**：复用 [`docs/architecture/runtime-and-recovery.md`](../architecture/runtime-and-recovery.md) 的 `gateway cleanup` 与 `ownership.json` 机制，确保删除 `/var/run/opl-netfleet/direct-cdn-runtime.json`、撤销 `nftables` 链与 Mihomo 运行态注入，宿主机恢复纯净直连。

## 5. Fail-Open 与规则过期验收矩阵

以下验收用例全部通过是本方案合入主干并转正进入 `docs/architecture/` 的硬门槛：

| 编号 | 故障 / 边界场景 | 预期系统行为与硬性验收指标 |
| --- | --- | --- |
| **F1** | **上游突改下载域名或鉴权协议（规则滞后于线上变化）** | 若候选池探活失败，自动熔断器在单轮探测内剥离 `hosts` 与 `rcode://success` 退回国内默认 DoH；若探活仍通但客户端报业务层校验错误，用户在安全/直连面板将该生态切为「普通直连（仅默认 DNS）」或切为「改走海外加速」，`reconcile` 后 3 秒内生效且无需重启路由器 |
| **F2** | **Cloud 推送紧急规则热修复或一键版本回滚** | 云端发布新 `rule-bundle.v1` 或管理员设置 `safety.rule_bundle_pin` 回滚旧版后，在线设备在 1 个心跳周期内完成 `usign` 验签与原子热加载，无需升级 `opl-netfleet` APK 或 macOS 客户端二进制 |
| **F3** | **规则包签名损坏、被篡改或 `min_netfleet_version` 不兼容** | `staging/` 验签直接拒绝并丢弃异常包，保留当前 `active/`（或内置种子）继续运行，`/v1/status.rule_bundle.last_error` 记录明确错误码，绝不加载未签名规则 |
| **F4** | **冷门老游戏在 `.cn` 镜像缺包返回 `HTTP 404` 或超时** | HTTP 302 responder 的 `800ms` `HEAD` 探测识别到 `404` 或超时后，当次即返回 `302 Found` 指向 `fallback_host`（`assets1.xboxlive.com.edgesuite.net`）并缓存该路径前缀结果，客户端无缝从国际 CDN 完成下载 |
| **F5** | **候选 IP 池全灭 / 运营商跨网阻断** | 该 `ip_pool` 状态标记为 `degraded_fallback_dns`，`hosts` 与 `rcode://success` 成对移除，域名解析自动退回 `223.5.5.5` / `1.12.12.12`，严禁出现解析空响应导致断网 |
| **F6** | **局域网双栈 IPv6 环境 + 二级路由开启 `stop-dns-rebind`** | 激活优选时，`dig A assets1.xboxlive.com` 返回非私网 `198.19.254.254`（不被重绑定保护丢弃），`dig AAAA assets1.xboxlive.com` 返回 `NOERROR` 且 `ANSWER: 0`，普通网站（如 `iana.org`）IPv6 访问完全不受影响 |
| **F7** | **OpenWrt LuCI `:80` 管理面共存校验** | 访问路由器网关自身管理地址 `:80` 正常打开 LuCI 登录页；仅目标 IP 为 `198.19.254.254:80` 的报文被 `dstnat` 重定向至 `netfleetd` 内部端口 |
| **F8** | **非法 `Host` 头与开放重定向防护** | 向 `198.19.254.254:80` 发送未列入 `source_hosts` 的任意 `Host` 请求返回 `421 Misdirected Request`，发送 `POST`/`PUT` 返回 `405 Method Not Allowed` |
| **F9** | **代理订阅节点全部宕机（触发网关自动恢复）** | 第一阶段 `xbox-cdn`、`steam-cdn`、`game-cdn` 默认走 `DIRECT`，不受代理出口健康度拖累，满速直连下载保持不中断 |
| **F10** | **全局开关关闭 / `action disable` / 软件包卸载零残留** | 关闭 `main.direct_cdn_opt` 或执行 `netfleetd action disable` 后，`nft list ruleset` 中零 `198.19.254.254` 规则残留，本地监听端口关闭，客户端恢复原始运营商解析 |

## 6. 渐进交付批次与正式文档吸收路径

为控制变更半径并确保每一批次均可独立验证回退，实施按三批推进：

1. **Batch 1 — 签名规则包（`rule-bundle.v1`）+ 第一阶段规则动静分离 + 单生态覆盖联动**：
   - 落地 `rule-bundle.v1` 打包与 `usign` 验签加载器、Cloud 心跳 `desired_rule_bundle_version` / `GET /api/v1/agent/rule-bundle` / `.mrs` 镜像端点与 `rule_bundle_pin`；
   - 更新 `base-v2.json` 与 `rulesets.lock.json`，拆分 `xbox-cdn`、`steam-cdn`、`game-cdn`，支持 `ecosystem` 级联覆盖。仅凭本批次即可解决 Steam / PlayStation / Switch 及微软常规分发域名的「不烧代理流量直连下载」与「规则独立热更新」需求。
2. **Batch 2 — 通用 `direct-cdn.v1` 引擎 + 双层逃生开关（OpenWrt 闭环）**：
   - 在 `netfleetd` 落地 `198.19.254.254` VIP 302 responder（含 `800ms` `HEAD` `404` 自动回退）、物理 WAN 绑定两阶段测速器、成对 `hosts` + `rcode://success` 注入与自动探测熔断；
   - 在 `PolicyDocumentV3`、Cloud `FleetPolicyView`、React 参考 UI 与原生 LuCI 暴露 `direct_cdn_opt` 全局开关及 6 大直连生态三态逃生选择器，完成隔离 OpenWrt 全量 F1–F10 验收。
3. **Batch 3 — macOS 宿主对齐与提案归档消解**：
   - 在 [`docs/platform/macos.md`](../platform/macos.md) 宿主侧接入同一 `rule-bundle.v1` 与 `direct-cdn.v1` 逻辑；
   - 将已验证成立的当前合同分别吸收进 [`docs/architecture/domain-model.md`](../architecture/domain-model.md)、[`docs/architecture/selection.md`](../architecture/selection.md)、[`docs/architecture/runtime-and-recovery.md`](../architecture/runtime-and-recovery.md)、[`docs/architecture/cloud.md`](../architecture/cloud.md)、[`docs/platform/openwrt.md`](../platform/openwrt.md) 与 [`docs/product/capabilities.md`](../product/capabilities.md)，将保留长期价值的取舍理由写入 `docs/decisions/`，随后按规范删除本 proposal 文件。

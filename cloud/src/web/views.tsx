import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type FormEvent,
  type KeyboardEvent,
} from "react";
import type { RemoteCommandKind, RoutingRule } from "../contracts.js";
import {
  BUILTIN_PROBE_CATALOG,
  BUILTIN_SERVICE_CARDS_CATALOG,
  DIRECT_ECOSYSTEM_CATALOG,
  COMMON_FLEET_REGIONS,
  classifySite,
  createRecommendedFleetPolicy,
  effectiveEgressQualification,
  formatBps,
  formatBytes,
  formatCommandKind,
  formatEgressDataPath,
  formatDurationSeconds,
  formatEvent,
  formatMode,
  formatReceiptTime,
  formatRegionName,
  formatRelativeTime,
  formatRemainingTTL,
  formatRuleKind,
  formatQualification,
  formatRouteState,
  formatSiteOptionLabel,
  formatSourceDisplay,
  formatUserAgent,
  formatUserMode,
  hasSoftwareUpdate,
  hasUnadoptedLocalSubscriptions,
  heartbeatDisabledEgresses,
  heartbeatEgresses,
  heartbeatEnabledEgresses,
  egressAvailableRegions,
  importFleetPolicyFromSite,
  isPolicySynced,
  policyEgresses,
  resolveSiteServiceCards,
  routingRuleEgress,
  isRevisionSynced,
  rttTier,
  sanitizeNodeName,
  shouldShowSiteId,
  siteHealthLabel,
  siteMedianRtt,
  type CustomService,
  type CustomServiceRule,
  type FleetPolicy,
  type FleetPolicyEgress,
  type FleetPolicyInput,
  type FleetPolicyProbe,
  type FleetServiceOverride,
  type HeartbeatServiceCard,
  type Site,
  type SiteConfigPatch,
  type SiteFilter,
  type Source,
  type ViewMode,
} from "./api.js";
import {
  BrandMark,
  IconAlert,
  IconCheck,
  IconClose,
  IconEdit,
  IconGlobe,
  IconGrid,
  IconKey,
  IconPin,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconTable,
  IconTrash,
  PulseStrip,
  ServiceRuleGlyph,
  QuotaProgressSvg,
  RttBarChart,
  ThroughputAreaChart,
  ThroughputSparkline,
} from "./charts.js";
import type { InspectorTarget } from "./inspector.js";

export function LoginView({
  busy,
  error,
  onLogin,
}: {
  busy: boolean;
  error: string;
  onLogin: () => void;
}) {
  return (
    <main className="login-shell">
      <section className="login-card" aria-labelledby="login-title">
        <div className="login-brand">
          <BrandMark />
          <div className="login-heading">
            <h1 id="login-title">OPL NetFleet Cloud</h1>
            <p className="muted">多站点网关性能监视与加密订阅同步控制面</p>
          </div>
        </div>
        <div className="form-stack">
          <p className="field-hint">
            通过 OPL Cloud 统一身份认证（支持通行密钥免密与 30 天单点登录），自动校验服务开通权限并严格隔离各账号站点与加密订阅。
          </p>
          {error && (
            <p className="inline-error" role="alert">
              {error}
            </p>
          )}
          <button
            type="button"
            className="btn primary btn-full"
            disabled={busy}
            onClick={onLogin}
          >
            {busy ? "正在跳转至 OPL Cloud…" : "使用 OPL Cloud 登录"}
          </button>
        </div>
      </section>
    </main>
  );
}

const PINNED_RULES_STORAGE_KEY = "opl-netfleet-pinned-rules-v1";

function loadPinnedRules(): Record<string, string[]> {
  try {
    const raw = window.localStorage.getItem(PINNED_RULES_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw) as unknown;
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: Record<string, string[]> = {};
    for (const [siteId, list] of Object.entries(parsed)) {
      if (Array.isArray(list)) {
        out[siteId] = list.filter((x): x is string => typeof x === "string").slice(0, 2);
      }
    }
    return out;
  } catch {
    return {};
  }
}

function SiteEgressCluster({
  site,
  pinnedIds,
  onTogglePin,
  onInspect,
}: {
  site: Site;
  pinnedIds: string[];
  onTogglePin: (siteId: string, egressId: string) => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [open, setOpen] = useState(false);
  const latest = site.snapshot?.latest;
  const enabled = heartbeatEnabledEgresses(latest);
  const disabled = heartbeatDisabledEgresses(latest);
  const cards = resolveSiteServiceCards(latest);
  if (!enabled.length) return <span className="muted">—</span>;

  const overseas = enabled.find((c) => c.id === "overseas") ?? enabled[0];
  const specialEnabled = enabled.filter((c) => c.id !== overseas.id);
  const pinnedSet = new Set(pinnedIds);
  const pinnedSpecial = specialEnabled.filter((c) => pinnedSet.has(c.id));
  const totalCardCount = cards.length || specialEnabled.length + disabled.length;
  const foldedOverseasNames = cards
    .filter((c) => c.base_trunk === "overseas" && c.activation === "follow_trunk")
    .map((c) => c.display_name || c.id);

  const statusTone = (cap: (typeof enabled)[number]) => {
    if (cap.state === "fallback_degraded" || cap.state === "direct_degraded" || cap.state === "unavailable") {
      return "is-warn";
    }
    if (cap.state === "normal") return "is-ok";
    return "is-muted";
  };

  return (
    <div className="egress-cluster">
      <button
        type="button"
        className="exit-trunk-chip"
        title={`${overseas.name || overseas.id}（默认总兜底主干）${overseas.node_name ? ` · ${sanitizeNodeName(overseas.node_name)}` : ""}`}
        onClick={() => onInspect({ kind: "exit", siteId: site.id, egressId: overseas.id })}
      >
        <IconGlobe />
        <strong>{overseas.name || overseas.id}</strong>
        {(overseas.region_name || overseas.region) && (
          <span> · {formatRegionName(overseas.region_name, overseas.region)}</span>
        )}
        {overseas.node_name && (
          <span className="muted exit-trunk-node"> · {sanitizeNodeName(overseas.node_name)}</span>
        )}
      </button>

      {pinnedSpecial.map((cap) => (
        <button
          key={cap.id}
          type="button"
          className="exit-pinned-chip"
          title={`${cap.name || cap.id}（已置顶${cap.temporary ? ` · ${formatRemainingTTL(undefined, cap.expires_at)}` : ""}）${cap.node_name ? ` · ${sanitizeNodeName(cap.node_name)}` : ""}`}
          onClick={() => onInspect({ kind: "exit", siteId: site.id, egressId: cap.id })}
        >
          <IconPin pinned />
          <strong>{cap.name || cap.id}</strong>
          {cap.temporary && <span className="ttl-pill-badge">⏱</span>}
          {(cap.region_name || cap.region) && (
            <span> · {formatRegionName(cap.region_name, cap.region)}</span>
          )}
          {cap.node_name && (
            <span className="muted exit-trunk-node"> · {sanitizeNodeName(cap.node_name)}</span>
          )}
        </button>
      ))}

      {(specialEnabled.length > 0 || disabled.length > 0 || cards.length > 0) && (
        <div
          className="rule-cluster-wrap"
          onMouseEnter={() => setOpen(true)}
          onMouseLeave={() => setOpen(false)}
          onFocus={() => setOpen(true)}
          onBlur={(event) => {
            if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
              setOpen(false);
            }
          }}
        >
          <div
            className="rule-icon-cluster"
            role="group"
            aria-label={`${site.name} 已独立选路业务卡片（${specialEnabled.length} / ${totalCardCount}）`}
          >
            {specialEnabled.map((cap) => (
              <button
                key={cap.id}
                type="button"
                className={pinnedSet.has(cap.id) ? "rule-icon-btn is-pinned" : "rule-icon-btn"}
                aria-label={`${cap.name || cap.id}${cap.temporary ? `（${formatRemainingTTL(undefined, cap.expires_at)}）` : ""}：${formatRegionName(cap.region_name, cap.region)}${cap.node_name ? ` · ${sanitizeNodeName(cap.node_name)}` : ""}`}
                onClick={() => onInspect({ kind: "exit", siteId: site.id, egressId: cap.id })}
              >
                <ServiceRuleGlyph egressId={cap.id} name={cap.name} />
                <span className={`rule-status-dot ${statusTone(cap)}`} aria-hidden="true" />
              </button>
            ))}
            {specialEnabled.length === 0 && (
              <span className="mono-xs muted" style={{ padding: "0 4px" }}>
                0/{totalCardCount} 独立
              </span>
            )}
          </div>

          {open && (
            <div className="rule-popover" role="dialog" aria-label={`${site.name} 业务卡片路由详情`}>
              <div className="rule-popover-head">
                <strong>{site.name} · 已独立选路业务卡片</strong>
                <span className="mono-xs muted tabular">
                  {specialEnabled.length} / {totalCardCount}
                </span>
              </div>
              {specialEnabled.length > 0 ? (
                <ul className="rule-popover-list">
                  {specialEnabled.map((cap) => {
                    const isPinned = pinnedSet.has(cap.id);
                    const regionLabel = cap.region_name || cap.region
                      ? formatRegionName(cap.region_name, cap.region)
                      : formatRouteState(cap.state);
                    const nodeLabel = sanitizeNodeName(cap.node_name || cap.node);
                    return (
                      <li key={cap.id} className="rule-popover-row">
                        <button
                          type="button"
                          className="rule-popover-main"
                          onClick={() => {
                            setOpen(false);
                            onInspect({ kind: "exit", siteId: site.id, egressId: cap.id });
                          }}
                        >
                          <ServiceRuleGlyph egressId={cap.id} name={cap.name} />
                          <span className="rule-popover-name">{cap.name || cap.id}</span>
                          {cap.temporary && (
                            <span className="ttl-pill-badge">
                              ⏱ {formatRemainingTTL(undefined, cap.expires_at)}
                            </span>
                          )}
                          <span className="rule-popover-route">
                            → {regionLabel}
                            {nodeLabel ? ` · ${nodeLabel}` : ""}
                          </span>
                          {cap.rtt_ms != null && (
                            <span className="rule-popover-rtt tabular">{cap.rtt_ms} ms</span>
                          )}
                        </button>
                        <button
                          type="button"
                          className={isPinned ? "rule-pin-btn is-pinned" : "rule-pin-btn"}
                          title={isPinned ? "取消置顶" : "置顶到站点行（单站最多 2 项）"}
                          onClick={(event) => {
                            event.stopPropagation();
                            onTogglePin(site.id, cap.id);
                          }}
                        >
                          <IconPin pinned={isPinned} />
                          <span>{isPinned ? "已置顶" : "置顶"}</span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className="mono-xs muted" style={{ margin: 0 }}>
                  当前未开启独立选路，全部业务卡片均跟随各自归属底座。
                </p>
              )}
              {foldedOverseasNames.length > 0 && (
                <div className="rule-popover-foot">
                  跟随海外加速：{foldedOverseasNames.slice(0, 8).join("、")}
                  {foldedOverseasNames.length > 8 ? ` 等 ${foldedOverseasNames.length} 项` : ""}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

export function OverviewView({
  sites,
  sources,
  busy,
  onOpenSite,
  onConnectDevice,
  onOpenSubscriptions,
  onDispatchAction,
  onDispatchFleetCheck,
  onRequestFleetUpgrade,
  onInspect,
}: {
  sites: Site[];
  sources: Source[];
  busy: boolean;
  onOpenSite: (id: string) => void;
  onConnectDevice: () => void;
  onOpenSubscriptions: () => void;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onDispatchFleetCheck: () => Promise<boolean>;
  onRequestFleetUpgrade: (sites: Site[]) => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [filter, setFilter] = useState<SiteFilter>("all");
  const [search, setSearch] = useState("");
  const [viewMode, setViewMode] = useState<ViewMode>("table");
  const [pinnedRules, setPinnedRules] = useState<Record<string, string[]>>(() => loadPinnedRules());

  function togglePinRule(siteId: string, egressId: string) {
    setPinnedRules((prev) => {
      const current = prev[siteId] ?? [];
      const exists = current.includes(egressId);
      const nextList = exists
        ? current.filter((id) => id !== egressId)
        : [...current, egressId].slice(-2);
      const next = { ...prev, [siteId]: nextList };
      try {
        window.localStorage.setItem(PINNED_RULES_STORAGE_KEY, JSON.stringify(next));
      } catch {
        // Ignore storage quota errors.
      }
      return next;
    });
  }

  const stats = useMemo(() => {
    let onlineCount = 0;
    let offlineCount = 0;
    let attentionCount = 0;
    let totalDownBps = 0;
    let totalUpBps = 0;
    let activeExits = 0;
    let measuredExits = 0;
    const rttList: number[] = [];
    const attentionSites: { site: Site; health: "attention" | "offline"; reasons: string[] }[] = [];
    const unadoptedSites: Site[] = [];
    const upgradableSites: Site[] = [];
    let checkingAnyUpdate = false;
    let upgradingAnySite = false;

    for (const site of sites) {
      const classified = classifySite(site);
      if (site.online) onlineCount += 1;
      else if (site.snapshot) offlineCount += 1;
      if (classified.health !== "online") {
        attentionCount += 1;
        attentionSites.push({
          site,
          health: classified.health,
          reasons: classified.reasons,
        });
      }
      if (hasUnadoptedLocalSubscriptions(site)) {
        unadoptedSites.push(site);
      }
      const latest = site.snapshot?.latest;
      const pendingKinds = site.pending_commands ?? [];
      if (pendingKinds.some((cmd) => cmd.kind === "check_software_update")) {
        checkingAnyUpdate = true;
      }
      const siteUpgrading =
        latest?.upgrade_state === "running" ||
        pendingKinds.some((cmd) => cmd.kind === "apply_software_update");
      if (siteUpgrading) {
        upgradingAnySite = true;
      }
      if (
        site.online &&
        !siteUpgrading &&
        hasSoftwareUpdate(latest?.software_version, latest?.available_software_version)
      ) {
        upgradableSites.push(site);
      }
      if (site.online && latest) {
        totalDownBps += latest.traffic.download_bps ?? 0;
        totalUpBps += latest.traffic.upload_bps ?? 0;
      }
      if (latest) {
        const activeEgresses = heartbeatEnabledEgresses(latest);
        activeExits += activeEgresses.length;
        for (const cap of activeEgresses) {
          if (typeof cap.rtt_ms === "number") {
            rttList.push(cap.rtt_ms);
            measuredExits += 1;
          }
        }
      }
    }

    rttList.sort((a, b) => a - b);
    const medianRtt = rttList.length ? rttList[Math.floor(rttList.length / 2)] : null;
    const syncedCount = sites.filter(isRevisionSynced).length;

    return {
      onlineCount,
      offlineCount,
      attentionCount,
      totalDownBps,
      totalUpBps,
      activeExits,
      measuredExits,
      medianRtt,
      syncedCount,
      attentionSites,
      unadoptedSites,
      upgradableSites,
      checkingAnyUpdate,
      upgradingAnySite,
    };
  }, [sites]);

  const filteredSites = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return sites.filter((site) => {
      const { health } = classifySite(site);
      if (filter !== "all" && health !== filter) return false;
      if (!needle) return true;
      const caps = heartbeatEnabledEgresses(site.snapshot?.latest)
        .flatMap((c) => [
          c.id,
          c.name,
          c.region,
          c.region_name,
          c.provider,
          c.provider_name,
          c.node_name,
        ])
        .filter(Boolean)
        .join(" ");
      return (
        site.name.toLowerCase().includes(needle) ||
        site.id.toLowerCase().includes(needle) ||
        caps.toLowerCase().includes(needle)
      );
    });
  }, [sites, filter, search]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1>多站点运行总览</h1>
          <p className="muted">
            统一托管路由器订阅、实时查看出口节点与延迟，并在云端远程下发配置。
          </p>
        </div>
        <div className="header-actions">
          <button
            type="button"
            className="btn secondary"
            disabled={busy || sites.length === 0 || stats.checkingAnyUpdate}
            onClick={() => void onDispatchFleetCheck()}
          >
            <IconRefresh spinning={stats.checkingAnyUpdate} />
            <span>{stats.checkingAnyUpdate ? "检查更新中…" : "检查全网更新"}</span>
          </button>
          {(stats.upgradableSites.length > 0 || stats.upgradingAnySite) && (
            <button
              type="button"
              className="btn primary"
              disabled={busy || stats.upgradableSites.length === 0}
              onClick={() => onRequestFleetUpgrade(stats.upgradableSites)}
            >
              <IconRefresh spinning={stats.upgradingAnySite && stats.upgradableSites.length === 0} />
              <span>
                {stats.upgradableSites.length > 0
                  ? `一键升级全部（${stats.upgradableSites.length}）`
                  : "全网升级中…"}
              </span>
            </button>
          )}
          <button type="button" className="btn secondary" onClick={onOpenSubscriptions}>
            订阅库（{sources.length}）
          </button>
          <button type="button" className="btn primary" onClick={onConnectDevice}>
            <IconPlus />
            <span>接入新设备</span>
          </button>
        </div>
      </div>

      {stats.unadoptedSites.map((site) => {
        const locals = site.snapshot?.latest.local_subscriptions ?? [];
        const adopting = (site.pending_commands ?? []).some(
          (cmd) => cmd.kind === "adopt_local_subscriptions",
        );
        const names = locals
          .slice(0, 3)
          .map((item) => item.display_name || (item.alias ? `${item.name} · ${item.alias}` : item.name))
          .join("、");
        return (
          <section key={site.id} className="adoption-banner" aria-label="本机订阅待导入云端">
            <div className="adoption-copy">
              <strong>
                「{site.name}」检测到 {locals.length} 个本机订阅尚未纳入云端统一管理
              </strong>
              <p className="muted">
                {names}
                {locals.length > 3 ? ` 等共 ${locals.length} 项` : ""}
                {" · 导入后将自动加密入库并转为云端权威托管。"}
              </p>
            </div>
            <div className="header-actions">
              <button
                type="button"
                className="btn secondary btn-sm"
                onClick={() => onOpenSite(site.id)}
              >
                进入站点配置
              </button>
              <button
                type="button"
                className="btn primary"
                disabled={busy || adopting}
                onClick={() =>
                  void onDispatchAction(site.id, "adopt_local_subscriptions")
                }
              >
                <IconRefresh spinning={adopting} />
                <span>{adopting ? "正在导入云端…" : "一键导入到云端"}</span>
              </button>
            </div>
          </section>
        );
      })}

      <section className="kpi-strip" aria-label="全网站点汇总指标">
        <div className="kpi-cell">
          <span className="kpi-label">在线站点</span>
          <strong className="kpi-value tabular">
            {stats.onlineCount} / {sites.length}
          </strong>
          <span className="kpi-sub muted tabular">
            {stats.syncedCount} 已同步 · {stats.offlineCount} 离线
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">实时总吞吐</span>
          <strong className="kpi-value tabular">↓ {formatBps(stats.totalDownBps)}</strong>
          <span className="kpi-sub muted tabular">↑ {formatBps(stats.totalUpBps)} 上行</span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">出口中位延迟</span>
          <strong className="kpi-value tabular">
            {stats.medianRtt != null ? `${stats.medianRtt} ms` : "暂无 RTT"}
          </strong>
          <span className="kpi-sub muted tabular">
            {stats.measuredExits} / {stats.activeExits} 个出口已测速
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">订阅库与状态</span>
          <strong className="kpi-value tabular">{sources.length} 条订阅</strong>
          <span className="kpi-sub muted tabular">
            {stats.attentionCount} 个站点需关注
          </span>
        </div>
      </section>

      {stats.attentionSites.length > 0 && (
        <section className="attention-panel" aria-labelledby="attention-heading">
          <div className="attention-head">
            <div className="attention-title">
              <IconAlert />
              <h2 id="attention-heading">需要关注</h2>
            </div>
            <span className="mono-xs muted tabular">
              共 {stats.attentionSites.length} 个站点
            </span>
          </div>
          <ul className="attention-list">
            {stats.attentionSites.map(({ site, health, reasons }) => (
              <li key={site.id} className="attention-row">
                <div className="attention-meta">
                  <span
                    className={
                      health === "offline" ? "status-dot is-offline" : "status-dot is-warn"
                    }
                    aria-hidden="true"
                  />
                  <strong>{site.name}</strong>
                  {shouldShowSiteId(site, sites) && (
                    <code className="mono-pill">{site.id}</code>
                  )}
                  <span className="attention-reasons">{reasons.join(" · ")}</span>
                </div>
                <button
                  type="button"
                  className="btn-inline-link"
                  onClick={() => onOpenSite(site.id)}
                >
                  管理站点
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section className="panel" aria-labelledby="sites-directory-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="sites-directory-heading">站点列表</h2>
            <span className="count-badge tabular">{filteredSites.length}</span>
          </div>
          <div className="toolbar-controls">
            <div className="filter-pills" role="group" aria-label="按站点状态筛选">
              {(["all", "online", "attention", "offline"] as SiteFilter[]).map((key) => (
                <button
                  key={key}
                  type="button"
                  className={filter === key ? "pill-btn is-active" : "pill-btn"}
                  aria-pressed={filter === key}
                  onClick={() => setFilter(key)}
                >
                  {key === "all" ? "全部" : siteHealthLabel(key)}
                </button>
              ))}
            </div>
            <div className="search-input-wrap">
              <IconSearch />
              <label htmlFor="site-filter-search" className="sr-only">
                筛选站点
              </label>
              <input
                id="site-filter-search"
                type="search"
                value={search}
                onChange={(event) => setSearch(event.target.value)}
                placeholder="筛选站点、地区、节点或机场…"
              />
            </div>
            <div className="view-switch" role="group" aria-label="视图切换">
              <button
                type="button"
                className={viewMode === "table" ? "switch-btn is-active" : "switch-btn"}
                aria-pressed={viewMode === "table"}
                onClick={() => setViewMode("table")}
                title="表格视图"
              >
                <IconTable />
                <span>表格</span>
              </button>
              <button
                type="button"
                className={viewMode === "cards" ? "switch-btn is-active" : "switch-btn"}
                aria-pressed={viewMode === "cards"}
                onClick={() => setViewMode("cards")}
                title="卡片视图"
              >
                <IconGrid />
                <span>卡片</span>
              </button>
            </div>
          </div>
        </div>

        {sites.length === 0 ? (
          <div className="empty-state">
            <h3>暂无已配对站点</h3>
            <p className="muted">
              在 OpenWrt 路由器 LuCI「云端」页面中使用 OPL Gateway 账号登录配对后，路由器状态与订阅管理即可无缝接入此处。
            </p>
            <button type="button" className="btn primary" onClick={onConnectDevice}>
              <IconPlus />
              <span>接入第一台设备</span>
            </button>
          </div>
        ) : filteredSites.length === 0 ? (
          <div className="empty-state">
            <h3>没有符合条件的站点</h3>
            <p className="muted">请清空筛选关键词或切换状态过滤标签以查看全部站点。</p>
            <button
              type="button"
              className="btn secondary"
              onClick={() => {
                setFilter("all");
                setSearch("");
              }}
            >
              重置筛选
            </button>
          </div>
        ) : viewMode === "table" ? (
          <div
            tabIndex={0}
            role="region"
            aria-labelledby="sites-directory-heading"
            className="table-wrapper"
          >
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">站点</th>
                  <th scope="col">状态</th>
                  <th scope="col">出口与节点（点击微调）</th>
                  <th scope="col">延迟</th>
                  <th scope="col">速率与趋势</th>
                  <th scope="col">同步状态</th>
                  <th scope="col" className="col-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {filteredSites.map((site) => {
                  const { health } = classifySite(site);
                  const latest = site.snapshot?.latest;
                  const median = siteMedianRtt(site);
                  const tier = rttTier(median ?? undefined);
                  const synced = isRevisionSynced(site);
                  const pendingCount = site.pending_commands?.length ?? 0;
                  return (
                    <tr key={site.id}>
                      <th scope="row" className="sticky-col">
                        <button
                          type="button"
                          className="row-title-btn"
                          onClick={() => onOpenSite(site.id)}
                        >
                          <span className="row-title-text">{site.name}</span>
                          {shouldShowSiteId(site, sites) && (
                            <span className="mono-xs muted">{site.id}</span>
                          )}
                        </button>
                      </th>
                      <td data-label="状态">
                        <span className={`status-pill is-${health}`}>
                          <span className={`status-dot is-${health}`} aria-hidden="true" />
                          <span>{siteHealthLabel(health)}</span>
                        </span>
                        <div className="cell-sub muted mono-xs">
                          {site.snapshot
                            ? `${formatMode(latest?.mode)} · ${formatRelativeTime(site.snapshot.last_seen_at)}`
                            : "尚未上报"}
                        </div>
                      </td>
                      <td data-label="出口与节点">
                        <SiteEgressCluster
                          site={site}
                          pinnedIds={pinnedRules[site.id] ?? []}
                          onTogglePin={togglePinRule}
                          onInspect={onInspect}
                        />
                      </td>
                      <td data-label="延迟">
                        {median != null ? (
                          <span className={`rtt-pill is-${tier} tabular`}>{median} ms</span>
                        ) : (
                          <span className="muted tabular">—</span>
                        )}
                      </td>
                      <td data-label="速率与趋势">
                        <div className="rate-spark-cell">
                          <div className="tabular mono-xs rate-lines">
                            <div>↓ {formatBps(latest?.traffic.download_bps)}</div>
                            <div className="muted">↑ {formatBps(latest?.traffic.upload_bps)}</div>
                          </div>
                          <ThroughputSparkline
                            points={site.snapshot?.trend ?? []}
                            label={`${site.name} 吞吐趋势图`}
                          />
                        </div>
                      </td>
                      <td data-label="同步状态">
                        <span
                          className={
                            synced
                              ? "rev-pill is-synced"
                              : "rev-pill is-pending"
                          }
                          title={`订阅版本 ${latest?.applied_revision ?? "—"} / ${site.revision}`}
                        >
                          {synced ? "已同步" : "待同步"}
                        </span>
                        <div className="cell-sub muted mono-xs">
                          {latest?.software_version && (
                            <code className="mono-pill">
                              v{latest.software_version.replace(/^v/, "")}
                            </code>
                          )}{" "}
                          {(latest?.upgrade_state === "running" ||
                            (site.pending_commands ?? []).some(
                              (cmd) => cmd.kind === "apply_software_update",
                            )) && (
                            <span className="poll-pill is-burst">升级中</span>
                          )}
                          {!(
                            latest?.upgrade_state === "running" ||
                            (site.pending_commands ?? []).some(
                              (cmd) => cmd.kind === "apply_software_update",
                            )
                          ) &&
                            hasSoftwareUpdate(
                              latest?.software_version,
                              latest?.available_software_version,
                            ) &&
                            latest?.available_software_version && (
                              <span className="rev-pill is-pending">
                                可升 v{latest.available_software_version.replace(/^v/, "")}
                              </span>
                            )}{" "}
                          {pendingCount > 0
                            ? `${pendingCount} 条指令执行中`
                            : `已授权 ${site.grants.length} 条订阅`}
                        </div>
                      </td>
                      <td data-label="操作" className="col-right">
                        <button
                          type="button"
                          className="btn secondary btn-sm"
                          onClick={() => onOpenSite(site.id)}
                        >
                          控制台
                        </button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="site-card-grid">
            {filteredSites.map((site) => {
              const { health, reasons } = classifySite(site);
              const latest = site.snapshot?.latest;
              const median = siteMedianRtt(site);
              const synced = isRevisionSynced(site);

              return (
                <article key={site.id} className="site-card">
                  <header className="site-card-head">
                    <div className="site-card-title">
                      <h3>
                        <button
                          type="button"
                          className="card-link-btn"
                          onClick={() => onOpenSite(site.id)}
                        >
                          {site.name}
                        </button>
                      </h3>
                      {shouldShowSiteId(site, sites) && (
                        <code className="mono-xs muted">{site.id}</code>
                      )}
                      {latest?.software_version && (
                        <code className="mono-pill">
                          v{latest.software_version.replace(/^v/, "")}
                        </code>
                      )}
                      {hasSoftwareUpdate(
                        latest?.software_version,
                        latest?.available_software_version,
                      ) &&
                        latest?.available_software_version && (
                          <span className="rev-pill is-pending">
                            可升 v{latest.available_software_version.replace(/^v/, "")}
                          </span>
                        )}
                    </div>
                    <span className={`status-pill is-${health}`}>
                      <span className={`status-dot is-${health}`} aria-hidden="true" />
                      <span>{siteHealthLabel(health)}</span>
                    </span>
                  </header>

                  <div className="site-card-pulse">
                    <PulseStrip
                      points={site.snapshot?.trend ?? []}
                      online={site.online}
                      slots={28}
                    />
                    <span className="mono-xs muted tabular">
                      {formatRelativeTime(site.snapshot?.last_seen_at)}
                    </span>
                  </div>

                  <SiteEgressCluster
                    site={site}
                    pinnedIds={pinnedRules[site.id] ?? []}
                    onTogglePin={togglePinRule}
                    onInspect={onInspect}
                  />

                  <dl className="site-card-metrics tabular">
                    <div>
                      <dt>实时速率</dt>
                      <dd>
                        ↓ {formatBps(latest?.traffic.download_bps)} · ↑{" "}
                        {formatBps(latest?.traffic.upload_bps)}
                      </dd>
                    </div>
                    <div>
                      <dt>出口中位延迟</dt>
                      <dd>{median != null ? `${median} ms` : "—"}</dd>
                    </div>
                    <div>
                      <dt>运行模式</dt>
                      <dd>{formatMode(latest?.mode)}</dd>
                    </div>
                    <div>
                      <dt>配置版本</dt>
                      <dd>
                        {latest?.applied_revision ?? "—"} / {site.revision}{" "}
                        {synced ? "· 已同步" : "· 待同步"}
                      </dd>
                    </div>
                  </dl>

                  <footer className="site-card-foot">
                    <span className="mono-xs muted">
                      {reasons[0]} · 云端授权 {site.grants.length} 条
                    </span>
                    <button
                      type="button"
                      className="btn secondary btn-sm"
                      onClick={() => onOpenSite(site.id)}
                    >
                      打开控制台
                    </button>
                  </footer>
                </article>
              );
            })}
          </div>
        )}
      </section>
    </div>
  );
}

type SiteTab = "exits" | "subscriptions" | "routing" | "settings" | "pairing";
type EgressSelectionDraft = Record<
  string,
  { mode: "automatic" | "region"; region_id?: string }
>;
type AutomationDraft = {
  enabled: boolean;
  selection_interval_seconds: number;
  subscription_refresh_enabled: boolean;
  subscription_refresh_interval_seconds: number;
};

export function SiteDetailView({
  site,
  sites,
  sources,
  fleetPolicy,
  busy,
  onRenameSite,
  onSaveSiteConfig,
  onDispatchAction,
  onRotateToken,
  onRevokeToken,
  onDeleteSite,
  onOpenSubscriptions,
  onOpenPolicy,
  onInspect,
}: {
  site: Site;
  sites: Site[];
  sources: Source[];
  fleetPolicy: FleetPolicy | null;
  busy: boolean;
  onRenameSite: (site: Site) => void;
  onSaveSiteConfig: (siteId: string, patch: SiteConfigPatch) => Promise<boolean>;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onRotateToken: (site: Site) => void;
  onRevokeToken: (site: Site) => void;
  onDeleteSite: (site: Site) => void;
  onOpenSubscriptions: () => void;
  onOpenPolicy: () => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [tab, setTab] = useState<SiteTab>("exits");
  const tabRefs = useRef<(HTMLButtonElement | null)[]>([]);

  const latest = site.snapshot?.latest;
  const trend = site.snapshot?.trend ?? [];
  const policySummary = latest?.policy_summary;
  const availableRegions = latest?.available_regions ?? [];

  const initialRoles = useMemo(() => {
    const roles: Record<string, "primary" | "reserve"> = {
      ...(site.provider_roles ?? {}),
    };
    for (const p of policySummary?.providers ?? []) {
      if (!roles[p.section]) roles[p.section] = p.role;
      if (!roles[p.id]) roles[p.id] = p.role;
    }
    return roles;
  }, [site.provider_roles, policySummary]);

  const initialExitSelections = useMemo(() => {
    const out: EgressSelectionDraft = {};
    for (const egress of heartbeatEgresses(latest)) {
      if (egress.user_mode === "manual_region" && egress.region) {
        out[egress.id] = { mode: "region", region_id: egress.region };
      } else {
        out[egress.id] = { mode: "automatic" };
      }
    }
    return out;
  }, [latest?.egresses]);

  const initialAutomation = useMemo<AutomationDraft>(
    () => ({
      enabled: policySummary?.automation.enabled ?? true,
      selection_interval_seconds:
        policySummary?.automation.selection_interval_seconds ?? 1800,
      subscription_refresh_enabled:
        policySummary?.automation.subscription_refresh_enabled ?? true,
      subscription_refresh_interval_seconds:
        policySummary?.automation.subscription_refresh_interval_seconds ?? 43200,
    }),
    [policySummary],
  );

  const [draftGrants, setDraftGrants] = useState<string[]>(site.grants);
  const [draftRoles, setDraftRoles] = useState<Record<string, "primary" | "reserve">>(
    initialRoles,
  );
  const [draftExits, setDraftExits] = useState<EgressSelectionDraft>(
    initialExitSelections,
  );
  const [draftRules, setDraftRules] = useState<RoutingRule[]>(
    policySummary?.routing_rules ?? [],
  );
  const [draftAutomation, setDraftAutomation] = useState<AutomationDraft>(
    initialAutomation,
  );
  const [draftMode, setDraftMode] = useState<"netfleet" | "mihomo" | "openwrt">(
    latest?.mode === "mihomo" || latest?.mode === "openwrt"
      ? latest.mode
      : "netfleet",
  );
  const [allowOfflineDisconnect, setAllowOfflineDisconnect] = useState(false);

  const [dirtySections, setDirtySections] = useState<{
    grants: boolean;
    roles: boolean;
    exits: boolean;
    rules: boolean;
    automation: boolean;
    mode: boolean;
  }>({
    grants: false,
    roles: false,
    exits: false,
    rules: false,
    automation: false,
    mode: false,
  });

  const [newRuleKind, setNewRuleKind] = useState<"domain_suffix" | "ip_cidr">(
    "domain_suffix",
  );
  const [newRuleValue, setNewRuleValue] = useState("");
  const [newRuleTarget, setNewRuleTarget] = useState("direct");
  const [ruleSearch, setRuleSearch] = useState("");
  const [ruleTargetFilter, setRuleTargetFilter] = useState("all");
  const [configError, setConfigError] = useState("");
  const [quickCard, setQuickCard] = useState<HeartbeatServiceCard | null>(null);

  const siteServiceCards = useMemo(() => resolveSiteServiceCards(latest), [latest]);
  const directFoldedCards = useMemo(
    () => siteServiceCards.filter((c) => c.base_trunk === "direct" && c.activation === "follow_trunk"),
    [siteServiceCards],
  );
  const directActiveCards = useMemo(
    () => siteServiceCards.filter((c) => c.base_trunk === "direct" && c.activation !== "follow_trunk"),
    [siteServiceCards],
  );
  const overseasFoldedCards = useMemo(
    () => siteServiceCards.filter((c) => c.base_trunk === "overseas" && c.activation === "follow_trunk"),
    [siteServiceCards],
  );
  const overseasDirectOverrideCards = useMemo(
    () =>
      siteServiceCards.filter(
        (c) => c.base_trunk === "overseas" && c.activation !== "follow_trunk" && c.target_mode === "direct",
      ),
    [siteServiceCards],
  );
  const cardByEgressId = useMemo(() => {
    const map = new Map<string, HeartbeatServiceCard>();
    for (const c of siteServiceCards) {
      if (c.activation !== "follow_trunk" && c.egress_id && c.egress_id !== "direct" && c.egress_id !== "overseas") {
        map.set(c.egress_id, c);
      }
      if (c.activation !== "follow_trunk" && c.card_egress_id && !map.has(c.card_egress_id)) {
        map.set(c.card_egress_id, c);
      }
    }
    return map;
  }, [siteServiceCards]);

  useEffect(() => {
    setDirtySections({
      grants: false,
      roles: false,
      exits: false,
      rules: false,
      automation: false,
      mode: false,
    });
    setDraftGrants(site.grants);
    setDraftRoles(initialRoles);
    setDraftExits(initialExitSelections);
    setDraftRules(policySummary?.routing_rules ?? []);
    setDraftAutomation(initialAutomation);
    setDraftMode(
      latest?.mode === "mihomo" || latest?.mode === "openwrt"
        ? latest.mode
        : "netfleet",
    );
    setAllowOfflineDisconnect(false);
    setRuleSearch("");
    setRuleTargetFilter("all");
    setConfigError("");
    setQuickCard(null);
    const firstEgress = policyEgresses(latest)[0]?.id;
    setNewRuleTarget(firstEgress || "direct");
  }, [site.id]);

  useEffect(() => {
    if (!dirtySections.grants) setDraftGrants(site.grants);
  }, [site.grants, dirtySections.grants]);

  useEffect(() => {
    if (!dirtySections.roles) setDraftRoles(initialRoles);
  }, [initialRoles, dirtySections.roles]);

  useEffect(() => {
    if (!dirtySections.exits) setDraftExits(initialExitSelections);
  }, [initialExitSelections, dirtySections.exits]);

  useEffect(() => {
    if (!dirtySections.rules) setDraftRules(policySummary?.routing_rules ?? []);
  }, [policySummary?.routing_rules, dirtySections.rules]);

  useEffect(() => {
    if (!dirtySections.automation) setDraftAutomation(initialAutomation);
  }, [initialAutomation, dirtySections.automation]);

  useEffect(() => {
    if (!dirtySections.mode && latest?.mode) {
      if (
        latest.mode === "netfleet" ||
        latest.mode === "mihomo" ||
        latest.mode === "openwrt"
      ) {
        setDraftMode(latest.mode);
      }
    }
  }, [latest?.mode, dirtySections.mode]);

  const { health, reasons } = classifySite(site);
  const synced = isRevisionSynced(site);

  const normalizedDraftGrants = [...new Set(draftGrants)].sort();
  const normalizedSavedGrants = [...new Set(site.grants)].sort();
  const grantsDirty =
    normalizedDraftGrants.join(",") !== normalizedSavedGrants.join(",");

  const rolesDirty = useMemo(() => {
    for (const id of normalizedDraftGrants) {
      const a = draftRoles[id] ?? "primary";
      const b = initialRoles[id] ?? "primary";
      if (a !== b) return true;
    }
    return false;
  }, [normalizedDraftGrants, draftRoles, initialRoles]);

  const exitsDirty = useMemo(() => {
    for (const [capId, sel] of Object.entries(draftExits)) {
      const init = initialExitSelections[capId];
      if (!init) continue;
      if (sel.mode !== init.mode || (sel.mode === "region" && sel.region_id !== init.region_id)) {
        return true;
      }
    }
    return false;
  }, [draftExits, initialExitSelections]);

  const rulesDirty = useMemo(
    () =>
      JSON.stringify(draftRules) !==
      JSON.stringify(policySummary?.routing_rules ?? []),
    [draftRules, policySummary?.routing_rules],
  );

  const automationDirty = useMemo(
    () =>
      JSON.stringify(draftAutomation) !== JSON.stringify(initialAutomation),
    [draftAutomation, initialAutomation],
  );

  const savedMode =
    latest?.mode === "mihomo" || latest?.mode === "openwrt"
      ? latest.mode
      : "netfleet";
  const modeDirty = !!latest?.mode && draftMode !== savedMode;

  const dirtyLabels = [
    exitsDirty && "出口选路",
    grantsDirty && "订阅授权",
    rolesDirty && "主备角色",
    rulesDirty && "分流规则",
    modeDirty && "运行模式",
    automationDirty && "自动化调度",
  ].filter((item): item is string => typeof item === "string");

  const dirtyCount = dirtyLabels.length;

  function discardChanges() {
    setDirtySections({
      grants: false,
      roles: false,
      exits: false,
      rules: false,
      automation: false,
      mode: false,
    });
    setDraftGrants(site.grants);
    setDraftRoles(initialRoles);
    setDraftExits(initialExitSelections);
    setDraftRules(policySummary?.routing_rules ?? []);
    setDraftAutomation(initialAutomation);
    setDraftMode(savedMode);
    setAllowOfflineDisconnect(false);
    setConfigError("");
  }

  async function applyAllChanges() {
    setConfigError("");
    if (
      (grantsDirty || rolesDirty) &&
      normalizedDraftGrants.length > 0 &&
      !normalizedDraftGrants.some(
        (id) => (draftRoles[id] ?? "primary") === "primary",
      )
    ) {
      setConfigError("至少需要保留 1 个已授权订阅的主用（primary）角色。");
      setTab("subscriptions");
      return;
    }
    if (
      automationDirty &&
      (draftAutomation.selection_interval_seconds < 300 ||
        draftAutomation.selection_interval_seconds > 86400 ||
        draftAutomation.subscription_refresh_interval_seconds < 3600 ||
        draftAutomation.subscription_refresh_interval_seconds > 604800)
    ) {
      setConfigError("自动化周期数值超出允许范围，请核对后再应用。");
      setTab("settings");
      return;
    }

    const patch: SiteConfigPatch = {};
    if (grantsDirty) patch.grants = normalizedDraftGrants;
    if (rolesDirty || grantsDirty) {
      const nextRoles: Record<string, "primary" | "reserve"> = {};
      for (const id of normalizedDraftGrants) {
        nextRoles[id] = draftRoles[id] ?? "primary";
      }
      if (Object.keys(nextRoles).length > 0) patch.provider_roles = nextRoles;
    }
    if (exitsDirty) {
      const nextExits: NonNullable<SiteConfigPatch["egress_selections"]> = {};
      for (const [capId, sel] of Object.entries(draftExits)) {
        const init = initialExitSelections[capId];
        if (
          !init ||
          sel.mode !== init.mode ||
          (sel.mode === "region" && sel.region_id !== init.region_id)
        ) {
          nextExits[capId] =
            sel.mode === "region"
              ? { mode: "region", region_id: sel.region_id }
              : { mode: sel.mode };
        }
      }
      if (Object.keys(nextExits).length > 0) patch.egress_selections = nextExits;
    }
    if (rulesDirty) patch.routing_rules = draftRules;
    if (automationDirty) patch.automation = draftAutomation;
    if (modeDirty) {
      patch.operating_mode = {
        mode: draftMode,
        ...(draftMode !== "netfleet" && allowOfflineDisconnect
          ? { allow_offline_disconnect: true }
          : {}),
      };
    }

    const ok = await onSaveSiteConfig(site.id, patch);
    if (ok) discardChanges();
  }

  function addRoutingRule() {
    setConfigError("");
    const cleaned = newRuleValue.trim();
    if (!cleaned || /\s/.test(cleaned) || cleaned.length > 253) {
      setConfigError("请填写合法的域名后缀（如 openai.com）或 IP CIDR（如 10.0.0.0/8）。");
      return;
    }
    const nextRule: RoutingRule =
      newRuleTarget === "direct"
        ? { kind: newRuleKind, value: cleaned, target: "direct" }
        : { kind: newRuleKind, value: cleaned, egress: newRuleTarget };
    setDirtySections((prev) => ({ ...prev, rules: true }));
    setDraftRules((prev) => [...prev, nextRule]);
    setNewRuleValue("");
  }

  const tabs: { id: SiteTab; label: string; count?: number }[] = [
    { id: "exits", label: "概览与出口", count: heartbeatEgresses(latest).length },
    { id: "subscriptions", label: "订阅与主备", count: site.grants.length },
    {
      id: "routing",
      label: "分流规则",
      count: draftRules.length,
    },
    { id: "settings", label: "运行与自动化" },
    { id: "pairing", label: "设备接入" },
  ];

  function handleTabKeyDown(event: KeyboardEvent<HTMLButtonElement>, idx: number) {
    let next = idx;
    if (event.key === "ArrowRight") next = (idx + 1) % tabs.length;
    else if (event.key === "ArrowLeft") next = (idx - 1 + tabs.length) % tabs.length;
    else if (event.key === "Home") next = 0;
    else if (event.key === "End") next = tabs.length - 1;
    else return;

    event.preventDefault();
    setTab(tabs[next].id);
    tabRefs.current[next]?.focus();
  }

  const mergedQuotas = useMemo(() => {
    const reportedMap = new Map(
      (latest?.quotas ?? []).map((q) => [q.provider, q] as const),
    );
    const providerDisplayMap = new Map<string, string>();
    for (const src of sources) {
      providerDisplayMap.set(src.id, formatSourceDisplay(src));
      const underscored = src.id.replace(/-/g, "_");
      if (!providerDisplayMap.has(underscored)) {
        providerDisplayMap.set(underscored, formatSourceDisplay(src));
      }
    }
    for (const p of policySummary?.providers ?? []) {
      const label = p.display_name || providerDisplayMap.get(p.id) || p.id;
      providerDisplayMap.set(p.id, label);
      providerDisplayMap.set(p.section, label);
    }
    const order: string[] = [];
    const pushId = (id: string) => {
      if (id && !order.includes(id)) order.push(id);
    };
    for (const q of latest?.quotas ?? []) pushId(q.provider);
    for (const p of policySummary?.providers ?? []) {
      if (p.enabled !== false) pushId(p.section || p.id);
    }
    for (const gid of site.grants) {
      if (reportedMap.has(gid)) pushId(gid);
      else if (reportedMap.has(gid.replace(/-/g, "_"))) pushId(gid.replace(/-/g, "_"));
      else pushId(gid);
    }
    return order.map((id) => {
      const q = reportedMap.get(id) ?? reportedMap.get(id.replace(/-/g, "_"));
      const displayName =
        q?.provider_name || providerDisplayMap.get(id) || id;
      return {
        provider: id,
        provider_name: displayName,
        reported: !!q,
        remaining_bytes: q?.remaining_bytes,
        total_bytes: q?.total_bytes,
      };
    });
  }, [latest?.quotas, policySummary?.providers, site.grants, sources]);

  const egressChoices = useMemo(() => {
    const map = new Map<string, string>();
    for (const egress of policyEgresses(latest)) {
      map.set(egress.id, egress.display_name || egress.id);
    }
    for (const egress of heartbeatEgresses(latest)) {
      if (!map.has(egress.id)) map.set(egress.id, egress.display_name || egress.name || egress.id);
    }
    return [...map.entries()].map(([id, label]) => ({ id, label }));
  }, [policySummary?.egresses, latest?.egresses]);

  const filteredRules = useMemo(() => {
    const needle = ruleSearch.trim().toLowerCase();
    return draftRules
      .map((rule, origIdx) => ({ rule, origIdx }))
      .filter(({ rule }) => {
        if (ruleTargetFilter === "direct" && rule.target !== "direct") return false;
        if (
          ruleTargetFilter !== "all" &&
          ruleTargetFilter !== "direct" &&
          routingRuleEgress(rule) !== ruleTargetFilter
        ) {
          return false;
        }
        if (!needle) return true;
        const targetLabel =
          rule.target === "direct"
            ? "直连"
            : egressChoices.find((c) => c.id === routingRuleEgress(rule))?.label ??
              routingRuleEgress(rule) ??
              "";
        return (
          rule.value.toLowerCase().includes(needle) ||
          formatRuleKind(rule.kind).toLowerCase().includes(needle) ||
          targetLabel.toLowerCase().includes(needle)
        );
      });
  }, [draftRules, ruleSearch, ruleTargetFilter, egressChoices]);

  const configExample = JSON.stringify(
    {
      enabled: true,
      origin: window.location.origin,
      site_id: site.id,
      token: "<请填入 43 位一次性设备 Token>",
      sections: Object.fromEntries(
        (site.grants.length ? site.grants : ["provider-a"]).map((id) => [
          id,
          id.replace(/-/g, "_"),
        ]),
      ),
    },
    null,
    2,
  );

  const adopting = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "adopt_local_subscriptions",
  );
  const refreshing = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "refresh_subscriptions",
  );
  const selecting = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "run_selection",
  );
  const checkingUpdate = (site.pending_commands ?? []).some(
    (cmd) => cmd.kind === "check_software_update",
  );
  const applyingUpdate =
    latest?.upgrade_state === "running" ||
    (site.pending_commands ?? []).some(
      (cmd) => cmd.kind === "apply_software_update",
    );
  const softwareUpdateAvailable = hasSoftwareUpdate(
    latest?.software_version,
    latest?.available_software_version,
  );

  return (
    <div className={dirtyCount > 0 ? "page-stack has-apply-bar" : "page-stack"}>
      <div className="page-header">
        <div className="detail-title-wrap">
          <div className="detail-title-row">
            <span className={`status-dot is-${health}`} aria-hidden="true" />
            <h1>{site.name}</h1>
            {shouldShowSiteId(site, sites) && (
              <code className="mono-pill">{site.id}</code>
            )}
            {latest?.software_version && (
              <code className="mono-pill">
                v{latest.software_version.replace(/^v/, "")}
              </code>
            )}
            <span className={`status-pill is-${health}`}>{siteHealthLabel(health)}</span>
            {latest?.upgrade_state === "running" && (
              <span className="poll-pill is-burst">固件/软件升级中</span>
            )}
            {(site.pending_commands?.length ?? 0) > 0 && (
              <span className="poll-pill is-burst tabular">
                {site.pending_commands?.length} 条指令执行中
              </span>
            )}
          </div>
          <p className="muted">
            {formatMode(latest?.mode)} ·{" "}
            {latest?.managed_subscriptions_mode === "cloud" ? "云端统一托管" : "本地订阅"}
            {health !== "online" ? ` · ${reasons.join(" · ")}` : ""}
          </p>
        </div>
        <div className="header-actions">
          {softwareUpdateAvailable && latest?.available_software_version && (
            <button
              type="button"
              className="btn primary"
              disabled={busy || applyingUpdate}
              onClick={() =>
                void onDispatchAction(site.id, "apply_software_update", {
                  component: "netfleet",
                  version: latest.available_software_version,
                })
              }
            >
              <IconRefresh spinning={applyingUpdate} />
              <span>
                {applyingUpdate
                  ? "升级中…"
                  : `升级到 v${latest.available_software_version.replace(/^v/, "")}`}
              </span>
            </button>
          )}
          <button
            type="button"
            className="btn secondary"
            disabled={busy || checkingUpdate}
            onClick={() => void onDispatchAction(site.id, "check_software_update")}
          >
            <IconRefresh spinning={checkingUpdate} />
            <span>{checkingUpdate ? "检查中…" : "检查更新"}</span>
          </button>
          <button
            type="button"
            className="btn secondary"
            disabled={busy || selecting}
            onClick={() => void onDispatchAction(site.id, "run_selection")}
          >
            <IconRefresh spinning={selecting} />
            <span>{selecting ? "选优中…" : "立即重新选优"}</span>
          </button>
          <button
            type="button"
            className="btn secondary"
            disabled={busy || refreshing}
            onClick={() => void onDispatchAction(site.id, "refresh_subscriptions")}
          >
            <IconRefresh spinning={refreshing} />
            <span>{refreshing ? "刷新中…" : "立即刷新订阅"}</span>
          </button>
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={() => onRenameSite(site)}
          >
            <IconEdit />
            <span>重命名</span>
          </button>
          <button
            type="button"
            className="btn danger-outline"
            disabled={busy}
            onClick={() => onDeleteSite(site)}
          >
            <IconTrash />
            <span>删除站点</span>
          </button>
        </div>
      </div>

      {hasUnadoptedLocalSubscriptions(site) && (
        <section className="adoption-banner" aria-label="本机订阅导入提示">
          <div className="adoption-copy">
            <strong>
              检测到本机有 {latest?.local_subscriptions?.length ?? 0} 个未统一托管的本地订阅
            </strong>
            <p className="muted">
              {(latest?.local_subscriptions ?? [])
                .map((s) => s.display_name || (s.alias ? `${s.name} · ${s.alias}` : s.name))
                .join("、")}
              {" · 点击一键导入将加密同步进您的云端订阅池并完成主备接管。"}
            </p>
          </div>
          <button
            type="button"
            className="btn primary"
            disabled={busy || adopting}
            onClick={() =>
              void onDispatchAction(site.id, "adopt_local_subscriptions")
            }
          >
            <IconRefresh spinning={adopting} />
            <span>{adopting ? "导入中…" : "一键导入到云端"}</span>
          </button>
        </section>
      )}

      {fleetPolicy && (
        <div className="callout is-info" role="note">
          <span>
            出口分组开关、业务探针矩阵、Tailscale/QUIC 能力与分流规则由「统一策略」集中管控（当前目标 v{fleetPolicy.revision}，本机 {isPolicySynced(site, fleetPolicy) ? "已同步" : `待同步 v${latest?.applied_policy_revision ?? 0}`}）；本页保留单站机场主备与临时锁区。
          </span>
          <button type="button" className="btn secondary btn-sm" onClick={onOpenPolicy}>
            前往统一策略
          </button>
        </div>
      )}

      {configError && (
        <div className="callout is-danger" role="alert">
          <span>{configError}</span>
          <button
            type="button"
            className="btn-inline-link"
            onClick={() => setConfigError("")}
          >
            关闭
          </button>
        </div>
      )}

      <section className="kpi-strip is-compact" aria-label="站点实时运行指标">
        <div className="kpi-cell">
          <span className="kpi-label">最后心跳</span>
          <strong className="kpi-value-sm tabular">
            {formatRelativeTime(site.snapshot?.last_seen_at)}
          </strong>
          <span className="kpi-sub muted mono-xs">
            模式：{formatMode(latest?.mode)}
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">配置同步</span>
          <strong className="kpi-value-sm">
            {synced ? "已同步" : "待同步"}
          </strong>
          <span className="kpi-sub muted tabular">
            订阅 v{latest?.applied_revision ?? 0} · 策略 #{site.config_revision ?? 0}
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">实时速率</span>
          <strong className="kpi-value-sm tabular">
            ↓ {formatBps(latest?.traffic.download_bps)}
          </strong>
          <span className="kpi-sub muted tabular">
            ↑ {formatBps(latest?.traffic.upload_bps)} 上行
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">累计流量</span>
          <strong className="kpi-value-sm tabular">
            ↓ {formatBytes(latest?.traffic.download_bytes)}
          </strong>
          <span className="kpi-sub muted tabular">
            ↑ {formatBytes(latest?.traffic.upload_bytes)}
            {latest?.event ? ` · ${formatEvent(latest.event)}` : ""}
          </span>
        </div>
      </section>

      <section className="panel">
        <div className="tabs-header" role="tablist" aria-label="站点控制台分类">
          {tabs.map((item, idx) => {
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                ref={(el) => {
                  tabRefs.current[idx] = el;
                }}
                id={`tab-${item.id}`}
                type="button"
                role="tab"
                aria-selected={active}
                aria-controls={`panel-${item.id}`}
                tabIndex={active ? 0 : -1}
                className={active ? "tab-btn is-active" : "tab-btn"}
                onClick={() => setTab(item.id)}
                onKeyDown={(event) => handleTabKeyDown(event, idx)}
              >
                <span>{item.label}</span>
                {item.count !== undefined && (
                  <span className="count-badge tabular">{item.count}</span>
                )}
              </button>
            );
          })}
        </div>

        <div
          id="panel-exits"
          role="tabpanel"
          aria-labelledby="tab-exits"
          hidden={tab !== "exits"}
          className="tab-panel"
        >
          {tab === "exits" && (
            <div className="detail-stack">
              <div className="direct-trunk-group" role="region" aria-label="固定直连主干与下属业务卡片">
                <div className="direct-trunk-strip">
                  <div className="direct-trunk-left">
                    <strong>固定直连</strong>
                    <span className="trunk-pill-badge is-neutral">底座 1 · 不经代理</span>
                  </div>
                  <div className="trunk-tag-list">
                    <span className="exit-chip" title="系统锁定护栏">国内域名 / IP</span>
                    <span className="exit-chip" title="系统锁定护栏">局域网私有网段</span>
                    <span className="exit-chip" title="系统锁定护栏">Tailscale 直连例外</span>
                    {directFoldedCards.map((card) => (
                      <button
                        key={card.id}
                        type="button"
                        disabled={busy}
                        className={
                          card.trunk_customized
                            ? "trunk-capsule-btn is-custom-trunk"
                            : "trunk-capsule-btn"
                        }
                        title={`点击临时切区（如美服/日服）或修改「${card.display_name || card.id}」归属底座`}
                        onClick={() => setQuickCard(card)}
                      >
                        <span>{card.display_name || card.id}</span>
                        <span className="muted mono-xs">▾</span>
                      </button>
                    ))}
                  </div>
                  <span className="status-pill is-online">正常直通</span>
                </div>

                {directActiveCards.length > 0 && (
                  <div className="direct-subcards-nested">
                    {directActiveCards.map((card) => {
                      const regionLabel = card.region_name || card.region_id
                        ? formatRegionName(card.region_name, card.region_id)
                        : card.manual_region_id
                          ? formatRegionName(undefined, card.manual_region_id)
                          : "自动选优";
                      const nodeLabel = sanitizeNodeName(card.node_name);
                      return (
                        <div
                          key={card.id}
                          className={
                            card.temporary
                              ? "direct-subcard-row is-temporary"
                              : "direct-subcard-row"
                          }
                        >
                          <div className="inline-actions">
                            <strong>↳ {card.display_name || card.id}</strong>
                            {card.temporary ? (
                              <span className="ttl-pill-badge">
                                ⏱ {formatRemainingTTL(card.remaining_seconds, card.expires_at)}
                              </span>
                            ) : (
                              <span className="trunk-pill-badge is-accent">常驻借道海外</span>
                            )}
                            <span className="muted">
                              当前出口：{regionLabel}
                              {nodeLabel ? ` · ${nodeLabel}` : ""}
                              {card.rtt_ms != null ? ` (${card.rtt_ms} ms)` : ""}
                            </span>
                          </div>
                          <div className="inline-actions">
                            <button
                              type="button"
                              className="btn secondary btn-sm"
                              disabled={busy}
                              onClick={() => setQuickCard(card)}
                            >
                              调整策略
                            </button>
                            <button
                              type="button"
                              className="btn primary btn-sm"
                              disabled={busy}
                              onClick={() =>
                                void onDispatchAction(site.id, "service_card_set", {
                                  id: card.id,
                                  activation: "follow_trunk",
                                  reconnect: true,
                                })
                              }
                            >
                              恢复直连
                            </button>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <div className="subpanel-title-row">
                      <h3 id="exits-table-heading">海外加速底座与独立选路业务卡片</h3>
                      <span className="count-badge tabular">
                        {heartbeatEnabledEgresses(latest).length}
                      </span>
                    </div>
                    <p className="muted">
                      海外加速为默认总兜底主干；点击任意跟随胶囊可 2 步完成临时切区（到期自动归位）或常驻独立选优。
                    </p>
                  </div>
                </div>
                {overseasFoldedCards.length > 0 && (
                  <div className="direct-trunk-strip" style={{ background: "var(--bg-subtle)" }}>
                    <span className="mono-xs muted">跟随海外加速（点击临时切区或剥离）：</span>
                    <div className="trunk-tag-list">
                      {overseasFoldedCards.map((card) => (
                        <button
                          key={card.id}
                          type="button"
                          disabled={busy}
                          className={
                            card.trunk_customized
                              ? "trunk-capsule-btn is-custom-trunk"
                              : "trunk-capsule-btn"
                          }
                          title={`点击调整「${card.display_name || card.id}」选路或临时强制直连`}
                          onClick={() => setQuickCard(card)}
                        >
                          <span>{card.display_name || card.id}</span>
                          <span className="muted mono-xs">▾</span>
                        </button>
                      ))}
                    </div>
                  </div>
                )}
                {overseasDirectOverrideCards.map((card) => (
                  <div key={card.id} className="direct-subcard-row is-temporary">
                    <div className="inline-actions">
                      <strong>↳ {card.display_name || card.id}</strong>
                      <span className="ttl-pill-badge">
                        ⏱ 临时强制直连 · {formatRemainingTTL(card.remaining_seconds, card.expires_at)}
                      </span>
                    </div>
                    <div className="inline-actions">
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        disabled={busy}
                        onClick={() => setQuickCard(card)}
                      >
                        调整策略
                      </button>
                      <button
                        type="button"
                        className="btn primary btn-sm"
                        disabled={busy}
                        onClick={() =>
                          void onDispatchAction(site.id, "service_card_set", {
                            id: card.id,
                            activation: "follow_trunk",
                            reconnect: true,
                          })
                        }
                      >
                        并回海外加速
                      </button>
                    </div>
                  </div>
                ))}
                {heartbeatEnabledEgresses(latest).length ? (
                  <div
                    tabIndex={0}
                    role="region"
                    aria-labelledby="exits-table-heading"
                    className="table-wrapper"
                  >
                    <table className="data-table is-compact">
                      <thead>
                        <tr>
                          <th scope="col">出口 / 业务卡片</th>
                          <th scope="col">选路方式</th>
                          <th scope="col">当前地区</th>
                          <th scope="col">承接机场</th>
                          <th scope="col">真实选中节点</th>
                          <th scope="col">实测延迟</th>
                          <th scope="col">分组资格</th>
                          <th scope="col" className="col-right">
                            目标切换
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {heartbeatEnabledEgresses(latest).map((cap) => {
                          const isTrunk = cap.id === "overseas";
                          const linkedCard = !isTrunk ? cardByEgressId.get(cap.id) : undefined;
                          const isTemp = Boolean(cap.temporary || linkedCard?.temporary);
                          const tier = rttTier(cap.rtt_ms);
                          const currentSel = draftExits[cap.id] ?? { mode: "automatic" };
                          const selectVal =
                            currentSel.mode === "region"
                              ? `region:${currentSel.region_id ?? ""}`
                              : currentSel.mode;
                          const regionOpts = egressAvailableRegions(cap, latest);
                          const usableRegions = regionOpts.filter(
                            (r) => r.available_count == null || r.available_count > 0,
                          );
                          const emptyRegions = regionOpts.filter(
                            (r) => r.available_count === 0,
                          );
                          const egQual = effectiveEgressQualification(cap, latest);
                          const rowClass = isTrunk
                            ? "egress-row-trunk"
                            : isTemp
                              ? "egress-row-temporary"
                              : undefined;
                          return (
                            <tr key={cap.id} className={rowClass}>
                              <th scope="row" className="sticky-col">
                                <button
                                  type="button"
                                  className="row-title-btn"
                                  onClick={() =>
                                    onInspect({
                                      kind: "exit",
                                      siteId: site.id,
                                      egressId: cap.id,
                                    })
                                  }
                                >
                                  <span className="row-title-text">
                                    {isTrunk ? cap.name || cap.id : `↳ ${cap.name || cap.id}`}
                                    {isTrunk && (
                                      <span className="trunk-pill-badge is-accent" style={{ marginLeft: "6px" }}>
                                        底座 2 · 默认总兜底
                                      </span>
                                    )}
                                    {isTemp && (
                                      <span className="ttl-pill-badge" style={{ marginLeft: "6px" }}>
                                        ⏱ {formatRemainingTTL(linkedCard?.remaining_seconds, linkedCard?.expires_at ?? cap.expires_at)}
                                      </span>
                                    )}
                                  </span>
                                  <span className="mono-xs muted">
                                    {isTrunk
                                      ? formatEgressDataPath(cap, latest)
                                      : linkedCard?.base_trunk === "direct"
                                        ? `直连底座借道海外 · ${formatEgressDataPath(cap, latest)}`
                                        : `独立选路子集 · ${formatEgressDataPath(cap, latest)}`}
                                  </span>
                                </button>
                              </th>
                              <td data-label="选路方式" className="nowrap-cell">
                                <span className="exit-chip">
                                  {formatUserMode(cap.user_mode)}
                                </span>
                              </td>
                              <td data-label="当前地区" className="nowrap-cell">
                                {cap.region_name || cap.region ? (
                                  formatRegionName(cap.region_name, cap.region)
                                ) : (
                                  <span className="muted">—</span>
                                )}
                              </td>
                              <td data-label="承接机场">
                                {cap.provider_name || cap.provider || (
                                  <span className="muted">—</span>
                                )}
                              </td>
                              <td data-label="真实选中节点">
                                <span className="node-name-cell">
                                  {sanitizeNodeName(cap.node_name || cap.node) || "—"}
                                </span>
                              </td>
                              <td data-label="实测延迟" className="nowrap-cell">
                                {cap.rtt_ms != null ? (
                                  <span className={`rtt-pill is-${tier} tabular`}>
                                    {cap.rtt_ms} ms
                                  </span>
                                ) : (
                                  <span
                                    className="muted rtt-na"
                                    title="当前暂无延迟采样"
                                  >
                                    —
                                  </span>
                                )}
                              </td>
                              <td data-label="分组资格" className="nowrap-cell">
                                <span className="exit-chip">
                                  {formatQualification(egQual?.state)}
                                </span>
                              </td>
                              <td data-label="目标切换" className="col-right">
                                <div className="inline-actions" style={{ justifyContent: "flex-end" }}>
                                  <select
                                    aria-label={`修改 ${cap.name || cap.id} 出口模式`}
                                    className="compact-select"
                                    value={selectVal}
                                    disabled={busy}
                                    onChange={(event) => {
                                      const raw = event.target.value;
                                      setDirtySections((prev) => ({
                                        ...prev,
                                        exits: true,
                                      }));
                                      if (raw === "automatic") {
                                        setDraftExits((prev) => ({
                                          ...prev,
                                          [cap.id]: { mode: raw },
                                        }));
                                      } else if (raw.startsWith("region:")) {
                                        setDraftExits((prev) => ({
                                          ...prev,
                                          [cap.id]: {
                                            mode: "region",
                                            region_id: raw.slice(7),
                                          },
                                        }));
                                      }
                                    }}
                                  >
                                    <option value="automatic">自动选优</option>
                                    {usableRegions.length > 0 && (
                                      <optgroup label="可用地区">
                                        {usableRegions.map((r) => (
                                          <option key={r.id} value={`region:${r.id}`}>
                                            指定地区：{formatRegionName(r.name, r.id)}
                                          </option>
                                        ))}
                                      </optgroup>
                                    )}
                                    {emptyRegions.length > 0 && (
                                      <optgroup label="暂无可用节点">
                                        {emptyRegions.map((r) => (
                                          <option
                                            key={r.id}
                                            value={`region:${r.id}`}
                                            disabled={selectVal !== `region:${r.id}`}
                                          >
                                            指定地区：{formatRegionName(r.name, r.id)}（无节点）
                                          </option>
                                        ))}
                                      </optgroup>
                                    )}
                                  </select>
                                  {linkedCard && (
                                    <button
                                      type="button"
                                      className="btn secondary btn-sm"
                                      disabled={busy}
                                      title="调整业务卡片激活方式或默认归属底座"
                                      onClick={() => setQuickCard(linkedCard)}
                                    >
                                      策略
                                    </button>
                                  )}
                                  {linkedCard && isTemp && (
                                    <button
                                      type="button"
                                      className="btn primary btn-sm"
                                      disabled={busy}
                                      onClick={() =>
                                        void onDispatchAction(site.id, "service_card_set", {
                                          id: linkedCard.id,
                                          activation: "follow_trunk",
                                          reconnect: true,
                                        })
                                      }
                                    >
                                      {linkedCard.base_trunk === "direct" ? "恢复直连" : "并回海外"}
                                    </button>
                                  )}
                                </div>
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                ) : (
                  <p className="muted-copy">最近一次心跳暂未上报启用的出口分组。</p>
                )}
                {siteServiceCards.length > 0 && (
                  <details className="inspector-section">
                    <summary className="fleet-collapsible-head">
                      <span>全部业务卡片归属底座与实际路由（{siteServiceCards.length} 项）</span>
                      <span className="mono-xs muted">点击展开对比</span>
                    </summary>
                    <div className="table-wrapper" style={{ marginTop: "10px" }}>
                      <table className="data-table is-compact">
                        <thead>
                          <tr>
                            <th scope="col">业务卡片</th>
                            <th scope="col">默认底座</th>
                            <th scope="col">激活状态</th>
                            <th scope="col">当前实际出口</th>
                            <th scope="col">资格状态</th>
                            <th scope="col" className="col-right">操作</th>
                          </tr>
                        </thead>
                        <tbody>
                          {siteServiceCards.map((card) => {
                            const egresses = heartbeatEgresses(latest);
                            const selectedId = card.selected_egress_id ?? card.egress_id;
                            const selectedEgress = selectedId
                              ? egresses.find((eg) => eg.id === selectedId)
                              : undefined;
                            const actualPath =
                              card.target_mode === "direct" || selectedId === "direct" || (card.activation === "follow_trunk" && card.base_trunk === "direct")
                                ? "固定直连"
                                : selectedEgress?.display_name || selectedId || "海外加速";
                            return (
                              <tr key={card.id}>
                                <th scope="row">
                                  {card.display_name || card.id}
                                  {card.is_custom && (
                                    <span className="trunk-pill-badge is-neutral" style={{ marginLeft: "6px" }}>自建</span>
                                  )}
                                </th>
                                <td>
                                  {card.base_trunk === "direct" ? "固定直连" : "海外加速"}
                                  {card.trunk_customized && <span className="cell-sub muted">已偏离出厂预设</span>}
                                </td>
                                <td>
                                  {card.activation === "temporary"
                                    ? `临时接管（${formatRemainingTTL(card.remaining_seconds, card.expires_at)}）`
                                    : card.activation === "permanent"
                                      ? "常驻独立选路"
                                      : "跟随默认底座"}
                                </td>
                                <td>
                                  {actualPath}
                                  {card.region_name && <span className="cell-sub muted">{formatRegionName(card.region_name, card.region_id)}</span>}
                                </td>
                                <td>
                                  {card.activation === "follow_trunk" || actualPath === "固定直连"
                                    ? "无需独立探针"
                                    : formatQualification(card.qualification?.state)}
                                </td>
                                <td className="col-right">
                                  <button
                                    type="button"
                                    className="btn secondary btn-sm"
                                    disabled={busy}
                                    onClick={() => setQuickCard(card)}
                                  >
                                    调整
                                  </button>
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  </details>
                )}
              </div>

              <div className="chart-grid">
                <div className="subpanel">
                  <div className="subpanel-head">
                    <h3>吞吐速率趋势</h3>
                    <span className="mono-xs muted">近 24 小时</span>
                  </div>
                  <ThroughputAreaChart points={trend} />
                </div>
                <div className="subpanel">
                  <div className="subpanel-head">
                    <h3>出口延迟与心跳连续性</h3>
                    <span className="mono-xs muted">实测 RTT</span>
                  </div>
                  <RttBarChart points={trend} />
                  <div className="pulse-footer">
                    <span className="mono-xs muted">心跳时间窗</span>
                    <PulseStrip points={trend} online={site.online} slots={40} />
                  </div>
                </div>
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <h3>机场订阅剩余流量</h3>
                  <span className="count-badge tabular">
                    {mergedQuotas.length}
                  </span>
                </div>
                {mergedQuotas.length ? (
                  <ul className="quota-list">
                    {mergedQuotas.map((quota) => {
                      const exhausted =
                        !quota.reported || quota.remaining_bytes === 0;
                      return (
                        <li
                          key={quota.provider}
                          className={
                            exhausted ? "quota-row is-exhausted" : "quota-row"
                          }
                        >
                          <div className="quota-row-top">
                            <strong>{quota.provider_name}</strong>
                            {!quota.reported ? (
                              <span className="mono-xs muted">
                                流量已用尽或暂未上报余量
                              </span>
                            ) : quota.remaining_bytes === 0 ? (
                              <span className="quota-badge-warn">流量已用尽</span>
                            ) : (
                              <span className="mono-xs tabular">
                                剩余 {formatBytes(quota.remaining_bytes)}
                                {quota.total_bytes != null
                                  ? ` / ${formatBytes(quota.total_bytes)}`
                                  : ""}
                              </span>
                            )}
                          </div>
                          {quota.reported &&
                          quota.remaining_bytes != null &&
                          quota.remaining_bytes > 0 &&
                          quota.total_bytes != null ? (
                            <QuotaProgressSvg
                              remaining={quota.remaining_bytes}
                              total={quota.total_bytes}
                            />
                          ) : quota.reported &&
                            quota.remaining_bytes != null &&
                            quota.remaining_bytes > 0 ? (
                            <span className="mono-xs muted">该订阅未返回总量</span>
                          ) : null}
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  <p className="muted-copy">该网关暂未上报机场剩余流量数据。</p>
                )}
              </div>
            </div>
          )}
        </div>

        <div
          id="panel-subscriptions"
          role="tabpanel"
          aria-labelledby="tab-subscriptions"
          hidden={tab !== "subscriptions"}
          className="tab-panel"
        >
          {tab === "subscriptions" && (
            <div className="detail-stack">
              <div className="subpanel-head">
                <div>
                  <h3>本站点订阅与主备分配</h3>
                  <p className="muted">
                    勾选要下发到本路由器的机场订阅并指定主备角色（至少保留 1 个主用），修改后点击底部「应用变更」生效。
                  </p>
                </div>
                <div className="header-actions nowrap-actions">
                  <button
                    type="button"
                    className="btn secondary"
                    disabled={busy || refreshing}
                    onClick={() =>
                      void onDispatchAction(site.id, "refresh_subscriptions")
                    }
                  >
                    <IconRefresh spinning={refreshing} />
                    <span>立即刷新订阅</span>
                  </button>
                  <button
                    type="button"
                    className="btn secondary"
                    onClick={onOpenSubscriptions}
                  >
                    管理订阅库
                  </button>
                </div>
              </div>

              {sources.length ? (
                <div className="table-wrapper" role="region" aria-label="站点订阅授权与主备列表">
                  <table className="data-table is-compact">
                    <thead>
                      <tr>
                        <th scope="col">启用</th>
                        <th scope="col">机场订阅</th>
                        <th scope="col">主备角色</th>
                        <th scope="col">月重置日</th>
                      </tr>
                    </thead>
                    <tbody>
                      {sources.map((source) => {
                        const checked = draftGrants.includes(source.id);
                        const role = draftRoles[source.id] ?? "primary";
                        return (
                          <tr key={source.id}>
                            <td data-label="启用">
                              <input
                                type="checkbox"
                                checked={checked}
                                aria-label={`向 ${site.name} 授权订阅 ${formatSourceDisplay(source)}`}
                                onChange={() => {
                                  setDirtySections((prev) => ({
                                    ...prev,
                                    grants: true,
                                  }));
                                  setDraftGrants((prev) =>
                                    prev.includes(source.id)
                                      ? prev.filter((id) => id !== source.id)
                                      : [...prev, source.id],
                                  );
                                }}
                              />
                            </td>
                            <th scope="row">
                              <button
                                type="button"
                                className="row-title-btn"
                                onClick={() =>
                                  onInspect({
                                    kind: "subscription",
                                    sourceId: source.id,
                                  })
                                }
                              >
                                <span className="row-title-text">
                                  {formatSourceDisplay(source)}
                                </span>
                              </button>
                            </th>
                            <td data-label="主备角色">
                              <select
                                className="compact-select"
                                aria-label={`${formatSourceDisplay(source)} 主备角色`}
                                value={role}
                                disabled={!checked}
                                onChange={(event) => {
                                  const nextRole =
                                    event.target.value === "reserve"
                                      ? "reserve"
                                      : "primary";
                                  setDirtySections((prev) => ({
                                    ...prev,
                                    roles: true,
                                  }));
                                  setDraftRoles((prev) => ({
                                    ...prev,
                                    [source.id]: nextRole,
                                  }));
                                }}
                              >
                                <option value="primary">主用机场</option>
                                <option value="reserve">备用机场</option>
                              </select>
                            </td>
                            <td data-label="月重置日" className="nowrap-cell">
                              <span className="mono-xs muted">
                                {source.quota_reset_day != null
                                  ? `每月 ${source.quota_reset_day} 日`
                                  : "未设置"}
                              </span>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              ) : (
                <div className="empty-state">
                  <h3>云端订阅池暂无加密订阅</h3>
                  <p className="muted">
                    如果本机路由器已有现有订阅，点击上方「一键导入到云端」即可直接同步导入；也可前往订阅库新增。
                  </p>
                  <button
                    type="button"
                    className="btn primary"
                    onClick={onOpenSubscriptions}
                  >
                    前往订阅库
                  </button>
                </div>
              )}
            </div>
          )}
        </div>

        <div
          id="panel-routing"
          role="tabpanel"
          aria-labelledby="tab-routing"
          hidden={tab !== "routing"}
          className="tab-panel"
        >
          {tab === "routing" && (
            <div className="detail-stack">
              <div className="subpanel-head">
                <div>
                  <div className="subpanel-title-row">
                    <h3>业务分流规则</h3>
                    <span className="count-badge tabular">{draftRules.length}</span>
                  </div>
                  <p className="muted">
                    将指定域名或 IP 网段固定路由至特定出口或直连，增删规则后点击底部「应用变更」统一下发。
                  </p>
                </div>
              </div>

              <div className="rule-add-bar">
                <select
                  aria-label="新规则匹配类型"
                  value={newRuleKind}
                  onChange={(event) =>
                    setNewRuleKind(
                      event.target.value === "ip_cidr"
                        ? "ip_cidr"
                        : "domain_suffix",
                    )
                  }
                >
                  <option value="domain_suffix">域名后缀</option>
                  <option value="ip_cidr">IP 网段</option>
                </select>
                <input
                  type="text"
                  aria-label="新规则匹配值"
                  value={newRuleValue}
                  onChange={(event) => setNewRuleValue(event.target.value)}
                  placeholder={
                    newRuleKind === "domain_suffix" ? "openai.com" : "10.0.0.0/8"
                  }
                />
                <select
                  aria-label="新规则目标出口"
                  value={newRuleTarget}
                  onChange={(event) => setNewRuleTarget(event.target.value)}
                >
                  {egressChoices.map((cap) => (
                    <option key={cap.id} value={cap.id}>
                      {cap.label}
                    </option>
                  ))}
                  <option value="direct">直连</option>
                </select>
                <button
                  type="button"
                  className="btn secondary"
                  onClick={addRoutingRule}
                >
                  <IconPlus />
                  <span>添加规则</span>
                </button>
              </div>

              {draftRules.length > 0 && (
                <div className="rule-filter-bar">
                  <div className="filter-pills" role="group" aria-label="按目标出口筛选规则">
                    <button
                      type="button"
                      className={ruleTargetFilter === "all" ? "pill-btn is-active" : "pill-btn"}
                      aria-pressed={ruleTargetFilter === "all"}
                      onClick={() => setRuleTargetFilter("all")}
                    >
                      全部 ({draftRules.length})
                    </button>
                    {egressChoices.map((cap) => {
                      const count = draftRules.filter((r) => routingRuleEgress(r) === cap.id).length;
                      return (
                        <button
                          key={cap.id}
                          type="button"
                          className={
                            ruleTargetFilter === cap.id ? "pill-btn is-active" : "pill-btn"
                          }
                          aria-pressed={ruleTargetFilter === cap.id}
                          onClick={() => setRuleTargetFilter(cap.id)}
                        >
                          {cap.label} ({count})
                        </button>
                      );
                    })}
                    <button
                      type="button"
                      className={
                        ruleTargetFilter === "direct" ? "pill-btn is-active" : "pill-btn"
                      }
                      aria-pressed={ruleTargetFilter === "direct"}
                      onClick={() => setRuleTargetFilter("direct")}
                    >
                      直连 ({draftRules.filter((r) => r.target === "direct").length})
                    </button>
                  </div>
                  <div className="search-input-wrap">
                    <IconSearch />
                    <label htmlFor="routing-filter-search" className="sr-only">
                      筛选分流规则
                    </label>
                    <input
                      id="routing-filter-search"
                      type="search"
                      value={ruleSearch}
                      onChange={(event) => setRuleSearch(event.target.value)}
                      placeholder="按域名、IP 或出口筛选规则…"
                    />
                  </div>
                </div>
              )}

              {draftRules.length === 0 ? (
                <div className="empty-state">
                  <p className="muted">
                    {policySummary
                      ? "当前未配置自定义分流规则，所有流量均按基础策略与默认出口分配。"
                      : "等待站点同步当前规则后将自动显示，也可直接在上方添加规则下发。"}
                  </p>
                </div>
              ) : filteredRules.length === 0 ? (
                <div className="empty-state">
                  <p className="muted">没有符合当前筛选条件的分流规则。</p>
                  <button
                    type="button"
                    className="btn secondary"
                    onClick={() => {
                      setRuleSearch("");
                      setRuleTargetFilter("all");
                    }}
                  >
                    重置筛选
                  </button>
                </div>
              ) : (
                <div className="table-wrapper" role="region" aria-label="分流规则列表">
                  <table className="data-table is-compact">
                    <thead>
                      <tr>
                        <th scope="col">类型</th>
                        <th scope="col">匹配内容</th>
                        <th scope="col">目标出口</th>
                        <th scope="col" className="col-right">
                          操作
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredRules.map(({ rule, origIdx }) => {
                        const targetLabel =
                          rule.target === "direct"
                            ? "直连"
                            : egressChoices.find(
                                (c) => c.id === routingRuleEgress(rule),
                              )?.label ?? routingRuleEgress(rule) ?? "—";
                        return (
                          <tr key={`${rule.kind}-${rule.value}-${origIdx}`}>
                            <td data-label="类型" className="nowrap-cell">
                              <span className="exit-chip">
                                {formatRuleKind(rule.kind)}
                              </span>
                            </td>
                            <td data-label="匹配内容">
                              <code>{rule.value}</code>
                            </td>
                            <td data-label="目标出口" className="nowrap-cell">
                              <span className="exit-chip">{targetLabel}</span>
                            </td>
                            <td data-label="操作" className="col-right">
                              <button
                                type="button"
                                className="btn danger-outline btn-sm"
                                onClick={() => {
                                  setDirtySections((prev) => ({
                                    ...prev,
                                    rules: true,
                                  }));
                                  setDraftRules((prev) =>
                                    prev.filter((_, i) => i !== origIdx),
                                  );
                                }}
                              >
                                <IconTrash />
                                <span>删除</span>
                              </button>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          )}
        </div>

        <div
          id="panel-settings"
          role="tabpanel"
          aria-labelledby="tab-settings"
          hidden={tab !== "settings"}
          className="tab-panel"
        >
          {tab === "settings" && (
            <div className="detail-stack">
              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <h3>网络运行模式（防失联护栏保护）</h3>
                    <p className="muted">
                      切换至原生 Mihomo 或 OpenWrt 直通时，设备会启用独立保活通道并在 15 秒内校验云端连通性，若失联则自动回滚原模式。切换后请点击底部「应用变更」确认下发。
                    </p>
                  </div>
                </div>
                <div className="segmented-group" role="group" aria-label="选择运行模式">
                  {(
                    [
                      ["netfleet", "NetFleet 智能托管"],
                      ["mihomo", "原生 Mihomo"],
                      ["openwrt", "OpenWrt 直通"],
                    ] as const
                  ).map(([val, label]) => (
                    <button
                      key={val}
                      type="button"
                      className={draftMode === val ? "seg-btn is-active" : "seg-btn"}
                      aria-pressed={draftMode === val}
                      onClick={() => {
                        setDirtySections((prev) => ({ ...prev, mode: true }));
                        setDraftMode(val);
                      }}
                    >
                      {label}
                    </button>
                  ))}
                </div>
                {draftMode !== "netfleet" && (
                  <label className="offline-guard-check">
                    <input
                      type="checkbox"
                      checked={allowOfflineDisconnect}
                      onChange={(event) =>
                        setAllowOfflineDisconnect(event.target.checked)
                      }
                    />
                    <span>
                      允许切换后离线（仅当确认无代理时云端仍不可达、且需要强制断开托管时勾选）
                    </span>
                  </label>
                )}
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <h3>自动化调度参数</h3>
                    <p className="muted">
                      管理自动测速选优与订阅自动更新的开关与调度周期，修改后点击底部「应用变更」下发。
                    </p>
                  </div>
                </div>
                <div className="form-grid-2">
                  <label className="check-field">
                    <input
                      type="checkbox"
                      checked={draftAutomation.enabled}
                      onChange={(event) => {
                        setDirtySections((prev) => ({
                          ...prev,
                          automation: true,
                        }));
                        setDraftAutomation((prev) => ({
                          ...prev,
                          enabled: event.target.checked,
                        }));
                      }}
                    />
                    <span>启用后台自动选优调度</span>
                  </label>
                  <label className="check-field">
                    <input
                      type="checkbox"
                      checked={draftAutomation.subscription_refresh_enabled}
                      onChange={(event) => {
                        setDirtySections((prev) => ({
                          ...prev,
                          automation: true,
                        }));
                        setDraftAutomation((prev) => ({
                          ...prev,
                          subscription_refresh_enabled: event.target.checked,
                        }));
                      }}
                    />
                    <span>启用定时自动更新订阅</span>
                  </label>
                  <div className="field-group">
                    <label htmlFor="auto-sel-interval">
                      自动选优周期 · 当前：
                      {formatDurationSeconds(draftAutomation.selection_interval_seconds)}
                    </label>
                    <input
                      id="auto-sel-interval"
                      type="number"
                      min={300}
                      max={86400}
                      value={draftAutomation.selection_interval_seconds}
                      onChange={(event) => {
                        setDirtySections((prev) => ({
                          ...prev,
                          automation: true,
                        }));
                        setDraftAutomation((prev) => ({
                          ...prev,
                          selection_interval_seconds:
                            Number(event.target.value) || 300,
                        }));
                      }}
                    />
                    <div className="preset-pills" role="group" aria-label="选优周期预设">
                      {(
                        [
                          [900, "15 分钟"],
                          [1800, "30 分钟"],
                          [3600, "1 小时"],
                        ] as const
                      ).map(([secs, label]) => (
                        <button
                          key={secs}
                          type="button"
                          className={
                            draftAutomation.selection_interval_seconds === secs
                              ? "preset-pill is-active"
                              : "preset-pill"
                          }
                          onClick={() => {
                            setDirtySections((prev) => ({
                              ...prev,
                              automation: true,
                            }));
                            setDraftAutomation((prev) => ({
                              ...prev,
                              selection_interval_seconds: secs,
                            }));
                          }}
                        >
                          {label}
                        </button>
                      ))}
                    </div>
                  </div>
                  <div className="field-group">
                    <label htmlFor="auto-sub-interval">
                      订阅刷新周期 · 当前：
                      {formatDurationSeconds(
                        draftAutomation.subscription_refresh_interval_seconds,
                      )}
                    </label>
                    <input
                      id="auto-sub-interval"
                      type="number"
                      min={3600}
                      max={604800}
                      value={draftAutomation.subscription_refresh_interval_seconds}
                      onChange={(event) => {
                        setDirtySections((prev) => ({
                          ...prev,
                          automation: true,
                        }));
                        setDraftAutomation((prev) => ({
                          ...prev,
                          subscription_refresh_interval_seconds:
                            Number(event.target.value) || 3600,
                        }));
                      }}
                    />
                    <div className="preset-pills" role="group" aria-label="刷新周期预设">
                      {(
                        [
                          [21600, "6 小时"],
                          [43200, "12 小时"],
                          [86400, "24 小时"],
                        ] as const
                      ).map(([secs, label]) => (
                        <button
                          key={secs}
                          type="button"
                          className={
                            draftAutomation.subscription_refresh_interval_seconds === secs
                              ? "preset-pill is-active"
                              : "preset-pill"
                          }
                          onClick={() => {
                            setDirtySections((prev) => ({
                              ...prev,
                              automation: true,
                            }));
                            setDraftAutomation((prev) => ({
                              ...prev,
                              subscription_refresh_interval_seconds: secs,
                            }));
                          }}
                        >
                          {label}
                        </button>
                      ))}
                    </div>
                  </div>
                </div>
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <h3>远程指令队列与执行回执</h3>
                  <span className="mono-xs muted tabular">
                    待执行 {site.pending_commands?.length ?? 0} · 历史{" "}
                    {site.command_receipts?.length ?? 0}
                  </span>
                </div>
                {(site.pending_commands?.length ?? 0) > 0 && (
                  <ul className="receipt-list">
                    {(site.pending_commands ?? []).map((cmd) => (
                      <li key={cmd.id} className="receipt-row is-pending">
                        <span className="status-dot is-warn" aria-hidden="true" />
                        <strong>{formatCommandKind(cmd.kind)}</strong>
                        <span className="muted mono-xs">
                          队列中（配置 #{cmd.config_revision}）
                        </span>
                        <span className="mono-xs muted">
                          {formatReceiptTime(cmd.created_at)}
                        </span>
                      </li>
                    ))}
                  </ul>
                )}
                {site.command_receipts?.length ? (
                  <ul className="receipt-list">
                    {site.command_receipts.slice(0, 12).map((receipt) => (
                      <li key={receipt.id} className="receipt-row">
                        <span
                          className={
                            receipt.ok
                              ? "status-dot is-online"
                              : "status-dot is-offline"
                          }
                          aria-hidden="true"
                        />
                        <strong>{formatCommandKind(receipt.kind)}</strong>
                        <span
                          className={
                            receipt.ok
                              ? "receipt-ok mono-xs"
                              : "receipt-err mono-xs"
                          }
                        >
                          {receipt.ok ? "执行成功" : `失败 · ${receipt.error || "unknown"}`}
                        </span>
                        <span className="mono-xs muted">
                          {formatReceiptTime(receipt.finished_at)}
                        </span>
                      </li>
                    ))}
                  </ul>
                ) : (
                  <p className="muted-copy">暂无远程指令执行记录。</p>
                )}
              </div>
            </div>
          )}
        </div>

        <div
          id="panel-pairing"
          role="tabpanel"
          aria-labelledby="tab-pairing"
          hidden={tab !== "pairing"}
          className="tab-panel"
        >
          {tab === "pairing" && (
            <div className="detail-stack">
              <div className="subpanel-head">
                <div>
                  <h3>设备认证与自动配对状态</h3>
                  <p className="muted">
                    推荐在路由器端「云端」页面直接使用 OPL Gateway 账号自动配对；凭据经单向摘要加密验证，轮转后旧凭据立即失效。
                  </p>
                  <p className="muted mono-xs">
                    站点标识：<code>{site.id}</code>
                    {site.device_id ? (
                      <>
                        {" "}
                        · 设备标识：<code>{site.device_id}</code>
                      </>
                    ) : null}
                  </p>
                </div>
                <div className="header-actions">
                  <button
                    type="button"
                    className="btn primary"
                    disabled={busy}
                    onClick={() => onRotateToken(site)}
                  >
                    <IconKey />
                    <span>
                      {site.token_active ? "轮转设备凭据" : "签发设备凭据"}
                    </span>
                  </button>
                  {site.token_active && (
                    <button
                      type="button"
                      className="btn danger-outline"
                      disabled={busy}
                      onClick={() => onRevokeToken(site)}
                    >
                      吊销凭据
                    </button>
                  )}
                </div>
              </div>

              <details className="advanced-box">
                <summary>
                  高级选项：查看路由器手工接入配置示例
                </summary>
                <div className="advanced-body">
                  <div className="terminal-panel">
                    <div className="terminal-bar">
                      <span className="mono-xs">
                        目标设备配置文件：/etc/opl-netfleet/site-sync/config.json（权限 0600）
                      </span>
                      <span className="mono-xs">
                        {site.token_active ? "凭据已生效" : "尚未签发"}
                      </span>
                    </div>
                    <pre className="terminal-code">
                      <code>{configExample}</code>
                    </pre>
                  </div>
                </div>
              </details>

              <div className="callout is-info">
                <span>
                  <strong>断网自动保护：</strong>{" "}
                  当云端暂不可达、服务异常或下发订阅未通过本机校验时，路由器会自动保留既有可用订阅与代理运行配置，绝不中断局域网网络。
                </span>
              </div>
            </div>
          )}
        </div>
      </section>

      {dirtyCount > 0 && (
        <div className="apply-bar" role="region" aria-label="未保存配置变更栏">
          <div className="apply-bar-copy">
            <strong>{dirtyCount} 项待应用配置变更</strong>
            <span className="muted">
              已修改：{dirtyLabels.join("、")} · 点击应用变更将通知路由器立即同步。
            </span>
          </div>
          <div className="header-actions">
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={discardChanges}
            >
              放弃修改
            </button>
            <button
              type="button"
              className="btn primary"
              disabled={busy}
              onClick={() => void applyAllChanges()}
            >
              <IconCheck />
              <span>{busy ? "应用中…" : "应用变更"}</span>
            </button>
          </div>
        </div>
      )}

      {quickCard && (
        <CloudServiceCardModal
          card={quickCard}
          regions={availableRegions}
          busy={busy}
          onClose={() => setQuickCard(null)}
          onSubmit={async (payload) => {
            const ok = await onDispatchAction(site.id, "service_card_set", payload);
            if (ok) setQuickCard(null);
          }}
        />
      )}
    </div>
  );
}

const TTL_PRESETS: { seconds: number; label: string }[] = [
  { seconds: 1800, label: "30 分钟" },
  { seconds: 7200, label: "2 小时" },
  { seconds: 28800, label: "8 小时" },
  { seconds: 86400, label: "24 小时" },
];

function CloudServiceCardModal({
  card,
  regions,
  busy,
  onClose,
  onSubmit,
}: {
  card: HeartbeatServiceCard;
  regions: { id: string; name: string; available_count?: number }[];
  busy: boolean;
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const [baseTrunk, setBaseTrunk] = useState<"direct" | "overseas">(card.base_trunk);
  const [activation, setActivation] = useState<"follow_trunk" | "temporary" | "permanent">(
    card.activation === "follow_trunk" ? "temporary" : card.activation,
  );
  const [ttlSeconds, setTtlSeconds] = useState(7200);
  const [targetChoice, setTargetChoice] = useState<string>(() => {
    if (card.target_mode === "direct") return "direct";
    if (card.target_mode === "region" && (card.manual_region_id || card.region_id)) {
      return `region:${card.manual_region_id || card.region_id}`;
    }
    return "auto";
  });

  useEffect(() => {
    const el = dialogRef.current;
    if (el && !el.open) el.showModal();
  }, []);

  const usableRegions = useMemo(
    () => regions.filter((r) => r.available_count == null || r.available_count > 0),
    [regions],
  );

  async function handleConfirm(event: FormEvent) {
    event.preventDefault();
    const payload: Record<string, unknown> = {
      id: card.id,
      activation,
      reconnect: true,
    };
    if (baseTrunk !== card.base_trunk) {
      payload.base_trunk = baseTrunk;
    }
    if (activation !== "follow_trunk") {
      if (activation === "temporary") {
        payload.ttl_seconds = ttlSeconds;
      }
      if (targetChoice === "direct") {
        payload.target_mode = "direct";
      } else if (targetChoice.startsWith("region:")) {
        payload.target_mode = "region";
        payload.region = targetChoice.slice(7);
      } else {
        payload.target_mode = "auto";
      }
    }
    await onSubmit(payload);
  }

  return (
    <dialog
      ref={dialogRef}
      className="modal"
      onClose={onClose}
      onClick={(e) => {
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div className="modal-head">
        <div>
          <h2>业务卡片策略 · {card.display_name || card.id}</h2>
          <span className="mono-xs muted">
            出厂预设底座：{card.preset_trunk === "direct" ? "固定直连" : "海外加速"} · 切换后自动清理已有旧连接
          </span>
        </div>
        <button type="button" className="icon-btn" aria-label="关闭" onClick={onClose}>
          <IconClose />
        </button>
      </div>
      <form className="modal-body" onSubmit={(e) => void handleConfirm(e)}>
        <div className="field-group">
          <label>1. 默认归属底座（不激活独立选路时的日常去向）</label>
          <div className="segmented-group" role="group" aria-label="默认归属底座">
            <button
              type="button"
              className={baseTrunk === "direct" ? "seg-btn is-active" : "seg-btn"}
              onClick={() => setBaseTrunk("direct")}
            >
              固定直连
            </button>
            <button
              type="button"
              className={baseTrunk === "overseas" ? "seg-btn is-active" : "seg-btn"}
              onClick={() => setBaseTrunk("overseas")}
            >
              海外加速
            </button>
          </div>
        </div>

        <div className="field-group">
          <label>2. 本站点当前激活模式</label>
          <div className="cloud-quick-choice-grid" role="radiogroup" aria-label="激活模式">
            <button
              type="button"
              className={activation === "follow_trunk" ? "cloud-quick-choice is-active" : "cloud-quick-choice"}
              onClick={() => setActivation("follow_trunk")}
            >
              <strong>跟随默认底座</strong>
              <span className="mono-xs muted">
                日常走{baseTrunk === "direct" ? "固定直连" : "海外加速"}，探针休眠
              </span>
            </button>
            <button
              type="button"
              className={activation === "temporary" ? "cloud-quick-choice is-active" : "cloud-quick-choice"}
              onClick={() => setActivation("temporary")}
            >
              <strong>临时接管 (TTL)</strong>
              <span className="mono-xs muted">到期自动恢复到底座，无需手动关</span>
            </button>
            <button
              type="button"
              className={activation === "permanent" ? "cloud-quick-choice is-active" : "cloud-quick-choice"}
              onClick={() => {
                setActivation("permanent");
                if (targetChoice === "direct") setTargetChoice("auto");
              }}
            >
              <strong>常驻独立选路</strong>
              <span className="mono-xs muted">保留独立策略组与专属探针</span>
            </button>
          </div>
        </div>

        {activation === "temporary" && (
          <div className="field-group">
            <label>临时有效时长（到期后 15 秒内自动归位并重连）</label>
            <div className="preset-pills" role="group" aria-label="临时有效时长">
              {TTL_PRESETS.map((item) => (
                <button
                  key={item.seconds}
                  type="button"
                  className={ttlSeconds === item.seconds ? "preset-pill is-active" : "preset-pill"}
                  onClick={() => setTtlSeconds(item.seconds)}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>
        )}

        {activation !== "follow_trunk" && (
          <div className="field-group">
            <label htmlFor="cloud-card-target">目标出口 / 国家地区</label>
            <select
              id="cloud-card-target"
              className="compact-select"
              value={targetChoice}
              onChange={(e) => setTargetChoice(e.target.value)}
            >
              <option value="auto">海外自动选优（按资格与最低延迟）</option>
              {usableRegions.map((reg) => (
                <option key={reg.id} value={`region:${reg.id}`}>
                  指定地区：{formatRegionName(reg.name, reg.id)}
                </option>
              ))}
              {activation === "temporary" && baseTrunk === "overseas" && (
                <option value="direct">临时强制直连（不经代理）</option>
              )}
            </select>
          </div>
        )}

        <div className="modal-actions">
          {!card.is_custom && (card.trunk_customized || card.activation !== "follow_trunk") && (
            <button
              type="button"
              className="btn secondary"
              style={{ marginRight: "auto" }}
              disabled={busy}
              onClick={() =>
                void onSubmit({
                  id: card.id,
                  reset_preset: true,
                  reconnect: true,
                })
              }
            >
              恢复出厂预设
            </button>
          )}
          <button type="button" className="btn secondary" disabled={busy} onClick={onClose}>
            取消
          </button>
          <button type="submit" className="btn primary" disabled={busy}>
            {busy ? "下发中…" : "立即下发"}
          </button>
        </div>
      </form>
    </dialog>
  );
}

function toggleRegionFilter(list: string[] | undefined, regionId: string): string[] {
  const cur = new Set(list ?? []);
  if (cur.has(regionId)) cur.delete(regionId);
  else cur.add(regionId);
  return [...cur];
}

function normalizeFleetPolicyForCompare(input: FleetPolicyInput): string {
  const cleanOverrides: Record<string, FleetServiceOverride> = {};
  for (const key of Object.keys(input.service_overrides ?? {}).sort()) {
    const ov = input.service_overrides?.[key];
    if (
      ov &&
      (ov.base_trunk ||
        ov.egress ||
        ov.target ||
        ov.direct_mode ||
        (ov.extra_rules && ov.extra_rules.length > 0))
    ) {
      cleanOverrides[key] = ov;
    }
  }
  return JSON.stringify({
    egresses: input.egresses,
    service_overrides: cleanOverrides,
    custom_services: input.custom_services ?? [],
    service_probes: input.service_probes,
    safety: {
      ...input.safety,
      direct_cdn_opt: input.safety.direct_cdn_opt ?? true,
      rule_bundle_pin: input.safety.rule_bundle_pin ?? null,
    },
    routing_rules: input.routing_rules,
    automation: input.automation,
  });
}

type CardFilterTab = "all" | "direct" | "overseas" | "independent" | "custom";

function parseQuickRulesText(raw: string): CustomServiceRule[] {
  const items = raw
    .split(/[\r\n,，;；]+/)
    .map((s) => s.trim())
    .filter(Boolean);
  const out: CustomServiceRule[] = [];
  const seen = new Set<string>();
  for (const token of items) {
    const kind: "domain_suffix" | "ip_cidr" = token.includes("/") ? "ip_cidr" : "domain_suffix";
    const cleaned = kind === "domain_suffix" ? token.replace(/^\.+/, "").toLowerCase() : token;
    const key = `${kind}:${cleaned}`;
    if (cleaned && !/\s/.test(cleaned) && !seen.has(key)) {
      seen.add(key);
      out.push({ kind, value: cleaned });
    }
  }
  return out;
}

export function FleetPolicyView({
  policy,
  sites,
  busy,
  onSavePolicy,
  onOpenSite,
}: {
  policy: FleetPolicy | null;
  sites: Site[];
  busy: boolean;
  onSavePolicy: (input: FleetPolicyInput) => Promise<boolean>;
  onOpenSite: (siteId: string) => void;
}) {
  const serverComparable = useMemo(
    () => (policy ? normalizeFleetPolicyForCompare(policy) : ""),
    [policy],
  );

  const initialInput = useMemo<FleetPolicyInput>(() => {
    if (policy) {
      return {
        egresses: structuredClone(policy.egresses),
        service_overrides: structuredClone(policy.service_overrides ?? {}),
        custom_services: structuredClone(policy.custom_services ?? []),
        service_probes: structuredClone(policy.service_probes),
        safety: {
          ...policy.safety,
          direct_cdn_opt: policy.safety.direct_cdn_opt ?? true,
          rule_bundle_pin: policy.safety.rule_bundle_pin ?? null,
        },
        routing_rules: policy.routing_rules.map((r) => ({ ...r })),
        automation: { ...policy.automation },
      };
    }
    const onlineSite = sites.find((s) => s.online && s.snapshot?.latest.policy_summary);
    return onlineSite ? importFleetPolicyFromSite(onlineSite) : createRecommendedFleetPolicy();
  }, [policy, sites]);

  const [draft, setDraft] = useState<FleetPolicyInput>(initialInput);
  const [dirty, setDirty] = useState(false);
  const [cardFilter, setCardFilter] = useState<CardFilterTab>("all");
  const [cardSearch, setCardSearch] = useState("");
  const [newCardOpen, setNewCardOpen] = useState(false);
  const [newCardId, setNewCardId] = useState("");
  const [newCardName, setNewCardName] = useState("");
  const [newCardTrunk, setNewCardTrunk] = useState<"direct" | "overseas">("overseas");
  const [newCardIndependent, setNewCardIndependent] = useState(false);
  const [newCardRulesText, setNewCardRulesText] = useState("");
  const [extraRuleInputs, setExtraRuleInputs] = useState<Record<string, string>>({});

  const [ruleSearch, setRuleSearch] = useState("");
  const [newRuleKind, setNewRuleKind] = useState<"domain_suffix" | "ip_cidr">("domain_suffix");
  const [newRuleVal, setNewRuleVal] = useState("");
  const [newRuleTarget, setNewRuleTarget] = useState("overseas");
  const [newProbeId, setNewProbeId] = useState("");
  const [newProbeLabel, setNewProbeLabel] = useState("");
  const [newProbeService, setNewProbeService] = useState("overseas-default");
  const [newProbeKind, setNewProbeKind] = useState<"http" | "tls" | "ssh">("http");
  const [newProbeMode, setNewProbeMode] = useState<"required" | "advisory">("advisory");
  const [newProbeUrl, setNewProbeUrl] = useState("");
  const [newProbeHost, setNewProbeHost] = useState("");
  const [newProbePort, setNewProbePort] = useState("443");
  const [newProbeStatus, setNewProbeStatus] = useState("200");
  const [newProbeBody, setNewProbeBody] = useState("");
  const [formError, setFormError] = useState("");

  useEffect(() => {
    if (!dirty) {
      setDraft(initialInput);
    }
  }, [initialInput, dirty]);

  const hasChanges = useMemo(() => {
    if (!policy) return true;
    return normalizeFleetPolicyForCompare(draft) !== serverComparable;
  }, [draft, policy, serverComparable]);

  function updateDraft(updater: (prev: FleetPolicyInput) => FleetPolicyInput) {
    setFormError("");
    setDirty(true);
    setDraft(updater);
  }

  function updateEgress(id: string, patch: Partial<FleetPolicyEgress>) {
    updateDraft((prev) => ({
      ...prev,
      egresses: {
        ...prev.egresses,
        [id]: {
          ...prev.egresses[id],
          ...patch,
        },
      },
    }));
  }

  function setEcosystemOverride(
    serviceId: string,
    mode: "smart" | "plain" | "overseas",
  ) {
    updateDraft((prev) => {
      const next = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(next[serviceId] ?? {}) };
      delete cur.egress;
      delete cur.target;
      delete cur.direct_mode;
      delete cur.base_trunk;
      if (mode === "plain") {
        cur.target = "direct";
        cur.direct_mode = "plain";
      } else if (mode === "overseas") {
        cur.egress = "overseas";
      }
      if (
        !cur.base_trunk &&
        !cur.egress &&
        !cur.target &&
        !cur.direct_mode &&
        !(cur.extra_rules?.length)
      ) {
        delete next[serviceId];
      } else {
        next[serviceId] = cur;
      }
      return { ...prev, service_overrides: next };
    });
  }

  function setCardBaseTrunk(cardId: string, nextTrunk: "direct" | "overseas") {
    updateDraft((prev) => {
      const customList = [...(prev.custom_services ?? [])];
      const cIdx = customList.findIndex((c) => c.id === cardId);
      const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
      const cardEgId = meta?.cardEgressId ?? cardId;
      const nextEgresses = { ...prev.egresses };
      if (nextEgresses[cardEgId]) {
        const eg = { ...nextEgresses[cardEgId] };
        if (nextTrunk === "overseas") {
          eg.fallback_egress = "overseas";
        } else {
          delete eg.fallback_egress;
        }
        nextEgresses[cardEgId] = eg;
      }
      if (cIdx >= 0) {
        customList[cIdx] = { ...customList[cIdx], base_trunk: nextTrunk };
        return { ...prev, egresses: nextEgresses, custom_services: customList };
      }
      const nextOv = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOv[cardId] ?? {}) };
      delete cur.target;
      if (nextTrunk === "overseas") {
        delete cur.direct_mode;
      }
      if (meta && nextTrunk === meta.presetTrunk && meta.defaultEgress === nextTrunk) {
        delete cur.base_trunk;
      } else {
        cur.base_trunk = nextTrunk;
      }
      if (cur.egress === "overseas" && meta?.presetTrunk === "direct") {
        delete cur.egress;
      }
      if (!cur.base_trunk && !cur.egress && !cur.target && !cur.direct_mode && !(cur.extra_rules?.length)) {
        delete nextOv[cardId];
      } else {
        nextOv[cardId] = cur;
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOv };
    });
  }

  function setCardIndependent(cardId: string, independent: boolean) {
    updateDraft((prev) => {
      const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
      const customItem = (prev.custom_services ?? []).find((c) => c.id === cardId);
      const cardEgId = meta?.cardEgressId ?? cardId;
      const label = customItem?.display_name ?? meta?.label ?? cardId;
      const ov = { ...(prev.service_overrides?.[cardId] ?? {}) };
      const effTrunk: "direct" | "overseas" =
        customItem?.base_trunk ??
        (ov.base_trunk === "direct" || ov.base_trunk === "overseas"
          ? ov.base_trunk
          : ov.egress === "overseas" && meta?.presetTrunk === "direct"
            ? "overseas"
            : meta?.presetTrunk ?? "overseas");

      const nextEgresses = { ...prev.egresses };
      const nextOvMap = { ...(prev.service_overrides ?? {}) };

      if (independent) {
        const existing = nextEgresses[cardEgId];
        const nextEg: FleetPolicyEgress = existing
          ? { ...existing, enabled: true }
          : {
              display_name: label,
              display_order: meta?.displayOrder ?? 78,
              enabled: true,
              mode: "automatic",
              ...(meta?.aiScope ? { exclude_regions: ["hong_kong", "macau", "russia"] } : {}),
            };
        if (effTrunk === "overseas") {
          nextEg.fallback_egress = "overseas";
        } else {
          delete nextEg.fallback_egress;
        }
        nextEgresses[cardEgId] = nextEg;
        delete ov.target;
        delete ov.direct_mode;
        if (!meta || meta.defaultEgress !== cardEgId) {
          ov.egress = cardEgId;
        } else {
          delete ov.egress;
        }
      } else {
        if (nextEgresses[cardEgId]) {
          const builtinPrimary = ["gemini", "openai", "claude", "gmail", "disney", "netflix"].includes(cardEgId);
          const referenced = prev.routing_rules.some((r) => r.egress === cardEgId);
          if (builtinPrimary || referenced) {
            nextEgresses[cardEgId] = { ...nextEgresses[cardEgId], enabled: false };
          } else {
            delete nextEgresses[cardEgId];
          }
        }
        delete ov.egress;
        delete ov.target;
        if (meta && meta.defaultEgress !== effTrunk) {
          ov.base_trunk = effTrunk;
        }
      }

      if (!ov.base_trunk && !ov.egress && !ov.target && !ov.direct_mode && !(ov.extra_rules?.length)) {
        delete nextOvMap[cardId];
      } else {
        nextOvMap[cardId] = ov;
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOvMap };
    });
  }

  function resetBuiltinCardPreset(cardId: string) {
    const meta = BUILTIN_SERVICE_CARDS_CATALOG.find((b) => b.id === cardId);
    if (!meta) return;
    updateDraft((prev) => {
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      delete nextOvMap[cardId];
      const nextEgresses = { ...prev.egresses };
      const builtinPrimary = ["gemini", "openai", "claude", "gmail", "disney", "netflix"].includes(meta.cardEgressId);
      if (builtinPrimary) {
        nextEgresses[meta.cardEgressId] = {
          display_name: meta.label,
          display_order: meta.displayOrder,
          enabled: meta.defaultIndependent,
          mode: "automatic",
          fallback_egress: "overseas",
          ...(meta.aiScope ? { exclude_regions: ["hong_kong", "macau", "russia"] } : {}),
        };
      } else if (!prev.routing_rules.some((r) => r.egress === meta.cardEgressId)) {
        delete nextEgresses[meta.cardEgressId];
      } else if (nextEgresses[meta.cardEgressId]) {
        nextEgresses[meta.cardEgressId] = { ...nextEgresses[meta.cardEgressId], enabled: false };
      }
      return { ...prev, egresses: nextEgresses, service_overrides: nextOvMap };
    });
  }

  function addCardExtraRules(cardId: string, isCustom: boolean) {
    const raw = (extraRuleInputs[cardId] ?? "").trim();
    if (!raw) return;
    const parsed = parseQuickRulesText(raw);
    if (!parsed.length) {
      setFormError("请填写合法的域名后缀（如 example.com）或 IP CIDR（如 10.0.0.0/8）。");
      return;
    }
    updateDraft((prev) => {
      if (isCustom) {
        const list = (prev.custom_services ?? []).map((cs) => {
          if (cs.id !== cardId) return cs;
          const merged = [...cs.rules];
          for (const r of parsed) {
            if (!merged.some((x) => x.kind === r.kind && x.value === r.value)) merged.push(r);
          }
          return { ...cs, rules: merged.slice(0, 64) };
        });
        return { ...prev, custom_services: list };
      }
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOvMap[cardId] ?? {}) };
      const merged = [...(cur.extra_rules ?? [])];
      for (const r of parsed) {
        if (!merged.some((x) => x.kind === r.kind && x.value === r.value)) merged.push(r);
      }
      cur.extra_rules = merged.slice(0, 64);
      nextOvMap[cardId] = cur;
      return { ...prev, service_overrides: nextOvMap };
    });
    setExtraRuleInputs((prev) => ({ ...prev, [cardId]: "" }));
  }

  function removeCardRule(cardId: string, isCustom: boolean, ruleIdx: number) {
    updateDraft((prev) => {
      if (isCustom) {
        const target = (prev.custom_services ?? []).find((c) => c.id === cardId);
        if (target && target.rules.length <= 1) {
          setFormError("自建业务卡片至少需保留 1 条匹配规则。");
          return prev;
        }
        return {
          ...prev,
          custom_services: (prev.custom_services ?? []).map((cs) =>
            cs.id === cardId ? { ...cs, rules: cs.rules.filter((_, i) => i !== ruleIdx) } : cs,
          ),
        };
      }
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      const cur = { ...(nextOvMap[cardId] ?? {}) };
      const filtered = (cur.extra_rules ?? []).filter((_, i) => i !== ruleIdx);
      if (filtered.length > 0) cur.extra_rules = filtered;
      else delete cur.extra_rules;
      if (!cur.base_trunk && !cur.egress && !cur.target && !(cur.extra_rules?.length)) {
        delete nextOvMap[cardId];
      } else {
        nextOvMap[cardId] = cur;
      }
      return { ...prev, service_overrides: nextOvMap };
    });
  }

  function createCustomServiceCard(event: FormEvent) {
    event.preventDefault();
    const id = newCardId.trim().toLowerCase();
    const name = newCardName.trim() || id;
    if (!/^[a-z0-9][a-z0-9-]{1,31}$/.test(id)) {
      setFormError("业务卡片标识须为 2–32 位小写字母、数字或连字符（如 corp-gitlab）。");
      return;
    }
    if (
      id === "overseas" ||
      id === "direct" ||
      id === "disney" ||
      BUILTIN_SERVICE_CARDS_CATALOG.some((b) => b.id === id) ||
      (draft.custom_services ?? []).some((c) => c.id === id)
    ) {
      setFormError(`业务卡片标识「${id}」已被占用，请更换。`);
      return;
    }
    const rules = parseQuickRulesText(newCardRulesText);
    if (rules.length === 0) {
      setFormError("请至少填写 1 条域名后缀（如 gitlab.company.com）或 IP CIDR。");
      return;
    }
    updateDraft((prev) => {
      const nextCustom: CustomService = {
        id,
        display_name: name,
        base_trunk: newCardTrunk,
        rules: rules.slice(0, 64),
      };
      const nextEgresses = { ...prev.egresses };
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      if (newCardIndependent) {
        nextEgresses[id] = {
          display_name: name,
          display_order: 78,
          enabled: true,
          mode: "automatic",
          ...(newCardTrunk === "overseas" ? { fallback_egress: "overseas" } : {}),
        };
        nextOvMap[id] = { egress: id };
      }
      return {
        ...prev,
        egresses: nextEgresses,
        service_overrides: nextOvMap,
        custom_services: [...(prev.custom_services ?? []), nextCustom],
      };
    });
    setNewCardId("");
    setNewCardName("");
    setNewCardRulesText("");
    setNewCardIndependent(false);
    setNewCardOpen(false);
  }

  function deleteCustomServiceCard(cardId: string) {
    updateDraft((prev) => {
      const nextEgresses = { ...prev.egresses };
      delete nextEgresses[cardId];
      const nextOvMap = { ...(prev.service_overrides ?? {}) };
      delete nextOvMap[cardId];
      return {
        ...prev,
        egresses: nextEgresses,
        service_overrides: nextOvMap,
        custom_services: (prev.custom_services ?? []).filter((c) => c.id !== cardId),
        service_probes: prev.service_probes.filter((p) => p.service !== cardId),
        routing_rules: prev.routing_rules.filter((r) => r.egress !== cardId),
      };
    });
  }

  function toggleProbe(item: {
    id: string;
    label: string;
    service: string;
    defaultMode: "required" | "advisory";
  }, enabled: boolean, mode?: "required" | "advisory") {
    updateDraft((prev) => {
      const idx = prev.service_probes.findIndex((p) => p.id === item.id);
      const next = [...prev.service_probes];
      const nextEntry: FleetPolicyProbe = {
        id: item.id,
        label: item.label,
        service: item.service,
        enabled,
        mode: mode ?? (idx >= 0 ? next[idx].mode : item.defaultMode),
        kind: "builtin",
      };
      if (idx >= 0) next[idx] = nextEntry;
      else next.push(nextEntry);
      return { ...prev, service_probes: next };
    });
  }

  const allUnifiedCards = useMemo(() => {
    const builtins = BUILTIN_SERVICE_CARDS_CATALOG.map((b) => {
      const ov = draft.service_overrides?.[b.id];
      const baseTrunk: "direct" | "overseas" =
        ov?.base_trunk === "direct" || ov?.base_trunk === "overseas"
          ? ov.base_trunk
          : ov?.egress === "overseas" && b.presetTrunk === "direct"
            ? "overseas"
            : ov?.target === "direct" && b.presetTrunk === "overseas"
              ? "direct"
              : b.presetTrunk;
      const eg = draft.egresses[b.cardEgressId];
      const independent = Boolean(eg?.enabled) && ov?.target !== "direct";
      const extraRules = ov?.extra_rules ?? [];
      const modified =
        baseTrunk !== b.presetTrunk ||
        independent !== b.defaultIndependent ||
        ov?.direct_mode === "plain" ||
        extraRules.length > 0;
      return {
        id: b.id,
        label: b.label,
        summary: b.summary,
        cardEgressId: b.cardEgressId,
        isCustom: false,
        presetTrunk: b.presetTrunk,
        baseTrunk,
        independent,
        egress: eg,
        rules: extraRules,
        modified,
      };
    });
    const customs = (draft.custom_services ?? []).map((cs) => {
      const eg = draft.egresses[cs.id];
      const independent = Boolean(eg?.enabled);
      return {
        id: cs.id,
        label: cs.display_name,
        summary: `自建业务卡片 · ${cs.rules.length} 条匹配规则`,
        cardEgressId: cs.id,
        isCustom: true,
        presetTrunk: cs.base_trunk,
        baseTrunk: cs.base_trunk,
        independent,
        egress: eg,
        rules: cs.rules,
        modified: false,
      };
    });
    return [...customs, ...builtins];
  }, [draft.custom_services, draft.egresses, draft.service_overrides]);

  const filteredUnifiedCards = useMemo(() => {
    const needle = cardSearch.trim().toLowerCase();
    return allUnifiedCards.filter((card) => {
      if (cardFilter === "direct" && card.baseTrunk !== "direct") return false;
      if (cardFilter === "overseas" && card.baseTrunk !== "overseas") return false;
      if (cardFilter === "independent" && !card.independent) return false;
      if (cardFilter === "custom" && !card.isCustom) return false;
      if (!needle) return true;
      const rulesStr = card.rules.map((r) => r.value).join(" ").toLowerCase();
      return (
        card.label.toLowerCase().includes(needle) ||
        card.id.toLowerCase().includes(needle) ||
        card.summary.toLowerCase().includes(needle) ||
        rulesStr.includes(needle)
      );
    });
  }, [allUnifiedCards, cardFilter, cardSearch]);

  const builtinIds = useMemo(() => new Set(BUILTIN_PROBE_CATALOG.map((b) => b.id)), []);
  const customProbes = useMemo(
    () => draft.service_probes.filter((p) => !builtinIds.has(p.id)),
    [draft.service_probes, builtinIds],
  );
  const egressEntries = useMemo(
    () =>
      Object.entries(draft.egresses).sort(
        (a, b) => (a[1].display_order ?? 999) - (b[1].display_order ?? 999) || a[0].localeCompare(b[0]),
      ),
    [draft.egresses],
  );
  const filteredRules = useMemo(() => {
    const q = ruleSearch.trim().toLowerCase();
    return draft.routing_rules
      .map((rule, idx) => ({ rule, idx }))
      .filter(({ rule }) => !q || rule.value.toLowerCase().includes(q) || (rule.egress ?? "direct").toLowerCase().includes(q));
  }, [draft.routing_rules, ruleSearch]);

  const sitesWithSummary = useMemo(
    () => sites.filter((s) => !!s.snapshot?.latest.policy_summary),
    [sites],
  );

  function addCustomProbe(event: FormEvent) {
    event.preventDefault();
    const id = newProbeId.trim();
    if (!/^[a-z0-9][a-z0-9-]{0,63}$/.test(id)) {
      setFormError("探针 ID 仅支持小写字母、数字和连字符（且以字母或数字开头）。");
      return;
    }
    if (draft.service_probes.some((p) => p.id === id)) {
      setFormError(`探针 ID「${id}」已存在。`);
      return;
    }
    if (draft.service_probes.length >= 16) {
      setFormError("最多支持 16 条业务探针。");
      return;
    }
    let entry: FleetPolicyProbe;
    if (newProbeKind === "http") {
      if (!newProbeUrl.trim().startsWith("https://")) {
        setFormError("HTTPS 探针目标地址必须以 https:// 开头。");
        return;
      }
      const codes = newProbeStatus
        .split(",")
        .map((x) => Number(x.trim()))
        .filter((x) => Number.isInteger(x) && x >= 100 && x <= 599);
      if (codes.length === 0) {
        setFormError("请填写合法的预期 HTTP 状态码（如 200 或 400,401）。");
        return;
      }
      entry = {
        id,
        label: newProbeLabel.trim() || id,
        service: newProbeService,
        enabled: true,
        mode: newProbeMode,
        kind: "http",
        timeout_ms: 8000,
        url: newProbeUrl.trim(),
        method: "GET",
        expected_status: codes.length === 1 ? codes[0] : codes,
        ...(newProbeBody.trim() ? { expected_body_contains: newProbeBody.trim() } : {}),
      };
    } else {
      const port = Number(newProbePort);
      if (!newProbeHost.trim() || !Number.isInteger(port) || port < 1 || port > 65535) {
        setFormError("TLS/SSH 探针需填写合法主机名和端口（1–65535）。");
        return;
      }
      entry = {
        id,
        label: newProbeLabel.trim() || id,
        service: newProbeService,
        enabled: true,
        mode: newProbeMode,
        kind: newProbeKind,
        timeout_ms: 5000,
        host: newProbeHost.trim(),
        port,
        ...(newProbeKind === "tls" ? { verify_cert: true } : {}),
      };
    }
    updateDraft((prev) => ({ ...prev, service_probes: [...prev.service_probes, entry] }));
    setNewProbeId("");
    setNewProbeLabel("");
    setNewProbeUrl("");
    setNewProbeHost("");
    setNewProbeBody("");
  }

  function addRoutingRule(event: FormEvent) {
    event.preventDefault();
    const cleaned = newRuleVal.trim();
    if (!cleaned) return;
    if (newRuleKind === "domain_suffix" && (!/^[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])$/.test(cleaned) || !cleaned.includes("."))) {
      setFormError("域名后缀规则格式不正确（如 example.com）。");
      return;
    }
    const nextRule: RoutingRule = newRuleTarget === "direct"
      ? { kind: newRuleKind, value: cleaned, target: "direct" }
      : { kind: newRuleKind, value: cleaned, egress: newRuleTarget };
    updateDraft((prev) => ({
      ...prev,
      routing_rules: [nextRule, ...prev.routing_rules],
    }));
    setNewRuleVal("");
  }

  async function saveAll() {
    setFormError("");
    const ok = await onSavePolicy(draft);
    if (ok) setDirty(false);
  }

  return (
    <div className={hasChanges ? "page-stack has-apply-bar" : "page-stack"}>
      <div className="page-header">
        <div>
          <h1>统一策略控制面</h1>
          <p className="muted">
            统一管理全网路由器的通用业务卡片（归属底座、是否常驻独立选路、补充规则与自建卡片）、探针门禁与全局网络护栏；保存后自动对齐全部站点，且保留各站本地未到期的临时切区。
          </p>
        </div>
        <div className="header-actions">
          {sitesWithSummary.length > 0 && (
            <button
              type="button"
              className="btn secondary"
              disabled={busy}
              onClick={() => updateDraft(() => importFleetPolicyFromSite(sitesWithSummary[0]))}
            >
              <span>从「{sitesWithSummary[0].name}」导入当前策略</span>
            </button>
          )}
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={() => updateDraft(() => createRecommendedFleetPolicy())}
          >
            <span>恢复推荐基线</span>
          </button>
        </div>
      </div>

      <section className="panel" aria-labelledby="fleet-sync-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-sync-heading">全网策略同步状态</h2>
            <span className="count-badge tabular">
              {policy ? `目标 v${policy.revision}` : "尚未保存云端统一策略"}
            </span>
          </div>
          {policy?.updated_at && (
            <span className="mono-xs muted">
              最近更新：{formatReceiptTime(policy.updated_at)}
            </span>
          )}
        </div>
        <div className="fleet-sync-strip">
          {sites.length > 0 ? (
            sites.map((site) => {
              const synced = isPolicySynced(site, policy);
              const appliedRev = site.snapshot?.latest.applied_policy_revision ?? 0;
              return (
                <button
                  key={site.id}
                  type="button"
                  className="fleet-site-pill"
                  onClick={() => onOpenSite(site.id)}
                >
                  <span
                    className={`status-dot is-${!site.online ? "offline" : synced ? "online" : "attention"}`}
                    aria-hidden="true"
                  />
                  <strong>{site.name}</strong>
                  <span className="mono-xs muted tabular">
                    {!site.online
                      ? "离线"
                      : !policy
                        ? "使用本地策略"
                        : synced
                          ? `已同步 v${appliedRev}`
                          : `待同步 (${appliedRev} → ${policy.revision})`}
                  </span>
                </button>
              );
            })
          ) : (
            <span className="muted mono-xs">暂无纳管站点，保存后的统一策略将在站点上线配对后自动下发。</span>
          )}
        </div>
      </section>

      {formError && (
        <div className="callout is-danger" role="alert">
          <span>{formError}</span>
          <button type="button" className="btn-inline-link" onClick={() => setFormError("")}>
            关闭
          </button>
        </div>
      )}

      <section className="panel" aria-labelledby="fleet-cards-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-cards-heading">通用业务卡片库</h2>
            <span className="count-badge tabular">
              {allUnifiedCards.filter((c) => c.independent).length} 独立 / 共 {allUnifiedCards.length} 项
            </span>
          </div>
          <div className="toolbar-controls">
            <div className="filter-pills" role="group" aria-label="筛选业务卡片">
              {(
                [
                  ["all", "全部"],
                  ["direct", "直连底座"],
                  ["overseas", "海外底座"],
                  ["independent", "已独立选路"],
                  ["custom", "自建"],
                ] as [CardFilterTab, string][]
              ).map(([tabId, label]) => (
                <button
                  key={tabId}
                  type="button"
                  className={cardFilter === tabId ? "pill-btn is-active" : "pill-btn"}
                  aria-pressed={cardFilter === tabId}
                  onClick={() => setCardFilter(tabId)}
                >
                  {label}
                </button>
              ))}
            </div>
            <div className="search-input-wrap">
              <IconSearch />
              <label htmlFor="fleet-card-search" className="sr-only">
                搜索业务卡片
              </label>
              <input
                id="fleet-card-search"
                type="search"
                value={cardSearch}
                onChange={(e) => setCardSearch(e.target.value)}
                placeholder="搜索服务名、标识或域名…"
              />
            </div>
            <button
              type="button"
              className="btn primary btn-sm"
              disabled={busy}
              onClick={() => setNewCardOpen((prev) => !prev)}
            >
              <IconPlus />
              <span>{newCardOpen ? "收起新建" : "新建业务卡片"}</span>
            </button>
          </div>
        </div>

        <div className="fleet-form-section" style={{ borderBottom: "1px solid var(--border)" }}>
          {draft.egresses.overseas && (
            <div className="fleet-region-scope" style={{ borderTop: "none", paddingTop: 0 }}>
              <span className="field-hint">
                <strong>海外加速总兜底主干</strong> · 排除国家/地区（跟随「海外加速」底座的卡片与未命中流量均走此主干，只追最低延迟）
              </span>
              <div className="preset-pills" role="group" aria-label="海外加速 地区范围">
                {COMMON_FLEET_REGIONS.map((reg) => {
                  const excluded = new Set(draft.egresses.overseas.exclude_regions ?? []);
                  const active = excluded.has(reg.id);
                  return (
                    <button
                      key={reg.id}
                      type="button"
                      disabled={busy}
                      className={active ? "preset-pill is-active" : "preset-pill"}
                      aria-pressed={active}
                      onClick={() =>
                        updateEgress("overseas", {
                          exclude_regions: toggleRegionFilter(draft.egresses.overseas.exclude_regions, reg.id),
                        })
                      }
                    >
                      排除 {reg.label}
                    </button>
                  );
                })}
              </div>
            </div>
          )}
        </div>

        {newCardOpen && (
          <form className="cloud-new-card-form" onSubmit={createCustomServiceCard}>
            <div className="subpanel-head">
              <strong>新建自定义业务卡片</strong>
              <span className="mono-xs muted">
                自建卡片可自由设定默认归属底座（直连/海外），并随时切换独立选路或单站临时切区
              </span>
            </div>
            <div className="form-grid-2">
              <div className="field-group">
                <label htmlFor="new-card-id">卡片唯一标识（小写字母/数字/连字符）</label>
                <input
                  id="new-card-id"
                  value={newCardId}
                  onChange={(e) => setNewCardId(e.target.value)}
                  placeholder="例如 corp-gitlab 或 dmm-game"
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                />
              </div>
              <div className="field-group">
                <label htmlFor="new-card-name">显示名称</label>
                <input
                  id="new-card-name"
                  value={newCardName}
                  onChange={(e) => setNewCardName(e.target.value)}
                  placeholder="例如 公司 GitLab / DMM 游戏"
                />
              </div>
              <div className="field-group">
                <label>默认归属底座</label>
                <div className="cloud-card-seg">
                  <button
                    type="button"
                    className={newCardTrunk === "direct" ? "is-active" : ""}
                    onClick={() => setNewCardTrunk("direct")}
                  >
                    固定直连
                  </button>
                  <button
                    type="button"
                    className={newCardTrunk === "overseas" ? "is-active" : ""}
                    onClick={() => setNewCardTrunk("overseas")}
                  >
                    海外加速
                  </button>
                </div>
              </div>
              <div className="field-group">
                <label>初始选路方式</label>
                <label className="check-field" style={{ marginTop: "4px" }}>
                  <input
                    type="checkbox"
                    checked={newCardIndependent}
                    onChange={(e) => setNewCardIndependent(e.target.checked)}
                  />
                  <span>创建后立即开启「常驻独立选路」</span>
                </label>
              </div>
            </div>
            <div className="field-group">
              <label htmlFor="new-card-rules">域名后缀或 IP CIDR（支持换行或逗号分隔）</label>
              <textarea
                id="new-card-rules"
                value={newCardRulesText}
                onChange={(e) => setNewCardRulesText(e.target.value)}
                placeholder={"gitlab.example.com\n198.51.100.0/24"}
              />
            </div>
            <div className="inline-actions" style={{ justifyContent: "flex-end" }}>
              <button type="button" className="btn secondary btn-sm" onClick={() => setNewCardOpen(false)}>
                取消
              </button>
              <button type="submit" className="btn primary btn-sm" disabled={busy}>
                创建卡片
              </button>
            </div>
          </form>
        )}

        <div className="cloud-card-grid">
          {filteredUnifiedCards.map((card) => {
            const excluded = new Set(card.egress?.exclude_regions ?? []);
            const groupProbes = BUILTIN_PROBE_CATALOG.filter(
              (item) => item.egressGroup === card.cardEgressId || item.service === card.id,
            );
            return (
              <article
                key={card.id}
                className={card.independent ? "cloud-service-card is-independent" : "cloud-service-card"}
              >
                <div className="cloud-service-card-head">
                  <div>
                    <h3>
                      <span>{card.label}</span>
                      {card.isCustom && <span className="trunk-pill-badge is-neutral">自建</span>}
                      {!card.isCustom && card.baseTrunk !== card.presetTrunk && (
                        <span className="trunk-pill-badge is-accent">底座已改</span>
                      )}
                      {card.independent && <span className="trunk-pill-badge is-accent">独立选路</span>}
                    </h3>
                    <span className="mono-xs muted">{card.summary}</span>
                  </div>
                  {card.isCustom ? (
                    <button
                      type="button"
                      className="btn danger-outline btn-sm"
                      disabled={busy}
                      onClick={() => deleteCustomServiceCard(card.id)}
                    >
                      删除
                    </button>
                  ) : card.modified ? (
                    <button
                      type="button"
                      className="btn secondary btn-sm"
                      disabled={busy}
                      onClick={() => resetBuiltinCardPreset(card.id)}
                    >
                      恢复预设
                    </button>
                  ) : null}
                </div>

                <div className="cloud-card-controls-row">
                  <span className="mono-xs muted">默认底座</span>
                  <div className="cloud-card-seg" role="group" aria-label={`${card.label} 默认底座`}>
                    <button
                      type="button"
                      disabled={busy}
                      className={card.baseTrunk === "direct" ? "is-active" : ""}
                      onClick={() => setCardBaseTrunk(card.id, "direct")}
                    >
                      固定直连
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      className={card.baseTrunk === "overseas" ? "is-active" : ""}
                      onClick={() => setCardBaseTrunk(card.id, "overseas")}
                    >
                      海外加速
                    </button>
                  </div>
                </div>

                <div className="cloud-card-controls-row">
                  <span className="mono-xs muted">日常选路</span>
                  <div className="cloud-card-seg" role="group" aria-label={`${card.label} 激活模式`}>
                    <button
                      type="button"
                      disabled={busy}
                      className={!card.independent ? "is-active" : ""}
                      onClick={() => setCardIndependent(card.id, false)}
                    >
                      跟随底座
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      className={card.independent ? "is-active" : ""}
                      onClick={() => setCardIndependent(card.id, true)}
                    >
                      独立选路
                    </button>
                  </div>
                </div>

                {card.independent && card.egress && (
                  <div className="fleet-region-scope">
                    <span className="field-hint">
                      排除国家/地区（候选耗尽回退至{card.baseTrunk === "overseas" ? "海外加速 → 直连" : "固定直连"}）
                    </span>
                    <div className="preset-pills" role="group" aria-label={`${card.label} 地区范围`}>
                      {COMMON_FLEET_REGIONS.map((reg) => {
                        const active = excluded.has(reg.id);
                        return (
                          <button
                            key={reg.id}
                            type="button"
                            disabled={busy}
                            className={active ? "preset-pill is-active" : "preset-pill"}
                            aria-pressed={active}
                            onClick={() =>
                              updateEgress(card.cardEgressId, {
                                exclude_regions: toggleRegionFilter(card.egress?.exclude_regions, reg.id),
                              })
                            }
                          >
                            排除 {reg.label}
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}

                {card.independent && groupProbes.length > 0 && (
                  <div className="fleet-inline-probes">
                    {groupProbes.map((item) => {
                      const entry = draft.service_probes.find((p) => p.id === item.id);
                      const enabled = entry ? entry.enabled : item.defaultEnabled;
                      const mode = entry ? entry.mode : item.defaultMode;
                      return (
                        <div key={item.id} className="fleet-inline-probe-row">
                          <div className="fleet-inline-probe-meta">
                            <strong>{item.label}</strong>
                            <div className="mono-xs muted">{item.summary}</div>
                          </div>
                          <div className="fleet-inline-probe-controls">
                            <select
                              className="compact-select"
                              aria-label={`${item.label} 运行方式`}
                              value={mode}
                              disabled={busy}
                              onChange={(event) =>
                                toggleProbe(item, enabled, event.target.value as "required" | "advisory")
                              }
                            >
                              <option value="required">必填门禁</option>
                              <option value="advisory">仅监测</option>
                            </select>
                            <label className="fleet-switch-label">
                              <input
                                type="checkbox"
                                className="native-switch"
                                checked={enabled}
                                disabled={busy}
                                aria-label={`启用 ${item.label}`}
                                onChange={(event) => toggleProbe(item, event.target.checked, mode)}
                                {...({ switch: "" } as Record<string, string>)}
                              />
                            </label>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                )}

                <details className="advanced-box">
                  <summary>
                    <span>
                      {card.isCustom ? "匹配规则" : "补充域名 / IP 规则"}
                      {card.rules.length > 0 ? ` (${card.rules.length})` : ""}
                    </span>
                  </summary>
                  <div className="advanced-body cloud-card-rules-box">
                    {card.rules.length > 0 && (
                      <div className="trunk-tag-list">
                        {card.rules.map((r, rIdx) => (
                          <span key={`${r.kind}-${r.value}-${rIdx}`} className="exit-chip">
                            <code>{r.value}</code>{" "}
                            <button
                              type="button"
                              className="btn-inline-link"
                              disabled={busy}
                              aria-label={`移除规则 ${r.value}`}
                              onClick={() => removeCardRule(card.id, card.isCustom, rIdx)}
                            >
                              ×
                            </button>
                          </span>
                        ))}
                      </div>
                    )}
                    <div className="input-with-action">
                      <input
                        value={extraRuleInputs[card.id] ?? ""}
                        onChange={(e) =>
                          setExtraRuleInputs((prev) => ({ ...prev, [card.id]: e.target.value }))
                        }
                        placeholder="输入域名后缀或 CIDR，逗号分隔"
                      />
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        disabled={busy}
                        onClick={() => addCardExtraRules(card.id, card.isCustom)}
                      >
                        添加
                      </button>
                    </div>
                  </div>
                </details>
              </article>
            );
          })}
        </div>

        <div className="fleet-form-section" style={{ borderTop: "1px solid var(--border)" }}>
          <div className="panel-title-group">
            <strong>自定义观测探针</strong>
            <span className="count-badge tabular">{customProbes.length} 条自定义</span>
          </div>
          {customProbes.length > 0 && (
            <div tabIndex={0} role="region" aria-label="自定义观测探针" className="table-wrapper">
              <table className="data-table is-compact">
                <thead>
                  <tr>
                    <th scope="col">自定义探针</th>
                    <th scope="col">关联服务</th>
                    <th scope="col">目标与检测</th>
                    <th scope="col">模式</th>
                    <th scope="col" className="col-right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  {customProbes.map((probe) => (
                    <tr key={probe.id}>
                      <th scope="row" className="sticky-col">
                        <strong>{probe.label || probe.id}</strong>
                        <div className="mono-xs muted">{probe.id}</div>
                      </th>
                      <td>
                        <span className="exit-chip">{probe.service}</span>
                      </td>
                      <td>
                        <code>{probe.kind === "http" ? probe.url : `${probe.host}:${probe.port}`}</code>
                      </td>
                      <td>
                        <span className="exit-chip">{probe.mode === "required" ? "必填门禁" : "仅监测"}</span>
                      </td>
                      <td className="col-right">
                        <div className="inline-actions">
                          <label className="fleet-switch-label">
                            <input
                              type="checkbox"
                              className="native-switch"
                              checked={probe.enabled}
                              disabled={busy}
                              aria-label={`启用 ${probe.label || probe.id}`}
                              onChange={(event) =>
                                updateDraft((prev) => ({
                                  ...prev,
                                  service_probes: prev.service_probes.map((p) =>
                                    p.id === probe.id ? { ...p, enabled: event.target.checked } : p,
                                  ),
                                }))
                              }
                              {...({ switch: "" } as Record<string, string>)}
                            />
                          </label>
                          <button
                            type="button"
                            className="btn danger-outline btn-sm"
                            disabled={busy}
                            onClick={() =>
                              updateDraft((prev) => ({
                                ...prev,
                                service_probes: prev.service_probes.filter((p) => p.id !== probe.id),
                              }))
                            }
                          >
                            移除
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>

        <form className="fleet-probe-add" onSubmit={addCustomProbe}>
          <input
            aria-label="新探针 ID"
            placeholder="新探针 ID（如 opl-gateway）"
            value={newProbeId}
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            onChange={(event) => setNewProbeId(event.target.value)}
          />
          <input
            aria-label="显示名称"
            placeholder="显示名称（如 OPL Gateway）"
            value={newProbeLabel}
            onChange={(event) => setNewProbeLabel(event.target.value)}
          />
          <select
            aria-label="协议类型"
            value={newProbeKind}
            onChange={(event) => {
              const k = event.target.value as "http" | "tls" | "ssh";
              setNewProbeKind(k);
              if (k === "ssh" && newProbePort === "443") setNewProbePort("22");
              if (k === "tls" && newProbePort === "22") setNewProbePort("465");
            }}
          >
            <option value="http">HTTPS 接口</option>
            <option value="tls">TLS 端口</option>
            <option value="ssh">SSH 横幅</option>
          </select>
          <select
            aria-label="关联服务"
            value={newProbeService}
            onChange={(event) => setNewProbeService(event.target.value)}
          >
            <option value="overseas-default">其余海外（海外加速）</option>
            {allUnifiedCards.map((c) => (
              <option key={c.id} value={c.id}>
                {c.label}
              </option>
            ))}
          </select>
          <select
            aria-label="运行策略"
            value={newProbeMode}
            onChange={(event) => setNewProbeMode(event.target.value as "required" | "advisory")}
          >
            <option value="advisory">仅监测</option>
            <option value="required">必填门禁</option>
          </select>
          {newProbeKind === "http" ? (
            <>
              <input
                type="url"
                aria-label="HTTPS 地址"
                placeholder="https://gateway.medopl.com/health"
                value={newProbeUrl}
                onChange={(event) => setNewProbeUrl(event.target.value)}
              />
              <input
                aria-label="预期状态码"
                placeholder="200"
                value={newProbeStatus}
                onChange={(event) => setNewProbeStatus(event.target.value)}
              />
              <input
                aria-label="预期正文"
                placeholder="预期正文（可选）"
                value={newProbeBody}
                onChange={(event) => setNewProbeBody(event.target.value)}
              />
            </>
          ) : (
            <>
              <input
                aria-label="主机名"
                placeholder="主机名或 IP"
                value={newProbeHost}
                onChange={(event) => setNewProbeHost(event.target.value)}
              />
              <input
                type="number"
                min={1}
                max={65535}
                aria-label="端口"
                value={newProbePort}
                onChange={(event) => setNewProbePort(event.target.value)}
              />
            </>
          )}
          <button type="submit" className="btn secondary" disabled={busy}>
            <IconPlus />
            <span>添加探针</span>
          </button>
        </form>
      </section>

      <div className="detail-split">
        <section className="panel" aria-labelledby="fleet-direct-heading">
          <div className="panel-toolbar">
            <div className="panel-title-group">
              <h2 id="fleet-direct-heading">系统防失联护栏与底层网络能力</h2>
              <span className="trunk-pill-badge is-neutral">全局安全开关</span>
            </div>
            <span className="mono-xs muted">国内/内网/组网流量硬件级旁路保护</span>
          </div>
          <div className="fleet-form-section">
            <div className="fleet-toggle-row">
              <div>
                <strong>Tailscale 直连例外（推荐常开）</strong>
                <p className="field-hint">
                  放行 <code>tailscale.com</code> / <code>tailscale.io</code> / <code>ts.net</code>、STUN <code>UDP 3478</code>、Peer Relay <code>UDP 40000</code> 与 WireGuard <code>UDP 41641</code>（含 OpenWrt TPROXY 源/目的端口与 cgroup 绕过），避免异地组网 P2P 打洞绕道机场。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.tailscale_bypass}
                  disabled={busy}
                  aria-label="启用 Tailscale 直连例外"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: { ...prev.safety, tailscale_bypass: event.target.checked },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>{draft.safety.tailscale_bypass ? "已开启" : "已关闭"}</span>
              </label>
            </div>
            <div className="fleet-toggle-row">
              <div>
                <strong>拦截代理 QUIC（UDP/443）</strong>
                <p className="field-hint">
                  阻断走代理站点的 UDP 443 强制回落到 TCP/HTTP2，减少 YouTube/Disney+ 缓冲卡顿与探测漂移。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.block_proxy_quic}
                  disabled={busy}
                  aria-label="启用拦截代理 QUIC"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: { ...prev.safety, block_proxy_quic: event.target.checked },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>{draft.safety.block_proxy_quic ? "已开启" : "已关闭"}</span>
              </label>
            </div>
            <div className="fleet-toggle-row">
              <div>
                <strong>直连下载 CDN 优选引擎（推荐常开）</strong>
                <p className="field-hint">
                  默认开启。为直连游戏与系统生态提供 WAN 原生 CDN 多 IP 测速优选、IPv6 AAAA 抑制与 Xbox 静态包 302 国内镜像降级（遇异常自动熔断回退）；关闭后立即释放优选记录并恢复默认 DNS。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.direct_cdn_opt !== false}
                  disabled={busy}
                  aria-label="启用直连下载 CDN 优选引擎"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: { ...prev.safety, direct_cdn_opt: event.target.checked },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>{draft.safety.direct_cdn_opt !== false ? "已开启" : "已关闭"}</span>
              </label>
            </div>
            <div className="field-group">
              <label htmlFor="fleet-rule-bundle-pin">
                签名规则包版本锁定（留空自动跟随最新签名规则包）
              </label>
              <input
                id="fleet-rule-bundle-pin"
                type="text"
                placeholder="如 2026.12.04.1（留空自动跟随最新）"
                value={draft.safety.rule_bundle_pin ?? ""}
                disabled={busy}
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                onChange={(event) => {
                  const trimmed = event.target.value.trim();
                  updateDraft((prev) => ({
                    ...prev,
                    safety: {
                      ...prev.safety,
                      rule_bundle_pin: trimmed ? trimmed : null,
                    },
                  }));
                }}
              />
            </div>
            <div className="table-wrapper">
              <table className="data-table is-compact">
                <thead>
                  <tr>
                    <th scope="col">默认直连生态</th>
                    <th scope="col">说明</th>
                    <th scope="col" className="col-right">路由去向</th>
                  </tr>
                </thead>
                <tbody>
                  {DIRECT_ECOSYSTEM_CATALOG.map((eco) => {
                    const ov = draft.service_overrides?.[eco.id];
                    const current =
                      ov?.egress === "overseas" || ov?.base_trunk === "overseas"
                        ? "overseas"
                        : ov?.target === "direct" && ov?.direct_mode === "plain"
                          ? "plain"
                          : "smart";
                    return (
                      <tr key={eco.id}>
                        <th scope="row">{eco.label}</th>
                        <td className="muted">{eco.summary}</td>
                        <td className="col-right">
                          <select
                            className="compact-select"
                            aria-label={`${eco.label} 路由去向`}
                            value={current}
                            disabled={busy}
                            onChange={(event) =>
                              setEcosystemOverride(
                                eco.id,
                                event.target.value as "smart" | "plain" | "overseas",
                              )
                            }
                          >
                            <option value="smart">智能直连优选（默认）</option>
                            <option value="plain">普通直连（仅默认 DNS）</option>
                            <option value="overseas">改走海外加速</option>
                          </select>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>
        </section>

        <section className="panel" aria-labelledby="fleet-auto-heading">
          <div className="panel-toolbar">
            <h2 id="fleet-auto-heading">自动化调度周期</h2>
          </div>
          <div className="fleet-form-section form-grid-2">
            <label className="check-field">
              <input
                type="checkbox"
                checked={draft.automation.enabled}
                onChange={(event) =>
                  updateDraft((prev) => ({
                    ...prev,
                    automation: { ...prev.automation, enabled: event.target.checked },
                  }))
                }
              />
              <span>启用后台自动选优</span>
            </label>
            <label className="check-field">
              <input
                type="checkbox"
                checked={draft.automation.subscription_refresh_enabled}
                onChange={(event) =>
                  updateDraft((prev) => ({
                    ...prev,
                    automation: {
                      ...prev.automation,
                      subscription_refresh_enabled: event.target.checked,
                    },
                  }))
                }
              />
              <span>启用定时订阅更新</span>
            </label>
            <div className="field-group">
              <label htmlFor="fleet-sel-interval">
                选优周期（{formatDurationSeconds(draft.automation.selection_interval_seconds)}）
              </label>
              <input
                id="fleet-sel-interval"
                type="number"
                min={300}
                max={86400}
                value={draft.automation.selection_interval_seconds}
                onChange={(event) =>
                  updateDraft((prev) => ({
                    ...prev,
                    automation: {
                      ...prev.automation,
                      selection_interval_seconds: Number(event.target.value) || 300,
                    },
                  }))
                }
              />
            </div>
            <div className="field-group">
              <label htmlFor="fleet-sub-interval">
                订阅刷新周期（{formatDurationSeconds(draft.automation.subscription_refresh_interval_seconds)}）
              </label>
              <input
                id="fleet-sub-interval"
                type="number"
                min={3600}
                max={604800}
                value={draft.automation.subscription_refresh_interval_seconds}
                onChange={(event) =>
                  updateDraft((prev) => ({
                    ...prev,
                    automation: {
                      ...prev.automation,
                      subscription_refresh_interval_seconds: Number(event.target.value) || 3600,
                    },
                  }))
                }
              />
            </div>
          </div>
        </section>
      </div>

      <section className="panel" aria-labelledby="fleet-rules-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="fleet-rules-heading">全网补充单条分流规则</h2>
            <span className="count-badge tabular">{draft.routing_rules.length}</span>
          </div>
          <search>
            <div className="search-input-wrap">
              <IconSearch />
              <label htmlFor="fleet-rule-search" className="sr-only">
                搜索分流规则
              </label>
              <input
                id="fleet-rule-search"
                type="search"
                value={ruleSearch}
                onChange={(event) => setRuleSearch(event.target.value)}
                placeholder="筛选域名、IP 或出口…"
              />
            </div>
          </search>
        </div>

        <div className="fleet-form-section">
          <form className="rule-add-bar" onSubmit={addRoutingRule}>
            <select
              aria-label="规则类型"
              value={newRuleKind}
              onChange={(event) => setNewRuleKind(event.target.value as "domain_suffix" | "ip_cidr")}
            >
              <option value="domain_suffix">域名后缀</option>
              <option value="ip_cidr">IP 网段 (CIDR)</option>
            </select>
            <input
              aria-label="匹配域名或网段"
              placeholder={newRuleKind === "domain_suffix" ? "example.com" : "43.161.216.116/32"}
              value={newRuleVal}
              autoCapitalize="none"
              autoCorrect="off"
              spellCheck={false}
              onChange={(event) => setNewRuleVal(event.target.value)}
            />
            <select
              aria-label="目标出口"
              value={newRuleTarget}
              onChange={(event) => setNewRuleTarget(event.target.value)}
            >
              {egressEntries.map(([eid, eg]) => (
                <option key={eid} value={eid}>
                  {eg.display_name}
                </option>
              ))}
              <option value="direct">直连 (DIRECT)</option>
            </select>
            <button type="submit" className="btn secondary" disabled={busy}>
              <IconPlus />
              <span>添加规则</span>
            </button>
          </form>

          {filteredRules.length > 0 ? (
            <div tabIndex={0} role="region" aria-label="统一分流规则列表" className="table-wrapper">
              <table className="data-table is-compact">
                <thead>
                  <tr>
                    <th scope="col">类型</th>
                    <th scope="col">匹配内容</th>
                    <th scope="col">目标</th>
                    <th scope="col" className="col-right">
                      操作
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {filteredRules.map(({ rule, idx }) => (
                    <tr key={`${rule.kind}-${rule.value}-${idx}`}>
                      <td data-label="类型" className="nowrap-cell">
                        <span className="exit-chip">{formatRuleKind(rule.kind)}</span>
                      </td>
                      <td data-label="匹配内容">
                        <code>{rule.value}</code>
                      </td>
                      <td data-label="目标" className="nowrap-cell">
                        <span className="exit-chip">
                          {rule.target === "direct"
                            ? "直连"
                            : draft.egresses[rule.egress ?? ""]?.display_name || rule.egress}
                        </span>
                      </td>
                      <td data-label="操作" className="col-right">
                        <button
                          type="button"
                          className="btn danger-outline btn-sm"
                          disabled={busy}
                          onClick={() =>
                            updateDraft((prev) => ({
                              ...prev,
                              routing_rules: prev.routing_rules.filter((_, i) => i !== idx),
                            }))
                          }
                        >
                          <IconTrash />
                          <span>删除</span>
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="muted mono-xs">当前无匹配规则。</p>
          )}
        </div>
      </section>

      {hasChanges && (
        <div className="apply-bar" role="region" aria-label="保存统一策略">
          <div className="apply-bar-copy">
            <strong>
              {policy ? "统一策略有未提交的修改" : "尚未保存初始统一策略"}
            </strong>
            <span className="muted">
              点击保存后将递增策略版本号并自动同步至全部在线路由器。
            </span>
          </div>
          <div className="header-actions">
            {policy && (
              <button
                type="button"
                className="btn secondary"
                disabled={busy}
                onClick={() => {
                  setDirty(false);
                  setDraft(initialInput);
                }}
              >
                放弃修改
              </button>
            )}
            <button
              type="button"
              className="btn primary"
              disabled={busy}
              onClick={() => void saveAll()}
            >
              <IconCheck />
              <span>{busy ? "保存并下发中…" : "保存并同步到全部站点"}</span>
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

export function SubscriptionsView({
  sites,
  sources,
  busy,
  onAddSubscription,
  onEditSubscription,
  onDeleteSubscription,
  onSaveSiteGrants,
  onOpenSite,
  onInspect,
}: {
  sites: Site[];
  sources: Source[];
  busy: boolean;
  onAddSubscription: () => void;
  onEditSubscription: (source: Source) => void;
  onDeleteSubscription: (source: Source) => void;
  onSaveSiteGrants: (siteId: string, grants: string[]) => Promise<boolean>;
  onOpenSite: (siteId: string) => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [drafts, setDrafts] = useState<Record<string, string[]>>({});

  useEffect(() => {
    setDrafts((prev) => {
      const next: Record<string, string[]> = {};
      for (const site of sites) {
        next[site.id] = prev[site.id]
          ? prev[site.id].filter((id) => sources.some((src) => src.id === id))
          : [...site.grants];
      }
      return next;
    });
  }, [sites, sources]);

  const grantCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const site of sites) {
      for (const id of site.grants) {
        counts.set(id, (counts.get(id) ?? 0) + 1);
      }
    }
    return counts;
  }, [sites]);

  function isSiteDirty(site: Site): boolean {
    const draft = [...new Set(drafts[site.id] ?? site.grants)].sort();
    const saved = [...new Set(site.grants)].sort();
    return draft.join(",") !== saved.join(",");
  }

  function toggleCell(site: Site, sourceId: string) {
    const current = drafts[site.id] ?? site.grants;
    const next = current.includes(sourceId)
      ? current.filter((id) => id !== sourceId)
      : [...current, sourceId];
    setDrafts((prev) => ({ ...prev, [site.id]: next }));
  }

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1>云端订阅库与站点授权</h1>
          <p className="muted">
            所有机场订阅链接在云端加密保管，明文地址不会回传浏览器；可在此统一维护并向各站点分发。
          </p>
        </div>
        <div className="header-actions">
          <button type="button" className="btn primary" onClick={onAddSubscription}>
            <IconPlus />
            <span>添加订阅</span>
          </button>
        </div>
      </div>

      <section className="panel" aria-labelledby="pool-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="pool-heading">加密订阅池</h2>
            <span className="count-badge tabular">{sources.length}</span>
          </div>
          <span className="mono-xs muted">
            已加密保管 · 不回传明文
          </span>
        </div>

        {sources.length ? (
          <div tabIndex={0} role="region" aria-labelledby="pool-heading" className="table-wrapper">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">订阅名称</th>
                  <th scope="col">客户端伪装 (UA)</th>
                  <th scope="col">月流量重置日</th>
                  <th scope="col">已授权站点</th>
                  <th scope="col" className="col-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {sources.map((source) => (
                  <tr key={source.id}>
                    <th scope="row" className="sticky-col">
                      <button
                        type="button"
                        className="row-title-btn"
                        onClick={() =>
                          onInspect({ kind: "subscription", sourceId: source.id })
                        }
                      >
                        <span className="row-title-text">
                          {formatSourceDisplay(source)}
                        </span>
                      </button>
                    </th>
                    <td data-label="客户端伪装 (UA)" className="nowrap-cell">
                      <span className="mono-xs">
                        {formatUserAgent(source.user_agent)}
                      </span>
                    </td>
                    <td data-label="月流量重置日" className="nowrap-cell">
                      <span className="mono-xs muted">
                        {source.quota_reset_day != null
                          ? `每月 ${source.quota_reset_day} 日`
                          : "未设置"}
                      </span>
                    </td>
                    <td data-label="已授权站点" className="tabular">
                      {grantCounts.get(source.id) ?? 0} / {sites.length}
                    </td>
                    <td data-label="操作" className="col-right">
                      <div className="inline-actions">
                        <button
                          type="button"
                          className="btn secondary btn-sm"
                          disabled={busy}
                          onClick={() => onEditSubscription(source)}
                        >
                          <IconEdit />
                          <span>编辑</span>
                        </button>
                        <button
                          type="button"
                          className="btn danger-outline btn-sm"
                          disabled={busy}
                          onClick={() => onDeleteSubscription(source)}
                        >
                          <IconTrash />
                          <span>删除</span>
                        </button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-state">
            <h3>加密订阅池为空</h3>
            <p className="muted">
              添加第一条 HTTPS 订阅源或从已配对站点一键导入本机订阅后，即可在此统一管理并向全部站点授权分发。
            </p>
            <button type="button" className="btn primary" onClick={onAddSubscription}>
              <IconPlus />
              <span>添加第一条订阅</span>
            </button>
          </div>
        )}
      </section>

      <section className="panel" aria-labelledby="matrix-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="matrix-heading">多站点授权矩阵</h2>
            <span className="count-badge tabular">{sites.length} 个站点</span>
          </div>
          <span className="mono-xs muted">
            保存修改后将自动同步至对应站点（主备角色可在对应站点控制台调整）
          </span>
        </div>

        {sites.length && sources.length ? (
          <div
            tabIndex={0}
            role="region"
            aria-labelledby="matrix-heading"
            className="table-wrapper"
          >
            <table className="data-table matrix-table">
              <thead>
                <tr>
                  <th scope="col">站点</th>
                  {sources.map((source) => (
                    <th key={source.id} scope="col" className="col-center">
                      <div>{formatSourceDisplay(source)}</div>
                    </th>
                  ))}
                  <th scope="col" className="col-right">
                    保存变更
                  </th>
                </tr>
              </thead>
              <tbody>
                {sites.map((site) => {
                  const dirty = isSiteDirty(site);
                  const draft = drafts[site.id] ?? site.grants;
                  return (
                    <tr key={site.id} className={dirty ? "is-dirty-row" : undefined}>
                      <th scope="row" className="sticky-col">
                        <button
                          type="button"
                          className="row-title-btn"
                          onClick={() => onOpenSite(site.id)}
                        >
                          <span className="row-title-text">
                            {formatSiteOptionLabel(site, sites)}
                          </span>
                          <span className="mono-xs muted">
                            {isRevisionSynced(site) ? "已同步" : "待同步"}
                          </span>
                        </button>
                      </th>
                      {sources.map((source) => {
                        const checked = draft.includes(source.id);
                        return (
                          <td
                            key={source.id}
                            data-label={formatSourceDisplay(source)}
                            className="col-center"
                          >
                            <label className="matrix-check">
                              <input
                                type="checkbox"
                                checked={checked}
                                disabled={busy}
                                aria-label={`允许站点 ${site.name} 拉取 ${formatSourceDisplay(source)}`}
                                onChange={() => toggleCell(site, source.id)}
                              />
                              <span className="matrix-mobile-label">
                                {formatSourceDisplay(source)}
                              </span>
                            </label>
                          </td>
                        );
                      })}
                      <td data-label="保存变更" className="col-right">
                        <div className="inline-actions">
                          {dirty ? (
                            <>
                              <button
                                type="button"
                                className="btn secondary btn-sm"
                                disabled={busy}
                                onClick={() =>
                                  setDrafts((prev) => ({
                                    ...prev,
                                    [site.id]: [...site.grants],
                                  }))
                                }
                              >
                                重置
                              </button>
                              <button
                                type="button"
                                className="btn primary btn-sm"
                                disabled={busy}
                                onClick={() =>
                                  void onSaveSiteGrants(
                                    site.id,
                                    [...new Set(draft)].sort(),
                                  )
                                }
                              >
                                保存
                              </button>
                            </>
                          ) : (
                            <span className="mono-xs muted">已同步</span>
                          )}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : (
          <div className="empty-state">
            <p className="muted">
              {sites.length === 0
                ? "请先接入至少一个纳管站点后再分配订阅权限。"
                : "请先在上方添加至少一条订阅源后再配置站点授权矩阵。"}
            </p>
          </div>
        )}
      </section>
    </div>
  );
}

import { useMemo, useState } from "react";
import type { RemoteCommandKind } from "../../contracts.js";
import {
  classifySite,
  evaluateSiteSync,
  formatBps,
  formatMode,
  formatRelativeTime,
  hasSoftwareUpdate,
  hasUnadoptedLocalSubscriptions,
  heartbeatEnabledEgresses,
  isActiveVisibleSite,
  isMobileSite,
  rttTier,
  shouldShowSiteId,
  siteHealthLabel,
  siteMedianRtt,
  type FleetPolicy,
  type Site,
  type SiteFilter,
  type Source,
  type ViewMode,
} from "../api.js";
import {
  IconAlert,
  IconGrid,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconTable,
  PulseStrip,
  ThroughputSparkline,
} from "../charts.js";
import {
  loadPinnedRules,
  PINNED_RULES_STORAGE_KEY,
  SiteEgressCluster,
} from "../components/egress-cluster.js";
import type { InspectorTarget } from "../inspector.js";

export function OverviewView({
  sites,
  fleetPolicy,
  inspector,
  busy,
  onOpenSite,
  onConnectDevice,
  onDispatchAction,
  onDispatchFleetCheck,
  onRequestFleetUpgrade,
  onInspect,
}: {
  sites: Site[];
  fleetPolicy: FleetPolicy | null;
  inspector: InspectorTarget;
  busy: boolean;
  onOpenSite: (id: string) => void;
  onConnectDevice: () => void;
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
  const [showDormantMobile, setShowDormantMobile] = useState(false);
  const [pinnedRules, setPinnedRules] = useState<Record<string, string[]>>(() =>
    loadPinnedRules(),
  );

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

  const dormantMobileSites = useMemo(
    () => sites.filter((s) => isMobileSite(s) && !s.online),
    [sites],
  );
  const displayPool = useMemo(
    () => (showDormantMobile ? sites : sites.filter((s) => isActiveVisibleSite(s))),
    [sites, showDormantMobile],
  );

  const stats = useMemo(() => {
    let persistentCount = 0;
    let onlineCount = 0;
    let offlineCount = 0;
    let activeMobileCount = 0;
    let attentionCount = 0;
    let syncedCount = 0;
    let totalDownBps = 0;
    let totalUpBps = 0;
    let activeExits = 0;
    let measuredExits = 0;
    const rttList: number[] = [];
    const attentionSites: {
      site: Site;
      health: "attention" | "offline";
      reasons: string[];
    }[] = [];
    const unadoptedSites: Site[] = [];
    const upgradableSites: Site[] = [];
    let checkingAnyUpdate = false;
    let upgradingAnySite = false;

    for (const site of sites) {
      const isMobile = isMobileSite(site);
      const classified = classifySite(site, fleetPolicy);
      const sync = evaluateSiteSync(site, fleetPolicy);
      if (isMobile) {
        if (site.online) activeMobileCount += 1;
      } else {
        persistentCount += 1;
        if (sync.synced) syncedCount += 1;
        if (site.online) onlineCount += 1;
        else if (site.snapshot) offlineCount += 1;
      }
      if (classified.health === "attention" || classified.health === "offline") {
        attentionCount += 1;
        attentionSites.push({
          site,
          health: classified.health,
          reasons: classified.reasons,
        });
      }
      if (isActiveVisibleSite(site) && hasUnadoptedLocalSubscriptions(site)) {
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
        hasSoftwareUpdate(
          latest?.software_version,
          latest?.available_software_version,
        )
      ) {
        upgradableSites.push(site);
      }
      if (site.online && latest) {
        totalDownBps += latest.traffic.download_bps ?? 0;
        totalUpBps += latest.traffic.upload_bps ?? 0;
      }
      if (latest && (!isMobile || site.online)) {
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

    return {
      persistentCount,
      onlineCount,
      offlineCount,
      activeMobileCount,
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
  }, [sites, fleetPolicy]);

  const filteredSites = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return displayPool.filter((site) => {
      const { health } = classifySite(site, fleetPolicy);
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
  }, [displayPool, fleetPolicy, filter, search]);

  return (
    <div className="page-stack">
      <div className="page-header">
        <div>
          <h1>站点总览</h1>
          <p className="muted">
            实时监控全部网关在线状态、当前出口路径与吞吐延迟，点击任意出口胶囊即可在右侧并排微调选路。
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
            <span>{stats.checkingAnyUpdate ? "正在检查…" : "检查软件更新"}</span>
          </button>
          {(stats.upgradableSites.length > 0 || stats.upgradingAnySite) && (
            <button
              type="button"
              className="btn primary"
              disabled={busy || stats.upgradableSites.length === 0}
              onClick={() => onRequestFleetUpgrade(stats.upgradableSites)}
            >
              <IconRefresh
                spinning={stats.upgradingAnySite && stats.upgradableSites.length === 0}
              />
              <span>
                {stats.upgradableSites.length > 0
                  ? `一键升级站点（${stats.upgradableSites.length}）`
                  : "站点升级中…"}
              </span>
            </button>
          )}
          <button type="button" className="btn primary" onClick={onConnectDevice}>
            <IconPlus />
            <span>接入新站点</span>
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
          .map(
            (item) =>
              item.display_name ||
              (item.alias ? `${item.name} · ${item.alias}` : item.name),
          )
          .join("、");
        return (
          <section
            key={site.id}
            className="adoption-banner"
            aria-label="本机订阅待导入云端"
          >
            <div className="adoption-copy">
              <strong>
                「{site.name}」检测到 {locals.length} 条本机订阅尚未纳入云端统一托管
              </strong>
              <p className="muted">
                {names}
                {locals.length > 3 ? ` 等共 ${locals.length} 项` : ""}
                {" · 导入后将自动加密入库并转为云端集中分发。"}
              </p>
            </div>
            <div className="header-actions">
              <button
                type="button"
                className="btn secondary btn-sm"
                onClick={() => onOpenSite(site.id)}
              >
                查看站点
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
                <span>{adopting ? "正在导入…" : "一键导入云端"}</span>
              </button>
            </div>
          </section>
        );
      })}

      <section className="kpi-strip" aria-label="全网站点汇总指标">
        <div className="kpi-cell">
          <span className="kpi-label">在线网关</span>
          <strong className="kpi-value tabular">
            {stats.onlineCount} / {stats.persistentCount}
          </strong>
          <span className="kpi-sub muted tabular">
            {stats.syncedCount} 台配置一致 · {stats.offlineCount} 台离线
            {stats.activeMobileCount > 0
              ? ` · ${stats.activeMobileCount} 台移动设备使用中`
              : ""}
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">实时总吞吐</span>
          <strong className="kpi-value tabular">
            ↓ {formatBps(stats.totalDownBps)}
          </strong>
          <span className="kpi-sub muted tabular">
            ↑ {formatBps(stats.totalUpBps)} 上行
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">出口中位延迟</span>
          <strong className="kpi-value tabular">
            {stats.medianRtt != null ? `${stats.medianRtt} ms` : "暂无采样"}
          </strong>
          <span className="kpi-sub muted tabular">
            {stats.measuredExits} / {stats.activeExits} 个启用出口已测速
          </span>
        </div>
        <button
          type="button"
          className={
            stats.attentionCount > 0
              ? "kpi-cell kpi-cell-btn is-alert"
              : "kpi-cell kpi-cell-btn"
          }
          onClick={() =>
            setFilter((prev) =>
              stats.attentionCount > 0 && prev !== "attention"
                ? "attention"
                : "all",
            )
          }
        >
          <span className="kpi-label">告警与更新</span>
          <strong className="kpi-value tabular">
            {stats.attentionCount > 0
              ? `${stats.attentionCount} 台需关注`
              : "运行健康"}
          </strong>
          <span className="kpi-sub muted tabular">
            {stats.upgradableSites.length > 0
              ? `${stats.upgradableSites.length} 台有可用软件更新`
              : fleetPolicy
                ? `统一策略 v${fleetPolicy.revision} 生效中`
                : "尚无待处理告警"}
          </span>
        </button>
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
                      health === "offline"
                        ? "status-dot is-offline"
                        : "status-dot is-warn"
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
                  进入控制台
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      <section className="panel" aria-labelledby="sites-directory-heading">
        <div className="panel-toolbar">
          <div className="panel-title-group">
            <h2 id="sites-directory-heading">网关站点目录</h2>
            <span className="count-badge tabular">{filteredSites.length}</span>
          </div>
          <div className="toolbar-controls">
            <div className="filter-pills" role="group" aria-label="按站点状态筛选">
              {(["all", "online", "attention", "offline"] as SiteFilter[]).map(
                (key) => (
                  <button
                    key={key}
                    type="button"
                    className={
                      filter === key ? "pill-btn is-active" : "pill-btn"
                    }
                    aria-pressed={filter === key}
                    onClick={() => setFilter(key)}
                  >
                    {key === "all" ? "全部" : siteHealthLabel(key)}
                  </button>
                ),
              )}
            </div>
            {dormantMobileSites.length > 0 && (
              <button
                type="button"
                className={showDormantMobile ? "pill-btn is-active" : "pill-btn"}
                aria-pressed={showDormantMobile}
                onClick={() => setShowDormantMobile((prev) => !prev)}
              >
                {showDormantMobile
                  ? `隐藏休眠移动设备 (${dormantMobileSites.length})`
                  : `显示休眠移动设备 (${dormantMobileSites.length})`}
              </button>
            )}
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
                placeholder="筛选站点、地区、节点或订阅…"
              />
            </div>
            <div className="view-switch" role="group" aria-label="视图切换">
              <button
                type="button"
                className={
                  viewMode === "table" ? "seg-btn is-active" : "seg-btn"
                }
                aria-pressed={viewMode === "table"}
                onClick={() => setViewMode("table")}
                title="表格视图"
              >
                <IconTable />
                <span>表格</span>
              </button>
              <button
                type="button"
                className={
                  viewMode === "cards" ? "seg-btn is-active" : "seg-btn"
                }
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
            <h3>尚未接入任何网关站点</h3>
            <p className="muted">
              在 OpenWrt 路由器管理界面中使用您的 OPL Cloud 通行证账号一键配对，即可将路由器纳入统一视图。
            </p>
            <button
              type="button"
              className="btn primary"
              onClick={onConnectDevice}
            >
              <IconPlus />
              <span>接入第一台网关</span>
            </button>
          </div>
        ) : filteredSites.length === 0 ? (
          !showDormantMobile &&
          dormantMobileSites.length > 0 &&
          displayPool.length === 0 ? (
            <div className="empty-state">
              <h3>当前无在线或常驻网关</h3>
              <p className="muted">
                已有 {dormantMobileSites.length} 台已授权移动设备处于休眠状态，将在启用隧道或同步时自动显示。
              </p>
              <button
                type="button"
                className="btn secondary"
                onClick={() => setShowDormantMobile(true)}
              >
                显示休眠移动设备 ({dormantMobileSites.length})
              </button>
            </div>
          ) : (
            <div className="empty-state">
              <h3>没有符合筛选条件的站点</h3>
              <p className="muted">可清空搜索词或切换状态筛选标签查看全部网关。</p>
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
          )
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
                  <th scope="col">网关站点</th>
                  <th scope="col">在线状态</th>
                  <th scope="col">当前出口与分流</th>
                  <th scope="col">中位延迟</th>
                  <th scope="col">实时速率</th>
                  <th scope="col">配置与版本</th>
                  <th scope="col" className="col-right">
                    操作
                  </th>
                </tr>
              </thead>
              <tbody>
                {filteredSites.map((site) => {
                  const { health } = classifySite(site, fleetPolicy);
                  const sync = evaluateSiteSync(site, fleetPolicy);
                  const latest = site.snapshot?.latest;
                  const median = siteMedianRtt(site);
                  const tier = rttTier(median ?? undefined);
                  const siteInspected =
                    inspector?.kind === "exit" && inspector.siteId === site.id;

                  return (
                    <tr
                      key={site.id}
                      className={siteInspected ? "is-inspected" : undefined}
                    >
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
                        {isMobileSite(site) && (
                          <span className="exit-chip">移动设备</span>
                        )}
                      </th>
                      <td data-label="在线状态">
                        <span className={`status-pill is-${health}`}>
                          <span
                            className={`status-dot is-${health}`}
                            aria-hidden="true"
                          />
                          <span>{siteHealthLabel(health)}</span>
                        </span>
                        <div className="cell-sub muted mono-xs">
                          {site.snapshot
                            ? `${formatMode(latest?.mode)} · ${formatRelativeTime(site.snapshot.last_seen_at)}`
                            : "等待首次上报"}
                        </div>
                      </td>
                      <td data-label="当前出口与分流">
                        <SiteEgressCluster
                          site={site}
                          pinnedIds={pinnedRules[site.id] ?? []}
                          inspector={inspector}
                          onTogglePin={togglePinRule}
                          onInspect={onInspect}
                        />
                      </td>
                      <td data-label="中位延迟">
                        {median != null ? (
                          <span className={`rtt-pill is-${tier} tabular`}>
                            {median} ms
                          </span>
                        ) : (
                          <span className="muted tabular">—</span>
                        )}
                      </td>
                      <td data-label="实时速率">
                        <div className="rate-spark-cell">
                          <div className="tabular mono-xs rate-lines">
                            <div>↓ {formatBps(latest?.traffic.download_bps)}</div>
                            <div className="muted">
                              ↑ {formatBps(latest?.traffic.upload_bps)}
                            </div>
                          </div>
                          <ThroughputSparkline
                            points={site.snapshot?.trend ?? []}
                            label={`${site.name} 吞吐趋势图`}
                          />
                        </div>
                      </td>
                      <td data-label="配置与版本">
                        <div className="inline-actions">
                          <span
                            className={
                              sync.tone === "synced"
                                ? "rev-pill is-synced"
                                : "rev-pill is-pending"
                            }
                            title={sync.summary}
                          >
                            {sync.label}
                          </span>
                          {latest?.software_version && (
                            <code className="mono-pill">
                              v{latest.software_version.replace(/^v/, "")}
                            </code>
                          )}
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
                            )}
                        </div>
                        <div className="cell-sub muted mono-xs">
                          {sync.summary}
                        </div>
                      </td>
                      <td data-label="操作" className="col-right">
                        <button
                          type="button"
                          className="btn secondary btn-sm"
                          onClick={() => onOpenSite(site.id)}
                        >
                          管理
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
              const { health, reasons } = classifySite(site, fleetPolicy);
              const sync = evaluateSiteSync(site, fleetPolicy);
              const latest = site.snapshot?.latest;
              const median = siteMedianRtt(site);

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
                      <div className="inline-actions">
                        {isMobileSite(site) && (
                          <span className="exit-chip">移动设备</span>
                        )}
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
                    </div>
                    <span className={`status-pill is-${health}`}>
                      <span
                        className={`status-dot is-${health}`}
                        aria-hidden="true"
                      />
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
                    inspector={inspector}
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
                      <dt>中位延迟</dt>
                      <dd>{median != null ? `${median} ms` : "—"}</dd>
                    </div>
                    <div>
                      <dt>运行模式</dt>
                      <dd>{formatMode(latest?.mode)}</dd>
                    </div>
                    <div>
                      <dt>配置同步</dt>
                      <dd>{sync.label}</dd>
                    </div>
                  </dl>

                  <footer className="site-card-foot">
                    <span className="mono-xs muted">
                      {reasons[0]} · 授权 {site.grants.length} 条订阅
                    </span>
                    <button
                      type="button"
                      className="btn secondary btn-sm"
                      onClick={() => onOpenSite(site.id)}
                    >
                      进入管理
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

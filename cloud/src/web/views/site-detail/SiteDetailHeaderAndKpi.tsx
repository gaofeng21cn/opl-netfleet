import type { Heartbeat, RemoteCommandKind } from "../../../contracts.js";
import {
  formatBps,
  formatBytes,
  formatDeviceClass,
  formatEvent,
  formatMode,
  formatRelativeTime,
  hasUnadoptedLocalSubscriptions,
  shouldShowSiteId,
  siteHealthLabel,
  type Site,
  type SiteHealth,
  type SiteSyncEvaluation,
} from "../../api.js";
import { IconEdit, IconRefresh } from "../../charts.js";

export function SiteDetailHeaderAndKpi({
  site,
  sites,
  latest,
  health,
  reasons,
  sync,
  busy,
  adopting,
  refreshing,
  selecting,
  checkingUpdate,
  applyingUpdate,
  softwareUpdateAvailable,
  configError,
  onClearConfigError,
  onRenameSite,
  onDispatchAction,
}: {
  site: Site;
  sites: Site[];
  latest: Heartbeat | undefined;
  health: SiteHealth;
  reasons: string[];
  sync: SiteSyncEvaluation;
  busy: boolean;
  adopting: boolean;
  refreshing: boolean;
  selecting: boolean;
  checkingUpdate: boolean;
  applyingUpdate: boolean;
  softwareUpdateAvailable: boolean;
  configError: string;
  onClearConfigError: () => void;
  onRenameSite: (site: Site) => void;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
}) {
  return (
    <>
      <div className="page-header">
        <div className="detail-title-wrap">
          <div className="detail-title-row">
            <span className={`status-dot is-${health}`} aria-hidden="true" />
            <h1>{site.name}</h1>
            <button
              type="button"
              className="title-rename-btn"
              disabled={busy}
              aria-label={`编辑站点 ${site.name}`}
              title="编辑站点名称与设备类型"
              onClick={() => onRenameSite(site)}
            >
              <IconEdit />
              <span>编辑站点</span>
            </button>
            {(site.device_class === "mobile" || site.device_class === "desktop") && (
              <span className="exit-chip">
                {formatDeviceClass(site.device_class)}
              </span>
            )}
            {shouldShowSiteId(site, sites) && (
              <code className="mono-pill">{site.id}</code>
            )}
            {latest?.software_version && (
              <code className="mono-pill">
                v{latest.software_version.replace(/^v/, "")}
              </code>
            )}
            <span className={`status-pill is-${health}`}>
              {siteHealthLabel(health)}
            </span>
            {latest?.upgrade_state === "running" && (
              <span className="poll-pill is-burst">软件升级中</span>
            )}
            {(site.pending_commands?.length ?? 0) > 0 && (
              <span className="poll-pill is-burst tabular">
                {site.pending_commands?.length} 项指令执行中
              </span>
            )}
          </div>
          <p className="muted">
            {formatMode(latest?.mode)} ·{" "}
            {latest?.managed_subscriptions_mode === "cloud"
              ? "云端统一托管订阅"
              : "本机独立订阅"}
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
                  : `升级至 v${latest.available_software_version.replace(/^v/, "")}`}
              </span>
            </button>
          )}
          <button
            type="button"
            className="btn secondary"
            disabled={busy || checkingUpdate}
            onClick={() =>
              void onDispatchAction(site.id, "check_software_update")
            }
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
            <span>{selecting ? "测速中…" : "重新测速选优"}</span>
          </button>
          <button
            type="button"
            className="btn secondary"
            disabled={busy || refreshing}
            onClick={() =>
              void onDispatchAction(site.id, "refresh_subscriptions")
            }
          >
            <IconRefresh spinning={refreshing} />
            <span>{refreshing ? "刷新中…" : "刷新订阅"}</span>
          </button>
        </div>
      </div>

      {hasUnadoptedLocalSubscriptions(site) && (
        <section className="adoption-banner" aria-label="本机订阅导入提示">
          <div className="adoption-copy">
            <strong>
              检测到本机有 {latest?.local_subscriptions?.length ?? 0} 条未统一托管的本地订阅
            </strong>
            <p className="muted">
              {(latest?.local_subscriptions ?? [])
                .map(
                  (s) =>
                    s.display_name ||
                    (s.alias ? `${s.name} · ${s.alias}` : s.name),
                )
                .join("、")}
              {" · 一键导入后将自动加密进入云端订阅池并完成主备接管。"}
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
            <span>{adopting ? "导入中…" : "一键导入云端"}</span>
          </button>
        </section>
      )}

      {configError && (
        <div className="callout is-danger" role="alert">
          <span>{configError}</span>
          <button
            type="button"
            className="btn-inline-link"
            onClick={onClearConfigError}
          >
            关闭
          </button>
        </div>
      )}

      <section className="kpi-strip is-compact" aria-label="站点实时运行指标">
        <div className="kpi-cell">
          <span className="kpi-label">最近心跳</span>
          <strong className="kpi-value-sm tabular">
            {formatRelativeTime(site.snapshot?.last_seen_at)}
          </strong>
          <span className="kpi-sub muted mono-xs">
            {formatMode(latest?.mode)}
          </span>
        </div>
        <div className="kpi-cell">
          <span className="kpi-label">配置同步状态</span>
          <strong className="kpi-value-sm">{sync.label}</strong>
          <span className="kpi-sub muted mono-xs">{sync.summary}</span>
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

    </>
  );
}

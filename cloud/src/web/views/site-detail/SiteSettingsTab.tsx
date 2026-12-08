import type { Heartbeat, RemoteCommandKind } from "../../../contracts.js";
import {
  formatCommandKind,
  formatMode,
  formatReceiptTime,
  type FleetPolicy,
  type Site,
} from "../../api.js";
import { IconAlert, IconRefresh, IconSliders } from "../../charts.js";
import { DurationField } from "../../components/form-controls.js";

export type AutomationDraft = {
  enabled: boolean;
  selection_interval_seconds: number;
  subscription_refresh_enabled: boolean;
  subscription_refresh_interval_seconds: number;
};

export function SiteSettingsTab({
  site,
  latest,
  fleetPolicy,
  draftMode,
  savedMode,
  allowOfflineDisconnect,
  draftAutomation,
  localAutoOverride,
  autoLockedByPolicy,
  checkingUpdate,
  applyingUpdate,
  softwareUpdateAvailable,
  busy,
  onSelectMode,
  onAllowOfflineDisconnectChange,
  onSetLocalAutoOverride,
  onDiscardAutoOverride,
  onUpdateAutomation,
  onDispatchAction,
  onOpenPolicy,
}: {
  site: Site;
  latest: Heartbeat | undefined;
  fleetPolicy: FleetPolicy | null;
  draftMode: "netfleet" | "mihomo" | "openwrt";
  savedMode: "netfleet" | "mihomo" | "openwrt";
  allowOfflineDisconnect: boolean;
  draftAutomation: AutomationDraft;
  localAutoOverride: boolean;
  autoLockedByPolicy: boolean;
  checkingUpdate: boolean;
  applyingUpdate: boolean;
  softwareUpdateAvailable: boolean;
  busy: boolean;
  onSelectMode: (mode: "netfleet" | "mihomo" | "openwrt") => void;
  onAllowOfflineDisconnectChange: (checked: boolean) => void;
  onSetLocalAutoOverride: (next: boolean) => void;
  onDiscardAutoOverride: () => void;
  onUpdateAutomation: (patch: Partial<AutomationDraft>) => void;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onOpenPolicy: () => void;
}) {
  return (
            <div className="detail-stack">
              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <h3>网络运行模式（防失联自动回滚保护）</h3>
                    <p className="muted">
                      切换至原生 Mihomo 或 OpenWrt 直通时，路由器将在 15 秒内校验云端连通性，若失联则自动回滚至原运行模式。
                    </p>
                  </div>
                </div>
                <div
                  className="segmented-group"
                  role="group"
                  aria-label="选择运行模式"
                >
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
                      className={
                        draftMode === val ? "seg-btn is-active" : "seg-btn"
                      }
                      aria-pressed={draftMode === val}
                      onClick={() => onSelectMode(val)}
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
                        onAllowOfflineDisconnectChange(event.target.checked)
                      }
                    />
                    <span>
                      允许切换后离线（仅当确认脱离代理后云端不可达、且需要强制解除托管时勾选）
                    </span>
                  </label>
                )}
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <div className="subpanel-title-row">
                      <h3>自动化测速与订阅更新周期</h3>
                      {fleetPolicy && (
                        <span
                          className={
                            localAutoOverride
                              ? "rev-pill is-pending"
                              : "rev-pill is-synced"
                          }
                        >
                          {localAutoOverride
                            ? "本机临时覆盖"
                            : `继承自统一策略 v${fleetPolicy.revision}`}
                        </span>
                      )}
                    </div>
                    <p className="muted">
                      {fleetPolicy && !localAutoOverride
                        ? "当前周期参数继承自「统一策略」。如需仅在本网关临时调整调度频率，可开启本机临时覆盖。"
                        : "调整后台自动测速选优与定时拉取上游订阅的调度周期，修改后点击底部「应用变更」下发。"}
                    </p>
                  </div>
                  {fleetPolicy && (
                    <div className="inline-actions">
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        onClick={onOpenPolicy}
                      >
                        前往统一策略
                      </button>
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        onClick={() => {
                          if (localAutoOverride) {
                            onDiscardAutoOverride();
                          } else {
                            onSetLocalAutoOverride(true);
                          }
                        }}
                      >
                        <IconSliders />
                        <span>
                          {localAutoOverride
                            ? "恢复继承统一策略"
                            : "开启本机临时覆盖"}
                        </span>
                      </button>
                    </div>
                  )}
                </div>

                <div className="form-grid-2">
                  <label className="check-field">
                    <input
                      type="checkbox"
                      disabled={autoLockedByPolicy}
                      checked={draftAutomation.enabled}
                      onChange={(event) => onUpdateAutomation({ enabled: event.target.checked })}
                    />
                    <span>启用后台自动测速选优</span>
                  </label>
                  <label className="check-field">
                    <input
                      type="checkbox"
                      disabled={autoLockedByPolicy}
                      checked={draftAutomation.subscription_refresh_enabled}
                      onChange={(event) => onUpdateAutomation({ subscription_refresh_enabled: event.target.checked })}
                    />
                    <span>启用定时自动刷新订阅</span>
                  </label>

                  <DurationField
                    id="auto-sel-interval"
                    label="自动测速选优周期"
                    seconds={draftAutomation.selection_interval_seconds}
                    minSeconds={300}
                    maxSeconds={86400}
                    disabled={autoLockedByPolicy}
                    presets={[
                      [900, "15 分钟"],
                      [1800, "30 分钟"],
                      [3600, "1 小时"],
                      [7200, "2 小时"],
                    ]}
                    allowedUnits={["minutes", "hours"]}
                    onChange={(secs) => onUpdateAutomation({ selection_interval_seconds: secs })}
                  />

                  <DurationField
                    id="auto-sub-interval"
                    label="上游订阅刷新周期"
                    seconds={
                      draftAutomation.subscription_refresh_interval_seconds
                    }
                    minSeconds={3600}
                    maxSeconds={604800}
                    disabled={autoLockedByPolicy}
                    presets={[
                      [21600, "6 小时"],
                      [43200, "12 小时"],
                      [86400, "1 天"],
                      [259200, "3 天"],
                    ]}
                    allowedUnits={["hours", "days"]}
                    onChange={(secs) => onUpdateAutomation({ subscription_refresh_interval_seconds: secs })}
                  />
                </div>
              </div>

              <div className="subpanel">
                <div className="subpanel-head">
                  <h3>远程指令队列与执行回执</h3>
                  <span className="mono-xs muted tabular">
                    队列中 {site.pending_commands?.length ?? 0} · 最近回执{" "}
                    {site.command_receipts?.length ?? 0}
                  </span>
                </div>
                {(site.pending_commands?.length ?? 0) > 0 && (
                  <ul className="receipt-list">
                    {(site.pending_commands ?? []).map((cmd) => (
                      <li key={cmd.id} className="receipt-row is-pending">
                        <span
                          className="status-dot is-warn"
                          aria-hidden="true"
                        />
                        <strong>{formatCommandKind(cmd.kind)}</strong>
                        <span className="muted mono-xs">等待路由器拉取执行</span>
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
                          {receipt.ok
                            ? "已执行生效"
                            : `执行失败 · ${receipt.error || "unknown"}`}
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
  );
}

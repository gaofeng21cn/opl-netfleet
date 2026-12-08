import type { Heartbeat, RemoteCommandKind, Trend } from "../../../contracts.js";
import {
  effectiveEgressQualification,
  egressAvailableRegions,
  formatBytes,
  formatEgressDataPath,
  formatQualification,
  formatRegionName,
  formatRemainingTTL,
  formatRouteState,
  formatUserMode,
  heartbeatDisabledEgresses,
  heartbeatEgresses,
  heartbeatEnabledEgresses,
  rttTier,
  sanitizeNodeName,
  type HeartbeatServiceCard,
  type Site,
} from "../../api.js";
import {
  IconRefresh,
  IconSliders,
  PulseStrip,
  QuotaProgressSvg,
  RttBarChart,
  ServiceRuleGlyph,
  ThroughputAreaChart,
} from "../../charts.js";
import type { InspectorTarget } from "../../inspector.js";

export type MergedSiteQuota = {
  provider: string;
  provider_name: string;
  reported: boolean;
  remaining_bytes?: number;
  total_bytes?: number;
};

export function SiteExitsTab({
  site,
  latest,
  trend,
  busy,
  selecting,
  pendingExitId,
  inspector,
  siteServiceCards,
  directFoldedCards,
  directActiveCards,
  overseasFoldedCards,
  overseasDirectOverrideCards,
  cardByEgressId,
  mergedQuotas,
  onOpenQuickCard,
  onImmediateExitChange,
  onDispatchAction,
  onOpenPolicy,
  onInspect,
}: {
  site: Site;
  latest: Heartbeat | undefined;
  trend: Trend[];
  busy: boolean;
  selecting: boolean;
  pendingExitId: string | null;
  inspector: InspectorTarget;
  siteServiceCards: HeartbeatServiceCard[];
  directFoldedCards: HeartbeatServiceCard[];
  directActiveCards: HeartbeatServiceCard[];
  overseasFoldedCards: HeartbeatServiceCard[];
  overseasDirectOverrideCards: HeartbeatServiceCard[];
  cardByEgressId: Map<string, HeartbeatServiceCard>;
  mergedQuotas: MergedSiteQuota[];
  onOpenQuickCard: (card: HeartbeatServiceCard) => void;
  onImmediateExitChange: (egressId: string, rawValue: string) => Promise<void>;
  onDispatchAction: (
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ) => Promise<boolean>;
  onOpenPolicy: () => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  return (
            <div className="detail-stack">
              <div
                className="direct-trunk-group"
                role="region"
                aria-label="默认直连通道与下属业务"
              >
                <div className="direct-trunk-strip">
                  <div className="direct-trunk-left">
                    <strong>默认直连</strong>
                    <span className="trunk-pill-badge is-neutral">
                      不经代理 · WAN 直通
                    </span>
                  </div>
                  <div className="trunk-tag-list">
                    <span className="exit-chip" title="系统防失联护栏">
                      国内域名 / IP
                    </span>
                    <span className="exit-chip" title="系统防失联护栏">
                      局域网私有网段
                    </span>
                    <span className="exit-chip" title="系统防失联护栏">
                      Tailscale 组网直连
                    </span>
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
                        title={`点击将「${card.display_name || card.id}」临时借道海外或调整策略`}
                        onClick={() => onOpenQuickCard(card)}
                      >
                        <span>{card.display_name || card.id}</span>
                        <span className="muted mono-xs">▾</span>
                      </button>
                    ))}
                  </div>
                  <span className="status-pill is-online">
                    <span className="status-dot is-online" aria-hidden="true" />
                    <span>直通正常</span>
                  </span>
                </div>

                {directActiveCards.length > 0 && (
                  <div className="direct-subcards-nested">
                    {directActiveCards.map((card) => {
                      const regionLabel =
                        card.region_name || card.region_id
                          ? formatRegionName(card.region_name, card.region_id)
                          : card.manual_region_id
                            ? formatRegionName(undefined, card.manual_region_id)
                            : "海外自动选优";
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
                                限时借道 ·{" "}
                                {formatRemainingTTL(
                                  card.remaining_seconds,
                                  card.expires_at,
                                )}
                              </span>
                            ) : (
                              <span className="trunk-pill-badge is-accent">
                                常驻走海外
                              </span>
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
                              onClick={() => onOpenQuickCard(card)}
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
                      <h3 id="exits-table-heading">海外代理总出口与独立分流业务</h3>
                      <span className="count-badge tabular">
                        {heartbeatEnabledEgresses(latest).length}
                      </span>
                    </div>
                    <p className="muted">
                      右侧「选路切换」与点击胶囊调整均为即时下发生效；需要长期调整全网业务开关可前往{" "}
                      <button
                        type="button"
                        className="btn-inline-link"
                        onClick={onOpenPolicy}
                      >
                        统一策略
                      </button>
                      。
                    </p>
                  </div>
                </div>
                {overseasFoldedCards.length > 0 && (
                  <div className="direct-trunk-strip is-subtle">
                    <span className="mono-xs muted">
                      跟随海外加速总出口（点击可单独切区或临时直连）：
                    </span>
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
                          title={`点击调整「${card.display_name || card.id}」单站选路`}
                          onClick={() => onOpenQuickCard(card)}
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
                        临时强制直连 ·{" "}
                        {formatRemainingTTL(card.remaining_seconds, card.expires_at)}
                      </span>
                    </div>
                    <div className="inline-actions">
                      <button
                        type="button"
                        className="btn secondary btn-sm"
                        disabled={busy}
                        onClick={() => onOpenQuickCard(card)}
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
                        恢复海外加速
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
                          <th scope="col">出口 / 业务</th>
                          <th scope="col">当前地区与订阅</th>
                          <th scope="col">命中节点</th>
                          <th scope="col">实测延迟</th>
                          <th scope="col">准入资格</th>
                          <th scope="col" className="col-right">
                            即时选路切换
                          </th>
                        </tr>
                      </thead>
                      <tbody>
                        {heartbeatEnabledEgresses(latest).map((cap) => {
                          const isTrunk = cap.id === "overseas";
                          const linkedCard = !isTrunk
                            ? cardByEgressId.get(cap.id)
                            : undefined;
                          const isTemp = Boolean(
                            cap.temporary || linkedCard?.temporary,
                          );
                          const tier = rttTier(cap.rtt_ms);
                          const selectVal =
                            cap.user_mode === "manual_region" && cap.region
                              ? `region:${cap.region}`
                              : "automatic";
                          const regionOpts = egressAvailableRegions(cap, latest);
                          const usableRegions = regionOpts.filter(
                            (r) => r.available_count == null || r.available_count > 0,
                          );
                          const emptyRegions = regionOpts.filter(
                            (r) => r.available_count === 0,
                          );
                          const egQual = effectiveEgressQualification(cap, latest);
                          const isInspected =
                            inspector?.kind === "exit" &&
                            inspector.siteId === site.id &&
                            inspector.egressId === cap.id;
                          const rowClasses = [
                            isTrunk ? "egress-row-trunk" : "",
                            isTemp ? "egress-row-temporary" : "",
                            isInspected ? "is-inspected" : "",
                          ]
                            .filter(Boolean)
                            .join(" ");

                          return (
                            <tr
                              key={cap.id}
                              className={rowClasses || undefined}
                            >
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
                                  <span className="row-title-inline">
                                    <span>
                                      {isTrunk
                                        ? cap.name || cap.id
                                        : `↳ ${cap.name || cap.id}`}
                                    </span>
                                    {isTrunk && (
                                      <span className="trunk-pill-badge is-accent">
                                        默认代理总出口
                                      </span>
                                    )}
                                    {isTemp && (
                                      <span className="ttl-pill-badge">
                                        {formatRemainingTTL(
                                          linkedCard?.remaining_seconds,
                                          linkedCard?.expires_at ?? cap.expires_at,
                                        )}
                                      </span>
                                    )}
                                  </span>
                                  <span className="mono-xs muted">
                                    {formatUserMode(cap.user_mode)} ·{" "}
                                    {formatEgressDataPath(cap, latest)}
                                  </span>
                                </button>
                              </th>
                              <td data-label="当前地区与订阅" className="nowrap-cell">
                                <div>
                                  {cap.region_name || cap.region ? (
                                    <strong>
                                      {formatRegionName(cap.region_name, cap.region)}
                                    </strong>
                                  ) : (
                                    <span className="muted">—</span>
                                  )}
                                </div>
                                <div className="cell-sub mono-xs muted">
                                  {cap.provider_name || cap.provider || "—"}
                                </div>
                              </td>
                              <td data-label="命中节点">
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
                                  <span className="muted" title="当前暂无延迟采样">
                                    —
                                  </span>
                                )}
                              </td>
                              <td data-label="准入资格" className="nowrap-cell">
                                <span className="exit-chip">
                                  {formatQualification(egQual?.state)}
                                </span>
                              </td>
                              <td data-label="即时选路切换" className="col-right">
                                <div className="inline-actions justify-end">
                                  {pendingExitId === cap.id && (
                                    <IconRefresh spinning />
                                  )}
                                  <select
                                    aria-label={`即时切换 ${cap.name || cap.id} 出口地区`}
                                    className="compact-select"
                                    value={selectVal}
                                    disabled={busy || pendingExitId === cap.id}
                                    onChange={(event) => {
                                      void onImmediateExitChange(
                                        cap.id,
                                        event.target.value,
                                      );
                                    }}
                                  >
                                    <option value="automatic">自动选优</option>
                                    {usableRegions.length > 0 && (
                                      <optgroup label="锁定指定地区（立即生效）">
                                        {usableRegions.map((r) => (
                                          <option key={r.id} value={`region:${r.id}`}>
                                            锁定：{formatRegionName(r.name, r.id)}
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
                                            锁定：{formatRegionName(r.name, r.id)}（无节点）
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
                                      title="调整业务激活方式或限时时长"
                                      onClick={() => onOpenQuickCard(linkedCard)}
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
                                        void onDispatchAction(
                                          site.id,
                                          "service_card_set",
                                          {
                                            id: linkedCard.id,
                                            activation: "follow_trunk",
                                            reconnect: true,
                                          },
                                        )
                                      }
                                    >
                                      {linkedCard.base_trunk === "direct"
                                        ? "恢复直连"
                                        : "恢复跟随"}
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
                  <details className="advanced-box">
                    <summary>
                      <span>
                        查看全部业务分流归属与实际路径对照表（{siteServiceCards.length} 项）
                      </span>
                    </summary>
                    <div className="advanced-body no-padding">
                      <div className="table-wrapper">
                        <table className="data-table is-compact">
                          <thead>
                            <tr>
                              <th scope="col">业务名称</th>
                              <th scope="col">默认归属</th>
                              <th scope="col">当前分流方式</th>
                              <th scope="col">实际出口</th>
                              <th scope="col">准入资格</th>
                              <th scope="col" className="col-right">
                                操作
                              </th>
                            </tr>
                          </thead>
                          <tbody>
                            {siteServiceCards.map((card) => {
                              const egresses = heartbeatEgresses(latest);
                              const selectedId =
                                card.selected_egress_id ?? card.egress_id;
                              const selectedEgress = selectedId
                                ? egresses.find((eg) => eg.id === selectedId)
                                : undefined;
                              const actualPath =
                                card.target_mode === "direct" ||
                                selectedId === "direct" ||
                                (card.activation === "follow_trunk" &&
                                  card.base_trunk === "direct")
                                  ? "默认直连"
                                  : selectedEgress?.display_name ||
                                    selectedId ||
                                    "海外加速";
                              return (
                                <tr key={card.id}>
                                  <th scope="row">
                                    <span className="row-title-inline">
                                      <span>{card.display_name || card.id}</span>
                                      {card.is_custom && (
                                        <span className="trunk-pill-badge is-neutral">
                                          自建
                                        </span>
                                      )}
                                    </span>
                                  </th>
                                  <td>
                                    {card.base_trunk === "direct"
                                      ? "默认直连"
                                      : "海外加速"}
                                    {card.trunk_customized && (
                                      <span className="cell-sub mono-xs muted">
                                        已自定义默认归属
                                      </span>
                                    )}
                                  </td>
                                  <td>
                                    {card.activation === "temporary"
                                      ? `限时接管（${formatRemainingTTL(card.remaining_seconds, card.expires_at)}）`
                                      : card.activation === "permanent"
                                        ? "常驻独立选优"
                                        : "跟随默认归属"}
                                  </td>
                                  <td>
                                    {actualPath}
                                    {card.region_name && (
                                      <span className="cell-sub mono-xs muted">
                                        {formatRegionName(
                                          card.region_name,
                                          card.region_id,
                                        )}
                                      </span>
                                    )}
                                  </td>
                                  <td>
                                    {card.activation === "follow_trunk" ||
                                    actualPath === "默认直连"
                                      ? "无需独立探针"
                                      : formatQualification(
                                          card.qualification?.state,
                                        )}
                                  </td>
                                  <td className="col-right">
                                    <button
                                      type="button"
                                      className="btn secondary btn-sm"
                                      disabled={busy}
                                      onClick={() => onOpenQuickCard(card)}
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
                    </div>
                  </details>
                )}
              </div>

              <div className="chart-grid">
                <div className="subpanel">
                  <div className="subpanel-head">
                    <h3>吞吐速率趋势</h3>
                    <span className="mono-xs muted">近 24 小时采样</span>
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
                  <h3>本站点已授权订阅剩余流量</h3>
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
                                暂未返回流量数据
                              </span>
                            ) : quota.remaining_bytes === 0 ? (
                              <span className="quota-badge-warn">流量已耗尽</span>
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
                            <span className="mono-xs muted">该订阅未返回总额度</span>
                          ) : null}
                        </li>
                      );
                    })}
                  </ul>
                ) : (
                  <p className="muted-copy">该网关暂未上报上游订阅流量数据。</p>
                )}
              </div>
            </div>
  );
}

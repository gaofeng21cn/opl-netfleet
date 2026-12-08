import { useEffect, useRef, useState } from "react";
import {
  formatRegionName,
  formatRemainingTTL,
  formatRouteState,
  heartbeatDisabledEgresses,
  heartbeatEnabledEgresses,
  resolveSiteServiceCards,
  sanitizeNodeName,
  type Site,
} from "../api.js";
import { IconChevronDown, IconGlobe, IconPin, ServiceRuleGlyph } from "../charts.js";
import type { InspectorTarget } from "../inspector.js";

export const PINNED_RULES_STORAGE_KEY = "opl-netfleet-pinned-rules-v1";

export function loadPinnedRules(): Record<string, string[]> {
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

function compactNodeSuffix(
  regionDisplay: string | undefined,
  rawNode: string | undefined,
): string {
  const cleaned = sanitizeNodeName(rawNode);
  if (!cleaned) return "";
  // Strip leading regional indicator flag pairs so flag isn't duplicated right after regionDisplay
  const noFlag = cleaned.replace(/^(?:[\u{1F1E6}-\u{1F1FF}]{2}\s*)+/u, "").trim();
  if (!regionDisplay) return cleaned;
  const plainRegion = regionDisplay
    .replace(/^(?:[\u{1F1E6}-\u{1F1FF}]{2}\s*)+/u, "")
    .trim();
  if (plainRegion && noFlag.startsWith(`${plainRegion} `)) {
    return noFlag.slice(plainRegion.length).trim();
  }
  return noFlag || cleaned;
}

export function SiteEgressCluster({
  site,
  pinnedIds,
  inspector,
  onTogglePin,
  onInspect,
}: {
  site: Site;
  pinnedIds: string[];
  inspector?: InspectorTarget;
  onTogglePin: (siteId: string, egressId: string) => void;
  onInspect: (target: InspectorTarget) => void;
}) {
  const [open, setOpen] = useState(false);
  const wrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!open) return;
    const onPointerDown = (event: globalThis.MouseEvent) => {
      if (
        wrapRef.current &&
        event.target instanceof Node &&
        !wrapRef.current.contains(event.target)
      ) {
        setOpen(false);
      }
    };
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape") setOpen(false);
    };
    document.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  const latest = site.snapshot?.latest;
  const enabled = heartbeatEnabledEgresses(latest);
  const disabled = heartbeatDisabledEgresses(latest);
  const cards = resolveSiteServiceCards(latest);
  if (!enabled.length) return <span className="muted">—</span>;

  const overseas = enabled.find((c) => c.id === "overseas") ?? enabled[0];
  const specialEnabled = enabled.filter((c) => c.id !== overseas.id);
  const pinnedSet = new Set(pinnedIds);
  const pinnedSpecial = specialEnabled.filter((c) => pinnedSet.has(c.id));
  const unpinnedSpecial = specialEnabled.filter((c) => !pinnedSet.has(c.id));
  const totalCardCount = cards.length || specialEnabled.length + disabled.length;
  const foldedOverseasNames = cards
    .filter((c) => c.base_trunk === "overseas" && c.activation === "follow_trunk")
    .map((c) => c.display_name || c.id);

  const isInspected = (egressId: string) =>
    inspector?.kind === "exit" &&
    inspector.siteId === site.id &&
    inspector.egressId === egressId;

  const hasWarnSpecial = specialEnabled.some(
    (cap) =>
      cap.state === "fallback_degraded" ||
      cap.state === "direct_degraded" ||
      cap.state === "unavailable",
  );

  const overseasRegionLabel =
    overseas.region_name || overseas.region
      ? formatRegionName(overseas.region_name, overseas.region)
      : undefined;
  const overseasCompactNode = compactNodeSuffix(
    overseasRegionLabel,
    overseas.node_name,
  );

  return (
    <div className="egress-cluster">
      <button
        type="button"
        className={
          isInspected(overseas.id)
            ? "exit-trunk-chip is-selected"
            : "exit-trunk-chip"
        }
        title={`${overseas.name || overseas.id}（默认代理总出口）${overseas.node_name ? ` · ${sanitizeNodeName(overseas.node_name)}` : ""}`}
        onClick={() =>
          onInspect({ kind: "exit", siteId: site.id, egressId: overseas.id })
        }
      >
        <IconGlobe />
        <strong>{overseas.name || overseas.id}</strong>
        {overseasRegionLabel && (
          <span className="exit-chip-sep">· {overseasRegionLabel}</span>
        )}
        {overseasCompactNode && (
          <span className="muted exit-trunk-node">
            · {overseasCompactNode}
          </span>
        )}
      </button>

      {pinnedSpecial.map((cap) => {
        const capRegion =
          cap.region_name || cap.region
            ? formatRegionName(cap.region_name, cap.region)
            : undefined;
        return (
          <button
            key={cap.id}
            type="button"
            className={
              isInspected(cap.id)
                ? "exit-pinned-chip is-selected"
                : "exit-pinned-chip"
            }
            title={`${cap.name || cap.id}（已置顶${cap.temporary ? ` · ${formatRemainingTTL(undefined, cap.expires_at)}` : ""}）${cap.node_name ? ` · ${sanitizeNodeName(cap.node_name)}` : ""}`}
            onClick={() =>
              onInspect({ kind: "exit", siteId: site.id, egressId: cap.id })
            }
          >
            <ServiceRuleGlyph egressId={cap.id} name={cap.name} />
            <strong>{cap.name || cap.id}</strong>
            {cap.temporary && <span className="ttl-pill-badge">限时</span>}
            {capRegion && <span className="exit-chip-sep">· {capRegion}</span>}
          </button>
        );
      })}

      {(specialEnabled.length > 0 || disabled.length > 0 || cards.length > 0) && (
        <div
          ref={wrapRef}
          className="rule-cluster-wrap"
        >
          <button
            type="button"
            className={
              hasWarnSpecial
                ? "rule-summary-chip is-warn"
                : "rule-summary-chip"
            }
            aria-expanded={open}
            aria-label={`查看 ${site.name} 独立分流业务详情（${specialEnabled.length} 项）`}
            onClick={() => setOpen((prev) => !prev)}
          >
            <span
              className={
                hasWarnSpecial
                  ? "status-dot is-attention"
                  : specialEnabled.length > 0
                    ? "status-dot is-online"
                    : "status-dot is-neutral"
              }
              aria-hidden="true"
            />
            <span>
              {unpinnedSpecial.length > 0
                ? `${unpinnedSpecial
                    .slice(0, 2)
                    .map((c) => c.name || c.id)
                    .join(" / ")}${unpinnedSpecial.length > 2 ? ` +${unpinnedSpecial.length - 2}` : ""}`
                : specialEnabled.length > 0
                  ? `${specialEnabled.length} 项独立分流`
                  : "全部跟随总出口"}
            </span>
            <IconChevronDown />
          </button>

          {open && (
            <div
              className="rule-popover"
              role="dialog"
              aria-label={`${site.name} 业务分流详情`}
            >
              <div className="rule-popover-head">
                <strong>{site.name} · 独立分流业务</strong>
                <span className="mono-xs muted tabular">
                  {specialEnabled.length} / {totalCardCount} 项独立
                </span>
              </div>
              {specialEnabled.length > 0 ? (
                <ul className="rule-popover-list">
                  {specialEnabled.map((cap) => {
                    const isPinned = pinnedSet.has(cap.id);
                    const regionLabel =
                      cap.region_name || cap.region
                        ? formatRegionName(cap.region_name, cap.region)
                        : formatRouteState(cap.state);
                    const nodeLabel = compactNodeSuffix(
                      regionLabel,
                      cap.node_name || cap.node,
                    );
                    return (
                      <li key={cap.id} className="rule-popover-row">
                        <button
                          type="button"
                          className="rule-popover-main"
                          onClick={() => {
                            setOpen(false);
                            onInspect({
                              kind: "exit",
                              siteId: site.id,
                              egressId: cap.id,
                            });
                          }}
                        >
                          <ServiceRuleGlyph egressId={cap.id} name={cap.name} />
                          <span className="rule-popover-name">
                            {cap.name || cap.id}
                          </span>
                          {cap.temporary && (
                            <span className="ttl-pill-badge">
                              {formatRemainingTTL(undefined, cap.expires_at)}
                            </span>
                          )}
                          <span className="rule-popover-route">
                            → {regionLabel}
                            {nodeLabel ? ` · ${nodeLabel}` : ""}
                          </span>
                          {cap.rtt_ms != null && (
                            <span className="rule-popover-rtt tabular">
                              {cap.rtt_ms} ms
                            </span>
                          )}
                        </button>
                        <button
                          type="button"
                          className={
                            isPinned ? "rule-pin-btn is-pinned" : "rule-pin-btn"
                          }
                          title={
                            isPinned
                              ? "取消置顶"
                              : "置顶到站点列表行（最多 2 项）"
                          }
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
                <p className="mono-xs muted no-margin">
                  当前未启用独立分流业务，全部代理流量均跟随「海外加速」总出口。
                </p>
              )}
              {foldedOverseasNames.length > 0 && (
                <div className="rule-popover-foot mono-xs muted">
                  跟随海外加速：{foldedOverseasNames.slice(0, 8).join("、")}
                  {foldedOverseasNames.length > 8
                    ? ` 等 ${foldedOverseasNames.length} 项`
                    : ""}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}

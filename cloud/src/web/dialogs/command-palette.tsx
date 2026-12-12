import { useEffect, useMemo, useRef, useState } from "react";
import {
  classifySite,
  evaluateSiteSync,
  formatBillingLabel,
  formatMobileTopologySummary,
  formatSeatSummary,
  formatSiteOptionLabel,
  formatSourceDisplay,
  siteHealthLabel,
  type FleetPolicy,
  type PublicMobileBundle,
  type Site,
  type Source,
  type ThemeMode,
} from "../api.js";
import { IconSearch } from "../charts.js";
import { ModalDialog } from "./modal-base.js";

export type PaletteAction = {
  id: string;
  group: "页面导航" | "纳管站点" | "上游订阅" | "移动订阅" | "快捷操作";
  title: string;
  meta: string;
  badge?: string;
  badgeTone?: "online" | "attention" | "offline" | "standby";
  run: () => void;
};

const THEME_NAMES: Record<ThemeMode, string> = {
  system: "跟随系统",
  light: "浅色",
  dark: "深色",
};

export function CommandPaletteDialog({
  open,
  sites,
  sources,
  mobileBundles,
  fleetPolicy,
  theme,
  onClose,
  onNavigateOverview,
  onNavigateSite,
  onNavigateSubscriptions,
  onNavigateMobile,
  onNavigatePolicy,
  onConnectDevice,
  onAddSubscription,
  onCreateMobileBundle,
  onInspectSubscription,
  onCycleTheme,
  onRefresh,
}: {
  open: boolean;
  sites: Site[];
  sources: Source[];
  mobileBundles: PublicMobileBundle[];
  fleetPolicy?: FleetPolicy | null;
  theme: ThemeMode;
  onClose: () => void;
  onNavigateOverview: () => void;
  onNavigateSite: (id: string) => void;
  onNavigateSubscriptions: () => void;
  onNavigateMobile: () => void;
  onNavigatePolicy: () => void;
  onConnectDevice: () => void;
  onAddSubscription: () => void;
  onCreateMobileBundle: () => void;
  onInspectSubscription?: (sourceId: string) => void;
  onCycleTheme: () => void;
  onRefresh: () => void;
}) {
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActiveIndex(0);
    }
  }, [open]);

  const items = useMemo<PaletteAction[]>(() => {
    const base: PaletteAction[] = [
      {
        id: "nav-overview",
        group: "页面导航",
        title: "站点总览",
        meta: "全部网关站点运行健康、出口节点与实时吞吐",
        run: onNavigateOverview,
      },
      {
        id: "nav-policy",
        group: "页面导航",
        title: "统一策略",
        meta: "全网业务分流卡片、资格探针、防失联护栏与自动化周期",
        run: onNavigatePolicy,
      },
      {
        id: "nav-subs",
        group: "页面导航",
        title: "上游订阅",
        meta: "加密机场订阅池、剩余流量配额、并发 IP 席位与站点授权矩阵",
        run: onNavigateSubscriptions,
      },
      {
        id: "nav-mobile",
        group: "页面导航",
        title: "移动订阅",
        meta: "iOS / macOS Stash 与 Mihomo 移动设备订阅组合、Wi-Fi 直连释放与席位管控",
        run: onNavigateMobile,
      },
      ...sites.map((site) => {
        const sync = evaluateSiteSync(site, fleetPolicy);
        const { health } = classifySite(site, fleetPolicy);
        return {
          id: `site-${site.id}`,
          group: "纳管站点" as const,
          title: formatSiteOptionLabel(site, sites),
          meta: `${sync.label} · 授权 ${site.grants.length} 条上游订阅`,
          badge: siteHealthLabel(health),
          badgeTone: health,
          run: () => onNavigateSite(site.id),
        };
      }),
      ...sources.map((src) => ({
        id: `sub-${src.id}`,
        group: "上游订阅" as const,
        title: formatSourceDisplay(src),
        meta: `${formatBillingLabel(src.billing)} · ${formatSeatSummary(src).label}`,
        run: () => {
          onNavigateSubscriptions();
          onInspectSubscription?.(src.id);
        },
      })),
      ...mobileBundles.map((bundle) => ({
        id: `mb-${bundle.id}`,
        group: "移动订阅" as const,
        title: bundle.name,
        meta: `${formatMobileTopologySummary(bundle)} · ${
          bundle.token_active
            ? `占用 ${bundle.reserved_ips} IP`
            : `已停用（预设 ${bundle.reserved_ips} IP）`
        }`,
        badge: bundle.token_active ? "已启用" : "已停用",
        badgeTone: (bundle.token_active ? "online" : "offline") as "online" | "offline",
        run: onNavigateMobile,
      })),
      {
        id: "act-connect-device",
        group: "快捷操作",
        title: "接入新网关站点",
        meta: "通过路由器端 OPL Cloud 账号一键配对或离线预注册",
        run: onConnectDevice,
      },
      {
        id: "act-add-sub",
        group: "快捷操作",
        title: "添加上游加密订阅",
        meta: "将机场 HTTPS 订阅链接信封加密后加入云端订阅池",
        run: onAddSubscription,
      },
      {
        id: "act-add-mobile",
        group: "快捷操作",
        title: "新建移动设备订阅",
        meta: "按需勾选主用/灾备机场子集，生成 Stash / Mihomo 专属导入链接",
        run: onCreateMobileBundle,
      },
      {
        id: "act-refresh",
        group: "快捷操作",
        title: "立即刷新全站状态",
        meta: "同步最新网关快照、剩余配额与移动订阅状态",
        run: onRefresh,
      },
      {
        id: "act-theme",
        group: "快捷操作",
        title: `切换外观主题（当前：${THEME_NAMES[theme]}）`,
        meta: "在跟随系统、浅色与深色模式间切换",
        run: onCycleTheme,
      },
    ];
    const needle = query.trim().toLowerCase();
    if (!needle) return base;
    return base.filter(
      (item) =>
        item.title.toLowerCase().includes(needle) ||
        item.meta.toLowerCase().includes(needle) ||
        item.group.toLowerCase().includes(needle),
    );
  }, [
    query,
    sites,
    sources,
    mobileBundles,
    fleetPolicy,
    theme,
    onNavigateOverview,
    onNavigateSite,
    onNavigateSubscriptions,
    onNavigateMobile,
    onNavigatePolicy,
    onConnectDevice,
    onAddSubscription,
    onCreateMobileBundle,
    onInspectSubscription,
    onCycleTheme,
    onRefresh,
  ]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  const safeIndex = items.length ? Math.min(activeIndex, items.length - 1) : 0;

  return (
    <ModalDialog
      open={open}
      labelledBy="palette-label"
      initialFocusRef={inputRef}
      onClose={onClose}
      className="modal-palette"
    >
      <div className="palette-head">
        <IconSearch />
        <label id="palette-label" htmlFor="palette-input" className="sr-only">
          搜索站点、上游订阅、移动订阅、页面或快捷操作
        </label>
        <input
          ref={inputRef}
          id="palette-input"
          type="search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "ArrowDown" && items.length) {
              event.preventDefault();
              setActiveIndex((prev) => (prev + 1) % items.length);
            } else if (event.key === "ArrowUp" && items.length) {
              event.preventDefault();
              setActiveIndex((prev) => (prev - 1 + items.length) % items.length);
            } else if (event.key === "Enter" && items[safeIndex]) {
              event.preventDefault();
              event.stopPropagation();
              items[safeIndex].run();
              onClose();
            }
          }}
          placeholder="搜索站点、上游订阅、移动设备订阅或操作…"
          autoComplete="off"
        />
        <kbd className="kbd-pill">ESC</kbd>
      </div>
      <div className="palette-list" role="listbox" aria-label="匹配结果">
        {items.length ? (
          items.map((item, idx) => (
            <button
              key={item.id}
              type="button"
              role="option"
              aria-selected={idx === safeIndex}
              className={idx === safeIndex ? "palette-row is-selected" : "palette-row"}
              onMouseEnter={() => setActiveIndex(idx)}
              onClick={() => {
                item.run();
                onClose();
              }}
            >
              <div className="palette-row-main">
                <span className="palette-group">{item.group}</span>
                <strong>{item.title}</strong>
                <span className="muted mono-xs">{item.meta}</span>
              </div>
              {item.badge && (
                <span className={`status-pill is-${item.badgeTone ?? "online"}`}>
                  <span
                    className={`status-dot is-${item.badgeTone ?? "online"}`}
                    aria-hidden="true"
                  />
                  <span>{item.badge}</span>
                </span>
              )}
            </button>
          ))
        ) : (
          <p className="palette-empty muted">没有匹配的页面、站点、订阅或操作。</p>
        )}
      </div>
    </ModalDialog>
  );
}

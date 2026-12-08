import type { RefObject } from "react";
import {
  classifySite,
  formatSiteOptionLabel,
  type AuthUser,
  type FleetPolicy,
  type PublicMobileBundle,
  type Site,
  type SiteHealth,
  type Source,
  type ThemeMode,
} from "../api.js";
import {
  BrandMark,
  IconChevronDown,
  IconChevronRight,
  IconClose,
  IconMenu,
  IconMobile,
  IconMonitor,
  IconMoon,
  IconOverview,
  IconPolicy,
  IconRefresh,
  IconSearch,
  IconSidebar,
  IconSignOut,
  IconSites,
  IconSubscriptions,
  IconSun,
} from "../charts.js";

export type Route =
  | { page: "overview" }
  | { page: "policy" }
  | { page: "subscriptions" }
  | { page: "mobile" }
  | { page: "site"; siteId: string };

const THEME_LABELS: Record<ThemeMode, string> = {
  system: "跟随系统",
  light: "浅色",
  dark: "深色",
};

export function parseHashRoute(): Route {
  const hash = window.location.hash.replace(/^#\/?/, "");
  if (hash === "policy") return { page: "policy" };
  if (hash === "subscriptions") return { page: "subscriptions" };
  if (hash === "mobile") return { page: "mobile" };
  if (hash.startsWith("sites/")) {
    const id = decodeURIComponent(hash.slice("sites/".length));
    if (/^[a-z][a-z0-9-]{1,47}$/.test(id)) return { page: "site", siteId: id };
  }
  return { page: "overview" };
}

export function hashForRoute(route: Route): string {
  switch (route.page) {
    case "overview":
      return "#/overview";
    case "policy":
      return "#/policy";
    case "subscriptions":
      return "#/subscriptions";
    case "mobile":
      return "#/mobile";
    case "site":
      return `#/sites/${encodeURIComponent(route.siteId)}`;
  }
}

export function AppSidebar({
  route,
  sites,
  sources,
  mobileBundles,
  fleetPolicy,
  drawerOpen,
  drawerCloseRef,
  onCloseMobileNav,
  onNavigate,
}: {
  route: Route;
  sites: Site[];
  sources: Source[];
  mobileBundles: PublicMobileBundle[];
  fleetPolicy: FleetPolicy | null;
  drawerOpen: boolean;
  drawerCloseRef: RefObject<HTMLButtonElement>;
  onCloseMobileNav: () => void;
  onNavigate: (route: Route) => void;
}) {
  return (
      <aside id="main-sidebar" className={drawerOpen ? "sidebar is-open" : "sidebar"}>
        <div className="sidebar-head">
          <button
            type="button"
            className="sidebar-brand"
            title="OPL NetFleet Cloud · 返回站点总览"
            onClick={() => onNavigate({ page: "overview" })}
          >
            <BrandMark />
            <div className="brand-copy">
              <span className="brand-text">NetFleet</span>
              <span className="brand-sub">OPL Cloud</span>
            </div>
          </button>
          <button
            ref={drawerCloseRef}
            type="button"
            className="icon-btn drawer-close-btn"
            aria-label="关闭导航菜单"
            onClick={onCloseMobileNav}
          >
            <IconClose />
          </button>
        </div>

        <nav className="sidebar-nav" aria-label="主导航">
          <button
            type="button"
            className={route.page === "overview" ? "nav-item is-active" : "nav-item"}
            aria-current={route.page === "overview" ? "page" : undefined}
            title="站点总览"
            onClick={() => onNavigate({ page: "overview" })}
          >
            <IconOverview />
            <span className="nav-label">站点总览</span>
          </button>

          <button
            type="button"
            className={route.page === "policy" ? "nav-item is-active" : "nav-item"}
            aria-current={route.page === "policy" ? "page" : undefined}
            title={fleetPolicy ? `统一策略 (v${fleetPolicy.revision})` : "统一策略"}
            onClick={() => onNavigate({ page: "policy" })}
          >
            <IconPolicy />
            <span className="nav-label">统一策略</span>
            {fleetPolicy && (
              <span className="count-badge tabular">v{fleetPolicy.revision}</span>
            )}
          </button>

          <button
            type="button"
            className={
              route.page === "subscriptions" ? "nav-item is-active" : "nav-item"
            }
            aria-current={route.page === "subscriptions" ? "page" : undefined}
            title={`上游订阅 (${sources.length})`}
            onClick={() => onNavigate({ page: "subscriptions" })}
          >
            <IconSubscriptions />
            <span className="nav-label">上游订阅</span>
            <span className="count-badge tabular">{sources.length}</span>
          </button>

          <button
            type="button"
            className={route.page === "mobile" ? "nav-item is-active" : "nav-item"}
            aria-current={route.page === "mobile" ? "page" : undefined}
            title={`移动订阅 (${mobileBundles.length})`}
            onClick={() => onNavigate({ page: "mobile" })}
          >
            <IconMobile />
            <span className="nav-label">移动订阅</span>
            <span className="count-badge tabular">{mobileBundles.length}</span>
          </button>

          <div className="nav-section">
            <div className="nav-section-head" title={`纳管站点 (${sites.length})`}>
              <IconSites />
              <span className="nav-section-title">纳管站点</span>
              <span className="count-badge tabular">{sites.length}</span>
            </div>
            <div className="nav-site-list">
              {sites.map((site) => {
                const { health } = classifySite(site, fleetPolicy);
                const selected =
                  route.page === "site" && route.siteId === site.id;
                const label = formatSiteOptionLabel(site, sites);
                const initial = (site.name.trim()[0] || site.id[0] || "S").toUpperCase();
                return (
                  <button
                    key={site.id}
                    type="button"
                    className={
                      selected ? "nav-sub-item is-active" : "nav-sub-item"
                    }
                    aria-current={selected ? "page" : undefined}
                    title={`${label}（${site.online ? "在线" : "离线"}）`}
                    onClick={() => onNavigate({ page: "site", siteId: site.id })}
                  >
                    <span
                      className={`status-dot is-${health}`}
                      aria-hidden="true"
                    />
                    <span className="nav-site-monogram" aria-hidden="true">
                      {initial}
                    </span>
                    <span className="nav-site-name">{label}</span>
                  </button>
                );
              })}
              {sites.length === 0 && (
                <span className="nav-empty muted">暂无站点</span>
              )}
            </div>
          </div>
        </nav>
      </aside>
  );
}

export function AppTopbar({
  route,
  sites,
  activeSite,
  activeSiteHealth,
  fleetPolicy,
  user,
  theme,
  busy,
  hasBurstOrPending,
  lastUpdated,
  isNarrow,
  mobileNavOpen,
  sidebarCollapsed,
  sidebarToggleRef,
  siteCrumbMenuRef,
  accountMenuRef,
  onToggleSidebar,
  onNavigate,
  onRefresh,
  onOpenPalette,
  onSetTheme,
  onLogout,
}: {
  route: Route;
  sites: Site[];
  activeSite: Site | null;
  activeSiteHealth: SiteHealth;
  fleetPolicy: FleetPolicy | null;
  user: AuthUser | null;
  theme: ThemeMode;
  busy: boolean;
  hasBurstOrPending: boolean;
  lastUpdated: string;
  isNarrow: boolean;
  mobileNavOpen: boolean;
  sidebarCollapsed: boolean;
  sidebarToggleRef: RefObject<HTMLButtonElement>;
  siteCrumbMenuRef: RefObject<HTMLDetailsElement>;
  accountMenuRef: RefObject<HTMLDetailsElement>;
  onToggleSidebar: () => void;
  onNavigate: (route: Route) => void;
  onRefresh: () => void;
  onOpenPalette: () => void;
  onSetTheme: (mode: ThemeMode) => void;
  onLogout: () => void;
}) {
  return (
        <header className="topbar">
          <div className="topbar-left">
            <button
              ref={sidebarToggleRef}
              type="button"
              className="icon-btn sidebar-toggle-btn"
              aria-controls="main-sidebar"
              aria-expanded={isNarrow ? mobileNavOpen : !sidebarCollapsed}
              aria-label={
                isNarrow
                  ? mobileNavOpen
                    ? "关闭导航菜单"
                    : "打开导航菜单"
                  : sidebarCollapsed
                    ? "展开侧边导航栏"
                    : "折叠侧边导航栏为图标轨"
              }
              title={
                isNarrow
                  ? "导航菜单"
                  : sidebarCollapsed
                    ? "展开侧边栏"
                    : "折叠侧边栏"
              }
              onClick={onToggleSidebar}
            >
              {isNarrow ? <IconMenu /> : <IconSidebar />}
            </button>

            <nav className="breadcrumbs" aria-label="面包屑导航">
              {route.page === "overview" ? (
                <>
                  <span className="crumb-root muted">NetFleet Cloud</span>
                  <IconChevronRight />
                  <span className="crumb-current">站点总览</span>
                </>
              ) : (
                <>
                  <button
                    type="button"
                    className="crumb-btn"
                    onClick={() => onNavigate({ page: "overview" })}
                  >
                    站点总览
                  </button>
                  <IconChevronRight />
                  {route.page === "policy" && (
                    <span className="crumb-current">
                      统一策略
                      {fleetPolicy ? ` · v${fleetPolicy.revision}` : ""}
                    </span>
                  )}
                  {route.page === "subscriptions" && (
                    <span className="crumb-current">上游订阅</span>
                  )}
                  {route.page === "mobile" && (
                    <span className="crumb-current">移动订阅</span>
                  )}
                  {route.page === "site" && activeSite && (
                    <details ref={siteCrumbMenuRef} className="crumb-site-menu">
                      <summary className="crumb-site-trigger">
                        <span
                          className={`status-dot is-${activeSiteHealth}`}
                          aria-hidden="true"
                        />
                        <span className="crumb-current">
                          {formatSiteOptionLabel(activeSite, sites)}
                        </span>
                        <IconChevronDown />
                      </summary>
                      <div className="crumb-site-popover" role="menu" aria-label="快速切换站点">
                        <div className="crumb-site-popover-head mono-xs muted">
                          切换网关站点（{sites.length}）
                        </div>
                        {sites.map((item) => {
                          const itemHealth = classifySite(item, fleetPolicy).health;
                          const current = item.id === activeSite.id;
                          return (
                            <button
                              key={item.id}
                              type="button"
                              role="menuitem"
                              className={
                                current
                                  ? "crumb-site-option is-active"
                                  : "crumb-site-option"
                              }
                              onClick={() => onNavigate({ page: "site", siteId: item.id })}
                            >
                              <span
                                className={`status-dot is-${itemHealth}`}
                                aria-hidden="true"
                              />
                              <span className="crumb-site-option-name">
                                {formatSiteOptionLabel(item, sites)}
                              </span>
                              <span className="mono-xs muted">
                                {item.online ? "在线" : "离线"}
                              </span>
                            </button>
                          );
                        })}
                      </div>
                    </details>
                  )}
                </>
              )}
            </nav>
          </div>

          <div className="topbar-right">
            <button
              type="button"
              className={
                hasBurstOrPending
                  ? "sync-status-btn is-burst tabular"
                  : "sync-status-btn tabular"
              }
              disabled={busy}
              aria-label="立即刷新状态"
              title={
                lastUpdated
                  ? `点击立即刷新 · 最近同步于 ${lastUpdated}`
                  : "点击立即刷新"
              }
              onClick={onRefresh}
            >
              <IconRefresh spinning={busy || hasBurstOrPending} />
              <span className="sync-status-label">
                {hasBurstOrPending
                  ? "配置下发中…"
                  : lastUpdated
                    ? `已更新 ${lastUpdated}`
                    : "立即刷新"}
              </span>
            </button>

            <button
              type="button"
              className="search-trigger"
              onClick={onOpenPalette}
            >
              <IconSearch />
              <span className="search-trigger-label">搜索站点、订阅或操作…</span>
              <kbd className="kbd-pill">⌘K</kbd>
            </button>

            <details ref={accountMenuRef} className="account-menu">
              <summary
                className="account-menu-trigger"
                aria-label="账户与外观设置"
              >
                <span className="account-avatar" aria-hidden="true">
                  {(user?.email?.[0] ?? "U").toUpperCase()}
                </span>
                <span className="account-email hide-xs">
                  {user?.email || "账户"}
                </span>
              </summary>
              <div className="account-menu-popover">
                {user?.email && (
                  <div className="account-menu-head">
                    <span className="muted">OPL Cloud 通行证</span>
                    <strong className="mono-xs">{user.email}</strong>
                  </div>
                )}
                <div className="account-theme-block">
                  <span className="muted">界面外观</span>
                  <div className="account-theme-row" role="group" aria-label="选择外观主题">
                    {(["system", "light", "dark"] as ThemeMode[]).map((mode) => (
                      <button
                        key={mode}
                        type="button"
                        className={
                          theme === mode ? "pill-btn is-active" : "pill-btn"
                        }
                        aria-pressed={theme === mode}
                        onClick={() => onSetTheme(mode)}
                      >
                        {mode === "light" ? (
                          <IconSun />
                        ) : mode === "dark" ? (
                          <IconMoon />
                        ) : (
                          <IconMonitor />
                        )}
                        <span>{THEME_LABELS[mode]}</span>
                      </button>
                    ))}
                  </div>
                </div>
                <button
                  type="button"
                  className="btn danger-outline btn-sm account-logout-btn"
                  disabled={busy}
                  onClick={() => {
                    if (accountMenuRef.current) accountMenuRef.current.open = false;
                    onLogout();
                  }}
                >
                  <IconSignOut />
                  <span>退出登录</span>
                </button>
              </div>
            </details>
          </div>
        </header>
  );
}

export function AppStatusbar({
  onlineSites,
  totalSites,
  syncedSites,
  totalSources,
  activeMobileCount,
  totalMobileBundles,
  hasBurstOrPending,
  lastUpdated,
}: {
  onlineSites: number;
  totalSites: number;
  syncedSites: number;
  totalSources: number;
  activeMobileCount: number;
  totalMobileBundles: number;
  hasBurstOrPending: boolean;
  lastUpdated: string;
}) {
  return (
        <footer className="statusbar">
          <div className="statusbar-left tabular">
            <span
              className={
                onlineSites === totalSites && totalSites > 0
                  ? "status-dot is-online"
                  : "status-dot is-warn"
              }
              aria-hidden="true"
            />
            <span>
              {onlineSites}/{totalSites} 站点在线 · {syncedSites} 配置一致 ·{" "}
              {totalSources} 条上游订阅 · {activeMobileCount}/{totalMobileBundles} 移动订阅已启用
            </span>
          </div>
          <div className="statusbar-right mono-xs muted">
            {hasBurstOrPending
              ? "正在等待网关回传执行结果…"
              : lastUpdated
                ? `最近同步 ${lastUpdated}`
                : "云端连接正常"}
          </div>
        </footer>
  );
}

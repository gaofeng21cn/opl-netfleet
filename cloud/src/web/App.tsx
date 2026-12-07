import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { RemoteCommandKind } from "../contracts.js";
import {
  api,
  ApiError,
  classifySite,
  formatCommandKind,
  formatSiteOptionLabel,
  isPolicySynced,
  isRevisionSynced,
  resolveAuthErrorMessage,
  type AuthUser,
  type FleetActionResult,
  type FleetPolicy,
  type FleetPolicyInput,
  type Site,
  type SiteConfigPatch,
  type Source,
  type ThemeMode,
} from "./api.js";
import {
  BrandMark,
  IconClose,
  IconMenu,
  IconMonitor,
  IconMoon,
  IconOverview,
  IconPolicy,
  IconRefresh,
  IconSearch,
  IconSignOut,
  IconSites,
  IconSubscriptions,
  IconSun,
} from "./charts.js";
import {
  CommandPaletteDialog,
  ConfirmDialog,
  ConnectDeviceDialog,
  RenameSiteDialog,
  SubscriptionDialog,
  TokenRevealDialog,
} from "./dialogs.js";
import { InspectorDrawer, type InspectorTarget } from "./inspector.js";
import {
  FleetPolicyView,
  LoginView,
  OverviewView,
  SiteDetailView,
  SubscriptionsView,
} from "./views.js";

type Route =
  | { page: "overview" }
  | { page: "policy" }
  | { page: "subscriptions" }
  | { page: "site"; siteId: string };

const NARROW_MEDIA_QUERY = "(max-width: 720px)";
const THEME_STORAGE_KEY = "opl-netfleet-cloud-theme";

const THEME_LABELS: Record<ThemeMode, string> = {
  system: "跟随系统",
  light: "浅色",
  dark: "深色",
};

function parseHashRoute(): Route {
  const hash = window.location.hash.replace(/^#\/?/, "");
  if (hash === "policy") return { page: "policy" };
  if (hash === "subscriptions") return { page: "subscriptions" };
  if (hash.startsWith("sites/")) {
    const id = decodeURIComponent(hash.slice("sites/".length));
    if (/^[a-z][a-z0-9-]{1,47}$/.test(id)) return { page: "site", siteId: id };
  }
  return { page: "overview" };
}

function hashForRoute(route: Route): string {
  switch (route.page) {
    case "overview":
      return "#/overview";
    case "policy":
      return "#/policy";
    case "subscriptions":
      return "#/subscriptions";
    case "site":
      return `#/sites/${encodeURIComponent(route.siteId)}`;
  }
}

export function App() {
  const [auth, setAuth] = useState<"loading" | "signed-out" | "signed-in">("loading");
  const [user, setUser] = useState<AuthUser | null>(null);
  const [sites, setSites] = useState<Site[]>([]);
  const [sources, setSources] = useState<Source[]>([]);
  const [fleetPolicy, setFleetPolicy] = useState<FleetPolicy | null>(null);
  const [route, setRoute] = useState<Route>(() => parseHashRoute());
  const [error, setError] = useState(() => {
    const params = new URLSearchParams(window.location.search);
    const authError = params.get("auth_error");
    if (authError) {
      params.delete("auth_error");
      const nextQuery = params.toString();
      window.history.replaceState(
        null,
        "",
        `${window.location.pathname}${nextQuery ? `?${nextQuery}` : ""}${window.location.hash}`,
      );
      return resolveAuthErrorMessage(authError);
    }
    return "";
  });
  const [toast, setToast] = useState("");
  const [busy, setBusy] = useState(false);
  const [lastUpdated, setLastUpdated] = useState<string>("");
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [isNarrow, setIsNarrow] = useState(() => window.matchMedia(NARROW_MEDIA_QUERY).matches);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const sidebarToggleRef = useRef<HTMLButtonElement>(null);
  const drawerCloseRef = useRef<HTMLButtonElement>(null);
  const accountMenuRef = useRef<HTMLDetailsElement>(null);

  useEffect(() => {
    const media = window.matchMedia(NARROW_MEDIA_QUERY);
    const updateLayout = ({ matches }: MediaQueryList | MediaQueryListEvent) => {
      setIsNarrow(matches);
      if (!matches) setMobileNavOpen(false);
    };

    media.addEventListener("change", updateLayout);
    updateLayout(media);
    return () => media.removeEventListener("change", updateLayout);
  }, []);

  useEffect(() => {
    if (isNarrow && mobileNavOpen) drawerCloseRef.current?.focus({ preventScroll: true });
  }, [isNarrow, mobileNavOpen]);

  const closeMobileNav = useCallback(() => {
    setMobileNavOpen(false);
    sidebarToggleRef.current?.focus({ preventScroll: true });
  }, []);

  useEffect(() => {
    const onPointerDown = (event: globalThis.MouseEvent) => {
      const details = accountMenuRef.current;
      if (details?.open && event.target instanceof Node && !details.contains(event.target)) {
        details.open = false;
      }
    };
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (accountMenuRef.current?.open) accountMenuRef.current.open = false;
      if (mobileNavOpen) closeMobileNav();
    };
    document.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [closeMobileNav, mobileNavOpen]);

  const [theme, setTheme] = useState<ThemeMode>(() => {
    const saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    return saved === "light" || saved === "dark" || saved === "system" ? saved : "system";
  });

  const [connectOpen, setConnectOpen] = useState(false);
  const [renameSiteTarget, setRenameSiteTarget] = useState<Site | null>(null);
  const [subDialog, setSubDialog] = useState<{ open: boolean; source: Source | null }>({
    open: false,
    source: null,
  });
  const [issuedToken, setIssuedToken] = useState<{ id: string; device_token: string } | null>(null);
  const [confirmState, setConfirmState] = useState<{
    title: string;
    message: string;
    confirmLabel: string;
    danger?: boolean;
    action: () => Promise<void>;
  } | null>(null);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [inspector, setInspector] = useState<InspectorTarget>(null);

  const modalOpen =
    connectOpen ||
    !!renameSiteTarget ||
    subDialog.open ||
    !!issuedToken ||
    !!confirmState ||
    paletteOpen;

  useEffect(() => {
    window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    if (theme === "system") {
      document.documentElement.removeAttribute("data-theme");
    } else {
      document.documentElement.setAttribute("data-theme", theme);
    }
  }, [theme]);

  useEffect(() => {
    const onHash = () => setRoute(parseHashRoute());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  const navigate = useCallback((next: Route) => {
    const targetHash = hashForRoute(next);
    if (window.location.hash !== targetHash) {
      window.location.hash = targetHash;
    }
    setRoute(next);
    if (mobileNavOpen) closeMobileNav();
  }, [closeMobileNav, mobileNavOpen]);

  useEffect(() => {
    if (!toast) return;
    const timer = window.setTimeout(() => setToast(""), 4000);
    return () => window.clearTimeout(timer);
  }, [toast]);

  const showToast = useCallback((message: string) => {
    setToast(message);
  }, []);

  const userRef = useRef<AuthUser | null>(null);
  const lastUserFetchAtRef = useRef(0);
  const lastLoadAtRef = useRef(0);

  const signedOut = useCallback(() => {
    setAuth("signed-out");
    setMobileNavOpen(false);
    userRef.current = null;
    lastUserFetchAtRef.current = 0;
    setUser(null);
    setSites([]);
    setSources([]);
    setFleetPolicy(null);
    setIssuedToken(null);
    setConfirmState(null);
    setConnectOpen(false);
    setRenameSiteTarget(null);
  }, []);

  const report = useCallback(
    (cause: unknown) => {
      if (cause instanceof ApiError && cause.status === 401) {
        signedOut();
        setError(cause.message);
      } else {
        setError(cause instanceof Error ? cause.message : "请求失败。");
        setAuth((prev) => (prev === "loading" ? "signed-out" : prev));
      }
    },
    [signedOut],
  );

  const load = useCallback(async () => {
    const now = Date.now();
    const shouldFetchUser =
      !userRef.current || now - lastUserFetchAtRef.current >= 60_000;
    const [meRes, siteRes, subRes, polRes] = await Promise.all([
      shouldFetchUser
        ? api<AuthUser>("/auth/me")
        : Promise.resolve(userRef.current as AuthUser),
      api<{ sites: Site[] }>("/sites"),
      api<{ subscriptions: Source[] }>("/subscriptions"),
      api<{ policy: FleetPolicy | null }>("/policy"),
    ]);
    userRef.current = meRes;
    if (shouldFetchUser) lastUserFetchAtRef.current = now;
    lastLoadAtRef.current = Date.now();
    setUser(meRes);
    setSites(siteRes.sites);
    setSources(subRes.subscriptions);
    setFleetPolicy(polRes.policy ?? null);
    setAuth("signed-in");
    setLastUpdated(
      new Date().toLocaleTimeString(undefined, {
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        hour12: false,
      }),
    );
  }, []);

  useEffect(() => {
    void load().catch((cause) => {
      if (cause instanceof ApiError && cause.status === 401) {
        signedOut();
      } else {
        report(cause);
      }
    });
  }, [load, report, signedOut]);

  const hasBurstOrPending = useMemo(
    () =>
      sites.some(
        (s) =>
          s.online &&
          ((s.pending_commands?.length ?? 0) > 0 ||
            s.burst_active ||
            !isPolicySynced(s, fleetPolicy)),
      ),
    [sites, fleetPolicy],
  );
  const pollMs = hasBurstOrPending ? 3000 : 15000;

  useEffect(() => {
    if (auth !== "signed-in" || busy || modalOpen) return;
    const timer = window.setInterval(() => {
      if (!document.hidden) void load().catch(report);
    }, pollMs);
    const onVisibilityChange = () => {
      if (!document.hidden && Date.now() - lastLoadAtRef.current >= 2000) {
        void load().catch(report);
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [auth, busy, modalOpen, pollMs, load, report]);

  useEffect(() => {
    if (auth !== "signed-in") return;
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen((prev) => !prev);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [auth]);

  async function mutate<T>(
    path: string,
    method: "POST" | "PUT" | "DELETE",
    body?: unknown,
    successToast?: string,
  ): Promise<T | null> {
    setBusy(true);
    setError("");
    try {
      const result = await api<T>(path, method, body);
      await load();
      if (successToast) showToast(successToast);
      return result;
    } catch (cause) {
      report(cause);
      return null;
    } finally {
      setBusy(false);
    }
  }

  function handleLogin() {
    setBusy(true);
    setError("");
    const returnTo = window.location.hash ? `/${window.location.hash}` : "/";
    window.location.assign(
      `/api/v1/auth/oidc/login?return_to=${encodeURIComponent(returnTo)}`,
    );
  }

  async function handleLogout() {
    setBusy(true);
    setError("");
    try {
      await api("/auth/logout", "POST");
      signedOut();
    } catch (cause) {
      report(cause);
    } finally {
      setBusy(false);
    }
  }

  function cycleTheme() {
    setTheme((prev) =>
      prev === "system" ? "light" : prev === "light" ? "dark" : "system",
    );
  }

  const activeSite = useMemo(
    () => (route.page === "site" ? sites.find((s) => s.id === route.siteId) ?? null : null),
    [route, sites],
  );

  useEffect(() => {
    if (auth === "signed-in" && route.page === "site" && !activeSite) {
      navigate({ page: "overview" });
    }
  }, [auth, route, activeSite, navigate]);

  async function handleCreateSite(payload: {
    id: string;
    name: string;
    issueToken: boolean;
  }): Promise<boolean> {
    const created = await mutate<{ id: string }>(
      "/sites",
      "POST",
      { id: payload.id, name: payload.name },
      `站点「${payload.id}」已创建。`,
    );
    if (!created) return false;
    if (payload.issueToken) {
      const issued = await mutate<{ id: string; device_token: string }>(
        `/sites/${payload.id}/token`,
        "POST",
      );
      if (issued) setIssuedToken(issued);
    }
    navigate({ page: "site", siteId: payload.id });
    return true;
  }

  async function handleRenameSite(id: string, name: string): Promise<boolean> {
    const updated = await mutate<{ ok: true; id: string; name: string }>(
      `/sites/${id}`,
      "PUT",
      { name },
      `站点名称已更新为「${name}」。`,
    );
    return !!updated;
  }

  async function handleSaveSubscription(payload: {
    id?: string;
    name: string;
    alias?: string;
    url: string;
    user_agent?: string;
    info_url?: string;
    quota_reset_day?: number | null;
  }): Promise<boolean> {
    if (subDialog.source) {
      const body: Record<string, unknown> = {
        name: payload.name,
        alias: payload.alias ?? "",
        user_agent: payload.user_agent ?? "clash.meta",
        quota_reset_day: payload.quota_reset_day ?? null,
      };
      if (payload.url) body.url = payload.url;
      if (payload.info_url) body.info_url = payload.info_url;
      const updated = await mutate(
        `/subscriptions/${subDialog.source.id}`,
        "PUT",
        body,
        `已更新订阅「${subDialog.source.id}」。`,
      );
      return !!updated;
    }
    const created = await mutate(
      "/subscriptions",
      "POST",
      payload,
      `已加密添加订阅「${payload.id}」。`,
    );
    return !!created;
  }

  function siteLabelById(id: string): string {
    return sites.find((s) => s.id === id)?.name ?? id;
  }

  async function handleSaveFleetPolicy(input: FleetPolicyInput): Promise<boolean> {
    const res = await mutate<{ ok: true; policy: FleetPolicy }>(
      "/policy",
      "PUT",
      input,
      "统一策略已保存，正在自动同步至全部在线站点。",
    );
    return !!res;
  }

  async function handleSaveSiteConfig(
    siteId: string,
    patch: SiteConfigPatch,
  ): Promise<boolean> {
    const label = siteLabelById(siteId);
    const res = await mutate(
      `/sites/${siteId}/config`,
      "PUT",
      patch,
      `站点「${label}」配置变更已加入下发队列，正在等待设备同步。`,
    );
    return !!res;
  }

  async function handleDispatchAction(
    siteId: string,
    kind: RemoteCommandKind,
    payload?: Record<string, unknown>,
  ): Promise<boolean> {
    const res = await mutate(
      `/sites/${siteId}/actions`,
      "POST",
      payload ? { kind, payload } : { kind },
      `${formatCommandKind(kind)} 指令已下发。`,
    );
    return !!res;
  }

  async function handleDispatchFleetAction(
    kind: "check_software_update" | "apply_software_update",
    options?: {
      payload?: Record<string, unknown>;
      site_ids?: string[];
      only_outdated?: boolean;
      include_offline?: boolean;
    },
  ): Promise<boolean> {
    const label = kind === "check_software_update" ? "全网更新检查" : "全网批量升级";
    const res = await mutate<FleetActionResult>(
      "/sites/actions",
      "POST",
      { kind, ...options },
    );
    if (!res) return false;
    if (res.dispatched_count > 0 && res.skipped_count > 0) {
      showToast(`已向 ${res.dispatched_count} 个站点下发${label}（另有 ${res.skipped_count} 个站点跳过）。`);
    } else if (res.dispatched_count > 0) {
      showToast(`已向 ${res.dispatched_count} 个站点下发${label}，正在等待设备回执。`);
    } else {
      showToast(`本次未下发${label}（${res.skipped_count} 个站点已跳过或无需升级）。`);
    }
    return true;
  }

  function requestFleetUpgrade(targets: Site[]) {
    if (targets.length === 0) return;
    const summary = targets
      .slice(0, 5)
      .map((s) => {
        const cur = s.snapshot?.latest.software_version?.replace(/^v/, "") || "未知";
        const avail = s.snapshot?.latest.available_software_version?.replace(/^v/, "") || "最新";
        return `${s.name}（v${cur} → v${avail}）`;
      })
      .join("、");
    const suffix = targets.length > 5 ? ` 等共 ${targets.length} 台在线站点` : "";
    setConfirmState({
      title: `一键升级 ${targets.length} 个站点`,
      message: `确认向以下在线站点推送软件升级：${summary}${suffix}？路由器将校验 SHA-256/包结构并保留 60 秒健康回退保护，离线或升级中站点会自动跳过。`,
      confirmLabel: `确认升级（${targets.length}）`,
      action: async () => {
        await handleDispatchFleetAction("apply_software_update", {
          payload: { component: "netfleet" },
          only_outdated: true,
          include_offline: false,
        });
        setConfirmState(null);
      },
    });
  }

  function requestRotateToken(site: Site) {
    if (!site.token_active) {
      void mutate<{ id: string; device_token: string }>(
        `/sites/${site.id}/token`,
        "POST",
      ).then((issued) => {
        if (issued) setIssuedToken(issued);
      });
      return;
    }
    setConfirmState({
      title: `轮转设备凭据 · ${site.name}`,
      message:
        "轮转后将生成新的一次性设备凭据，路由器当前使用的旧凭据会立即失效。确定继续？",
      confirmLabel: "确认轮转",
      danger: true,
      action: async () => {
        const issued = await mutate<{ id: string; device_token: string }>(
          `/sites/${site.id}/token`,
          "POST",
        );
        setConfirmState(null);
        if (issued) setIssuedToken(issued);
      },
    });
  }

  function requestRevokeToken(site: Site) {
    setConfirmState({
      title: `吊销设备凭据 · ${site.name}`,
      message:
        "吊销后该路由器将立即停止云端状态上报与订阅同步，直到重新签发并写入新凭据。",
      confirmLabel: "确认吊销",
      danger: true,
      action: async () => {
        await mutate(
          `/sites/${site.id}/token`,
          "DELETE",
          undefined,
          `已吊销站点「${site.name}」的设备凭据。`,
        );
        setConfirmState(null);
      },
    });
  }

  function requestDeleteSite(site: Site) {
    setConfirmState({
      title: `删除站点 · ${site.name}`,
      message: `删除「${site.name}」（标识 ${site.id}）将永久清除其设备凭据、订阅授权与历史快照，确定继续？`,
      confirmLabel: "删除站点",
      danger: true,
      action: async () => {
        const ok = await mutate(
          `/sites/${site.id}`,
          "DELETE",
          undefined,
          `已删除站点「${site.name}」。`,
        );
        setConfirmState(null);
        if (ok && route.page === "site" && route.siteId === site.id) {
          navigate({ page: "overview" });
        }
      },
    });
  }

  function requestDeleteSubscription(source: Source) {
    setConfirmState({
      title: `删除订阅 · ${source.name}`,
      message: `删除「${source.name}」会从所有已授权站点移除该订阅，并同步更新设备订阅列表。`,
      confirmLabel: "确认删除",
      danger: true,
      action: async () => {
        await mutate(
          `/subscriptions/${source.id}`,
          "DELETE",
          undefined,
          `已移除订阅「${source.name}」。`,
        );
        setConfirmState(null);
      },
    });
  }

  if (auth === "loading") {
    return (
      <main className="login-shell">
        <div className="loading-state" role="status">
          <IconRefresh spinning />
          <span>正在检查登录会话…</span>
        </div>
      </main>
    );
  }

  if (auth === "signed-out") {
    return (
      <LoginView
        busy={busy}
        error={error}
        onLogin={handleLogin}
      />
    );
  }

  const drawerOpen = isNarrow && mobileNavOpen;
  const onlineSites = sites.filter((s) => s.online).length;
  const syncedSites = sites.filter(isRevisionSynced).length;

  return (
    <div
      className={
        sidebarCollapsed ? "app-shell is-sidebar-collapsed" : "app-shell"
      }
    >
      {drawerOpen && (
        <button
          type="button"
          className="drawer-backdrop"
          aria-label="关闭导航菜单"
          tabIndex={-1}
          onClick={closeMobileNav}
        />
      )}

      <aside id="main-sidebar" className={drawerOpen ? "sidebar is-open" : "sidebar"}>
        <div className="sidebar-head">
          <button
            type="button"
            className="sidebar-brand"
            onClick={() => navigate({ page: "overview" })}
          >
            <BrandMark />
            <span className="brand-text">NetFleet Cloud</span>
          </button>
          <button
            ref={drawerCloseRef}
            type="button"
            className="icon-btn drawer-close-btn"
            aria-label="关闭导航菜单"
            onClick={closeMobileNav}
          >
            <IconClose />
          </button>
        </div>

        <nav className="sidebar-nav" aria-label="主导航">
          <button
            type="button"
            className={route.page === "overview" ? "nav-item is-active" : "nav-item"}
            aria-current={route.page === "overview" ? "page" : undefined}
            onClick={() => navigate({ page: "overview" })}
          >
            <IconOverview />
            <span className="nav-label">站点总览</span>
          </button>
          <button
            type="button"
            className={route.page === "policy" ? "nav-item is-active" : "nav-item"}
            aria-current={route.page === "policy" ? "page" : undefined}
            onClick={() => navigate({ page: "policy" })}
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
            onClick={() => navigate({ page: "subscriptions" })}
          >
            <IconSubscriptions />
            <span className="nav-label">订阅库</span>
            <span className="count-badge tabular">{sources.length}</span>
          </button>

          <div className="nav-section">
            <div className="nav-section-head">
              <IconSites />
              <span>纳管站点</span>
              <span className="count-badge tabular">{sites.length}</span>
            </div>
            <div className="nav-site-list">
              {sites.map((site) => {
                const { health } = classifySite(site);
                const selected =
                  route.page === "site" && route.siteId === site.id;
                return (
                  <button
                    key={site.id}
                    type="button"
                    className={
                      selected ? "nav-sub-item is-active" : "nav-sub-item"
                    }
                    aria-current={selected ? "page" : undefined}
                    onClick={() => navigate({ page: "site", siteId: site.id })}
                  >
                    <span
                      className={`status-dot is-${health}`}
                      aria-hidden="true"
                    />
                    <span className="nav-site-name">
                      {formatSiteOptionLabel(site, sites)}
                    </span>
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

      <div className="workspace">
        <header className="topbar">
          <div className="topbar-left">
            <button
              ref={sidebarToggleRef}
              type="button"
              className="icon-btn sidebar-toggle-btn"
              aria-controls="main-sidebar"
              aria-expanded={isNarrow ? mobileNavOpen : !sidebarCollapsed}
              aria-label={isNarrow
                ? (mobileNavOpen ? "关闭导航菜单" : "打开导航菜单")
                : (sidebarCollapsed ? "展开导航侧栏" : "收起导航侧栏")}
              onClick={() => {
                if (isNarrow) setMobileNavOpen((prev) => !prev);
                else setSidebarCollapsed((prev) => !prev);
              }}
            >
              <IconMenu />
            </button>
            {sites.length > 0 ? (
              <div className="site-switcher-wrap">
                <label htmlFor="unifi-site-switcher" className="sr-only">
                  切换站点视图
                </label>
                <select
                  id="unifi-site-switcher"
                  className="site-switcher"
                  value={route.page === "site" ? route.siteId : ""}
                  onChange={(event) => {
                    const nextId = event.target.value;
                    if (nextId) navigate({ page: "site", siteId: nextId });
                    else navigate({ page: "overview" });
                  }}
                >
                  <option value="">全部站点 ({sites.length})</option>
                  {sites.map((site) => (
                    <option key={site.id} value={site.id}>
                      {formatSiteOptionLabel(site, sites)}
                      {site.online ? "" : "（离线）"}
                    </option>
                  ))}
                </select>
                {route.page === "policy" && (
                  <span className="topbar-context-pill">统一策略</span>
                )}
                {route.page === "subscriptions" && (
                  <span className="topbar-context-pill">订阅库</span>
                )}
              </div>
            ) : (
              <span className="crumb-current">
                {route.page === "policy"
                  ? "统一策略"
                  : route.page === "subscriptions"
                    ? "订阅库"
                    : "全部站点"}
              </span>
            )}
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
                  ? `点击立即刷新 · 最近更新 ${lastUpdated}`
                  : "点击立即刷新"
              }
              onClick={() => void load().catch(report)}
            >
              <IconRefresh spinning={busy} />
              <span className="sync-status-label">
                {hasBurstOrPending ? "3s 跟踪" : "15s 同步"}
              </span>
            </button>

            <button
              type="button"
              className="search-trigger"
              onClick={() => setPaletteOpen(true)}
            >
              <IconSearch />
              <span className="search-trigger-label">快速搜索…</span>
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
                    <span className="muted">当前登录账号</span>
                    <strong className="mono-xs">{user.email}</strong>
                  </div>
                )}
                <div className="account-theme-block">
                  <span className="muted">外观主题</span>
                  <div className="account-theme-row" role="group" aria-label="选择外观主题">
                    {(["system", "light", "dark"] as ThemeMode[]).map((mode) => (
                      <button
                        key={mode}
                        type="button"
                        className={
                          theme === mode ? "pill-btn is-active" : "pill-btn"
                        }
                        aria-pressed={theme === mode}
                        onClick={() => setTheme(mode)}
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
                    void handleLogout();
                  }}
                >
                  <IconSignOut />
                  <span>退出登录</span>
                </button>
              </div>
            </details>
          </div>
        </header>

        <main className="main-content">
          {error && (
            <div className="callout is-danger" role="alert">
              <span>{error}</span>
              <button
                type="button"
                className="btn-inline-link"
                onClick={() => setError("")}
              >
                关闭
              </button>
            </div>
          )}

          {route.page === "overview" && (
            <OverviewView
              sites={sites}
              sources={sources}
              busy={busy}
              onOpenSite={(siteId) => navigate({ page: "site", siteId })}
              onConnectDevice={() => setConnectOpen(true)}
              onOpenSubscriptions={() => navigate({ page: "subscriptions" })}
              onDispatchAction={handleDispatchAction}
              onDispatchFleetCheck={() => handleDispatchFleetAction("check_software_update")}
              onRequestFleetUpgrade={requestFleetUpgrade}
              onInspect={setInspector}
            />
          )}

          {route.page === "policy" && (
            <FleetPolicyView
              policy={fleetPolicy}
              sites={sites}
              busy={busy}
              onSavePolicy={handleSaveFleetPolicy}
              onOpenSite={(siteId) => navigate({ page: "site", siteId })}
            />
          )}

          {route.page === "site" && activeSite && (
            <SiteDetailView
              site={activeSite}
              sites={sites}
              sources={sources}
              fleetPolicy={fleetPolicy}
              busy={busy}
              onRenameSite={(target) => setRenameSiteTarget(target)}
              onSaveSiteConfig={handleSaveSiteConfig}
              onDispatchAction={handleDispatchAction}
              onRotateToken={requestRotateToken}
              onRevokeToken={requestRevokeToken}
              onDeleteSite={requestDeleteSite}
              onOpenSubscriptions={() => navigate({ page: "subscriptions" })}
              onOpenPolicy={() => navigate({ page: "policy" })}
              onInspect={setInspector}
            />
          )}

          {route.page === "subscriptions" && (
            <SubscriptionsView
              sites={sites}
              sources={sources}
              busy={busy}
              onAddSubscription={() =>
                setSubDialog({ open: true, source: null })
              }
              onEditSubscription={(source) =>
                setSubDialog({ open: true, source })
              }
              onDeleteSubscription={requestDeleteSubscription}
              onSaveSiteGrants={async (siteId, subscription_ids) =>
                !!(await mutate(
                  `/sites/${siteId}/grants`,
                  "PUT",
                  { subscription_ids },
                  `已保存站点「${siteLabelById(siteId)}」的订阅授权。`,
                ))
              }
              onOpenSite={(siteId) => navigate({ page: "site", siteId })}
              onInspect={setInspector}
            />
          )}
        </main>

        <footer className="statusbar">
          <div className="statusbar-left tabular">
            <span
              className={
                onlineSites === sites.length && sites.length > 0
                  ? "status-dot is-online"
                  : "status-dot is-warn"
              }
              aria-hidden="true"
            />
            <span>
              {onlineSites}/{sites.length} 在线 · {syncedSites} 已同步 ·{" "}
              {sources.length} 条加密订阅
            </span>
          </div>
          <div className="statusbar-right mono-xs muted">
            {lastUpdated
              ? `更新于 ${lastUpdated} · ${hasBurstOrPending ? "3s 快速跟踪" : "15s 监视"}`
              : "自动实时监视"}
          </div>
        </footer>
      </div>

      <InspectorDrawer
        target={inspector}
        sites={sites}
        sources={sources}
        busy={busy}
        onClose={() => setInspector(null)}
        onDispatchAction={async (siteId, kind, payload) => {
          await handleDispatchAction(siteId, kind, payload);
        }}
        onEditSubscription={(source) => setSubDialog({ open: true, source })}
        onDeleteSubscription={requestDeleteSubscription}
        onOpenSite={(siteId) => navigate({ page: "site", siteId })}
      />

      {toast && (
        <div className="toast-banner" role="status" aria-live="polite">
          <span>{toast}</span>
        </div>
      )}

      <ConnectDeviceDialog
        open={connectOpen}
        busy={busy}
        onClose={() => setConnectOpen(false)}
        onManualCreate={handleCreateSite}
      />
      <RenameSiteDialog
        open={!!renameSiteTarget}
        site={renameSiteTarget}
        busy={busy}
        onClose={() => setRenameSiteTarget(null)}
        onRename={handleRenameSite}
      />
      <SubscriptionDialog
        open={subDialog.open}
        source={subDialog.source}
        busy={busy}
        onClose={() => setSubDialog({ open: false, source: null })}
        onSubmit={handleSaveSubscription}
      />
      <TokenRevealDialog
        issued={issuedToken}
        site={sites.find((s) => s.id === issuedToken?.id)}
        onClose={() => setIssuedToken(null)}
      />
      <ConfirmDialog
        state={confirmState}
        busy={busy}
        onClose={() => setConfirmState(null)}
        onConfirm={() => confirmState?.action()}
      />
      <CommandPaletteDialog
        open={paletteOpen}
        sites={sites}
        sources={sources}
        theme={theme}
        onClose={() => setPaletteOpen(false)}
        onNavigateOverview={() => navigate({ page: "overview" })}
        onNavigateSite={(siteId) => navigate({ page: "site", siteId })}
        onNavigateSubscriptions={() => navigate({ page: "subscriptions" })}
        onNavigatePolicy={() => navigate({ page: "policy" })}
        onConnectDevice={() => setConnectOpen(true)}
        onAddSubscription={() => setSubDialog({ open: true, source: null })}
        onCycleTheme={cycleTheme}
        onRefresh={() => void load().catch(report)}
      />
    </div>
  );
}

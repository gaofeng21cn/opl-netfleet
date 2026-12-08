import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { RemoteCommandKind } from "../contracts.js";
import {
  aggregateSourceQuotas,
  api,
  ApiError,
  classifySite,
  evaluateSiteSync,
  formatCommandKind,
  isPolicySynced,
  resolveAuthErrorMessage,
  type AuthUser,
  type FleetActionResult,
  type FleetPolicy,
  type FleetPolicyInput,
  type MobileBundleInput,
  type PublicMobileBundle,
  type Site,
  type SiteConfigPatch,
  type Source,
  type ThemeMode,
} from "./api.js";
import { IconRefresh } from "./charts.js";
import {
  AppSidebar,
  AppStatusbar,
  AppTopbar,
  hashForRoute,
  parseHashRoute,
  type Route,
} from "./components/shell-chrome.js";
import {
  CommandPaletteDialog,
  ConfirmDialog,
  ConnectDeviceDialog,
  MobileBundleDialog,
  MobileBundleUrlDialog,
  RenameSiteDialog,
  SubscriptionDialog,
  TokenRevealDialog,
} from "./dialogs.js";
import { InspectorDrawer, type InspectorTarget } from "./inspector.js";
import {
  FleetPolicyView,
  LoginView,
  MobileBundlesView,
  OverviewView,
  SiteDetailView,
  SubscriptionsView,
} from "./views.js";

const NARROW_MEDIA_QUERY = "(max-width: 720px)";
const THEME_STORAGE_KEY = "opl-netfleet-cloud-theme";
const SIDEBAR_STORAGE_KEY = "opl-netfleet-cloud-sidebar-collapsed";

export function App() {
  const [auth, setAuth] = useState<"loading" | "signed-out" | "signed-in">("loading");
  const [user, setUser] = useState<AuthUser | null>(null);
  const [sites, setSites] = useState<Site[]>([]);
  const [sources, setSources] = useState<Source[]>([]);
  const [mobileBundles, setMobileBundles] = useState<PublicMobileBundle[]>([]);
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
  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem(SIDEBAR_STORAGE_KEY) === "1";
    } catch {
      return false;
    }
  });
  const [isNarrow, setIsNarrow] = useState(() => window.matchMedia(NARROW_MEDIA_QUERY).matches);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const sidebarToggleRef = useRef<HTMLButtonElement>(null);
  const drawerCloseRef = useRef<HTMLButtonElement>(null);
  const accountMenuRef = useRef<HTMLDetailsElement>(null);
  const siteCrumbMenuRef = useRef<HTMLDetailsElement>(null);

  useEffect(() => {
    try {
      window.localStorage.setItem(SIDEBAR_STORAGE_KEY, sidebarCollapsed ? "1" : "0");
    } catch {
      // Ignore storage errors.
    }
  }, [sidebarCollapsed]);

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
      const accountDetails = accountMenuRef.current;
      if (
        accountDetails?.open &&
        event.target instanceof Node &&
        !accountDetails.contains(event.target)
      ) {
        accountDetails.open = false;
      }
      const siteDetails = siteCrumbMenuRef.current;
      if (
        siteDetails?.open &&
        event.target instanceof Node &&
        !siteDetails.contains(event.target)
      ) {
        siteDetails.open = false;
      }
    };
    const onKeyDown = (event: globalThis.KeyboardEvent) => {
      if (event.key !== "Escape") return;
      if (accountMenuRef.current?.open) accountMenuRef.current.open = false;
      if (siteCrumbMenuRef.current?.open) siteCrumbMenuRef.current.open = false;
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
  const [mobileBundleDialog, setMobileBundleDialog] = useState<{
    open: boolean;
    bundle: PublicMobileBundle | null;
  }>({
    open: false,
    bundle: null,
  });
  const [issuedToken, setIssuedToken] = useState<{ id: string; device_token: string } | null>(null);
  const [issuedBundleToken, setIssuedBundleToken] = useState<{
    bundle: PublicMobileBundle;
    bundle_token: string;
  } | null>(null);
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
    mobileBundleDialog.open ||
    !!issuedToken ||
    !!issuedBundleToken ||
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

  const navigate = useCallback(
    (next: Route) => {
      const targetHash = hashForRoute(next);
      if (window.location.hash !== targetHash) {
        window.location.hash = targetHash;
      }
      setRoute(next);
      if (siteCrumbMenuRef.current?.open) siteCrumbMenuRef.current.open = false;
      if (mobileNavOpen) closeMobileNav();
    },
    [closeMobileNav, mobileNavOpen],
  );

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
    setMobileBundles([]);
    setFleetPolicy(null);
    setIssuedToken(null);
    setIssuedBundleToken(null);
    setConfirmState(null);
    setConnectOpen(false);
    setRenameSiteTarget(null);
    setInspector(null);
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
    const [meRes, siteRes, subRes, polRes, mbRes] = await Promise.all([
      shouldFetchUser
        ? api<AuthUser>("/auth/me")
        : Promise.resolve(userRef.current as AuthUser),
      api<{ sites: Site[] }>("/sites"),
      api<{ subscriptions: Source[] }>("/subscriptions"),
      api<{ policy: FleetPolicy | null }>("/policy"),
      api<{ mobile_bundles: PublicMobileBundle[] }>("/mobile-bundles").catch(
        (cause) =>
          cause instanceof ApiError && cause.status === 404
            ? { mobile_bundles: [] }
            : Promise.reject(cause),
      ),
    ]);
    userRef.current = meRes;
    if (shouldFetchUser) lastUserFetchAtRef.current = now;
    lastLoadAtRef.current = Date.now();
    setUser(meRes);
    setSites(siteRes.sites);
    setSources(subRes.subscriptions);
    setMobileBundles(mbRes.mobile_bundles ?? []);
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

  const quotaMap = useMemo(
    () => aggregateSourceQuotas(sources, sites),
    [sources, sites],
  );

  const inspectorVisible = useMemo(() => {
    if (!inspector) return false;
    if (inspector.kind === "exit") {
      const s = sites.find((item) => item.id === inspector.siteId);
      return Boolean(
        s?.snapshot?.latest.egresses.some((e) => e.id === inspector.egressId),
      );
    }
    return sources.some((item) => item.id === inspector.sourceId);
  }, [inspector, sites, sources]);

  async function handleCreateSite(payload: {
    id: string;
    name: string;
    issueToken: boolean;
  }): Promise<boolean> {
    const created = await mutate<{ id: string }>(
      "/sites",
      "POST",
      { id: payload.id, name: payload.name },
      `站点「${payload.name}」已创建。`,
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
    max_concurrent_ips?: number | null;
    billing?: "subscription" | "buyout" | null;
  }): Promise<boolean> {
    if (subDialog.source) {
      const body: Record<string, unknown> = {
        name: payload.name,
        alias: payload.alias ?? "",
        user_agent: payload.user_agent ?? "clash.meta",
        quota_reset_day: payload.quota_reset_day ?? null,
        max_concurrent_ips: payload.max_concurrent_ips ?? null,
        billing: payload.billing ?? null,
      };
      if (payload.url) body.url = payload.url;
      if (payload.info_url) body.info_url = payload.info_url;
      const updated = await mutate(
        `/subscriptions/${subDialog.source.id}`,
        "PUT",
        body,
        `已更新订阅「${payload.name}」。`,
      );
      return !!updated;
    }
    const created = await mutate(
      "/subscriptions",
      "POST",
      payload,
      `已加密添加订阅「${payload.name}」。`,
    );
    return !!created;
  }

  async function handleSaveMobileBundle(payload: MobileBundleInput): Promise<boolean> {
    if (mobileBundleDialog.bundle) {
      const { id: _ignoreId, ...patch } = payload;
      const updated = await mutate<{ bundle: PublicMobileBundle }>(
        `/mobile-bundles/${mobileBundleDialog.bundle.id}`,
        "PUT",
        patch,
        `已更新移动设备订阅「${payload.name}」。`,
      );
      return !!updated;
    }
    const created = await mutate<{ bundle: PublicMobileBundle; bundle_token: string }>(
      "/mobile-bundles",
      "POST",
      payload,
      `已创建移动设备订阅「${payload.name}」。`,
    );
    if (!created) return false;
    setIssuedBundleToken(created);
    return true;
  }

  function requestRotateMobileBundleToken(bundle: PublicMobileBundle) {
    if (!bundle.token_active) {
      void mutate<{ id: string; bundle_token: string; bundle: PublicMobileBundle }>(
        `/mobile-bundles/${bundle.id}/token`,
        "POST",
        undefined,
        `已启用「${bundle.name}」并生成导入链接。`,
      ).then((res) => {
        if (res) {
          setIssuedBundleToken({ bundle: res.bundle, bundle_token: res.bundle_token });
        }
      });
      return;
    }
    setConfirmState({
      title: `重新生成导入链接 · ${bundle.name}`,
      message:
        "重新生成后将签发新的 43 位专属导入链接，原链接立即失效，已导入原链接的客户端需更新为新链接。确定继续？",
      confirmLabel: "确认重新生成",
      danger: true,
      action: async () => {
        const res = await mutate<{
          id: string;
          bundle_token: string;
          bundle: PublicMobileBundle;
        }>(`/mobile-bundles/${bundle.id}/token`, "POST");
        setConfirmState(null);
        if (res) {
          setIssuedBundleToken({ bundle: res.bundle, bundle_token: res.bundle_token });
        }
      },
    });
  }

  function requestRevokeMobileBundleToken(bundle: PublicMobileBundle) {
    setConfirmState({
      title: `停用移动订阅并释放席位 · ${bundle.name}`,
      message: `停用后「${bundle.name}」的导入链接将立即失效，并向全局席位池归还 ${bundle.reserved_ips} 个并发 IP 席位（配置本身保留，可随时重新启用）。`,
      confirmLabel: "确认停用并释放席位",
      danger: true,
      action: async () => {
        await mutate(
          `/mobile-bundles/${bundle.id}/token`,
          "DELETE",
          undefined,
          `已停用「${bundle.name}」并释放并发 IP 席位。`,
        );
        setConfirmState(null);
      },
    });
  }

  function requestDeleteMobileBundle(bundle: PublicMobileBundle) {
    setConfirmState({
      title: `删除移动设备订阅 · ${bundle.name}`,
      message: `删除「${bundle.name}」将永久撤销其专属导入链接并释放占用的并发 IP 席位，确定继续？`,
      confirmLabel: "确认删除",
      danger: true,
      action: async () => {
        await mutate(
          `/mobile-bundles/${bundle.id}`,
          "DELETE",
          undefined,
          `已删除移动设备订阅「${bundle.name}」。`,
        );
        setConfirmState(null);
      },
    });
  }

  function siteLabelById(id: string): string {
    return sites.find((s) => s.id === id)?.name ?? id;
  }

  async function handleSaveFleetPolicy(input: FleetPolicyInput): Promise<boolean> {
    const res = await mutate<{ ok: true; policy: FleetPolicy }>(
      "/policy",
      "PUT",
      input,
      "统一策略已保存，正在自动下发至全部在线站点。",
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
      `站点「${label}」配置变更已加入下发队列。`,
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
      `${formatCommandKind(kind)}指令已下发。`,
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
      showToast(`本次未下发${label}（${res.skipped_count} 个站点已跳过或已是最新）。`);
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
      message: `确认向以下在线站点推送软件升级：${summary}${suffix}？路由器将自动校验包签名与 SHA-256，并保留 60 秒健康回退保护。`,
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
      title: `重新签发设备凭据 · ${site.name}`,
      message:
        "重新签发后将生成新的一次性设备凭据，路由器当前使用的旧凭据会立即失效。确定继续？",
      confirmLabel: "确认重新签发",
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
        "吊销后该路由器将立即停止云端状态上报与订阅同步，但保留局域网既有运行配置，直到重新配对或写入新凭据。",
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
      title: `删除网关站点 · ${site.name}`,
      message: `删除「${site.name}」（标识 ${site.id}）将永久清除其云端设备凭据、订阅授权与历史监控快照，该操作不可撤销。确定删除？`,
      confirmLabel: "确认永久删除",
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
      title: `删除上游订阅 · ${source.name}`,
      message: `删除「${source.name}」会从所有已授权网关站点与移动设备订阅中移除该订阅源。确定继续？`,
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
          <span>正在验证 OPL Cloud 登录会话…</span>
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
  const syncedSites = sites.filter((s) => evaluateSiteSync(s, fleetPolicy).synced).length;
  const activeMobileCount = mobileBundles.filter((b) => b.token_active).length;
  const activeSiteHealth = activeSite ? classifySite(activeSite, fleetPolicy).health : "online";

  return (
    <div
      className={
        sidebarCollapsed && !isNarrow
          ? "app-shell is-sidebar-collapsed"
          : "app-shell"
      }
    >
      {drawerOpen && (
        <button
          type="button"
          className="drawer-backdrop is-open"
          aria-label="关闭导航菜单"
          tabIndex={-1}
          onClick={closeMobileNav}
        />
      )}

      <AppSidebar
        route={route}
        sites={sites}
        sources={sources}
        mobileBundles={mobileBundles}
        fleetPolicy={fleetPolicy}
        drawerOpen={drawerOpen}
        drawerCloseRef={drawerCloseRef}
        onCloseMobileNav={closeMobileNav}
        onNavigate={navigate}
      />

      <div className="workspace">
        <AppTopbar
          route={route}
          sites={sites}
          activeSite={activeSite}
          activeSiteHealth={activeSiteHealth}
          fleetPolicy={fleetPolicy}
          user={user}
          theme={theme}
          busy={busy}
          hasBurstOrPending={hasBurstOrPending}
          lastUpdated={lastUpdated}
          isNarrow={isNarrow}
          mobileNavOpen={mobileNavOpen}
          sidebarCollapsed={sidebarCollapsed}
          sidebarToggleRef={sidebarToggleRef}
          siteCrumbMenuRef={siteCrumbMenuRef}
          accountMenuRef={accountMenuRef}
          onToggleSidebar={() => {
            if (isNarrow) setMobileNavOpen((prev) => !prev);
            else setSidebarCollapsed((prev) => !prev);
          }}
          onNavigate={navigate}
          onRefresh={() => void load().catch(report)}
          onOpenPalette={() => setPaletteOpen(true)}
          onSetTheme={setTheme}
          onLogout={() => void handleLogout()}
        />

        <div
          className={
            inspectorVisible ? "workspace-body has-inspector" : "workspace-body"
          }
        >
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
                fleetPolicy={fleetPolicy}
                inspector={inspector}
                busy={busy}
                onOpenSite={(siteId) => navigate({ page: "site", siteId })}
                onConnectDevice={() => setConnectOpen(true)}
                onDispatchAction={handleDispatchAction}
                onDispatchFleetCheck={() =>
                  handleDispatchFleetAction("check_software_update")
                }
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
                inspector={inspector}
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
                quotaMap={quotaMap}
                fleetPolicy={fleetPolicy}
                inspector={inspector}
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
                onOpenMobile={() => navigate({ page: "mobile" })}
                onInspect={setInspector}
              />
            )}

            {route.page === "mobile" && (
              <MobileBundlesView
                sources={sources}
                mobileBundles={mobileBundles}
                busy={busy}
                onCreateMobileBundle={() =>
                  setMobileBundleDialog({
                    open: true,
                    bundle: null,
                  })
                }
                onEditMobileBundle={(bundle) =>
                  setMobileBundleDialog({
                    open: true,
                    bundle,
                  })
                }
                onRotateMobileBundleToken={requestRotateMobileBundleToken}
                onRevokeMobileBundleToken={requestRevokeMobileBundleToken}
                onDeleteMobileBundle={requestDeleteMobileBundle}
                onOpenSubscriptions={() => navigate({ page: "subscriptions" })}
              />
            )}
          </main>

          <InspectorDrawer
            target={inspector}
            sites={sites}
            sources={sources}
            quotaMap={quotaMap}
            busy={busy}
            onClose={() => setInspector(null)}
            onDispatchAction={async (siteId, kind, payload) => {
              await handleDispatchAction(siteId, kind, payload);
            }}
            onEditSubscription={(source) => setSubDialog({ open: true, source })}
            onDeleteSubscription={requestDeleteSubscription}
            onOpenSite={(siteId) => navigate({ page: "site", siteId })}
          />
        </div>

        <AppStatusbar
          onlineSites={onlineSites}
          totalSites={sites.length}
          syncedSites={syncedSites}
          totalSources={sources.length}
          activeMobileCount={activeMobileCount}
          totalMobileBundles={mobileBundles.length}
          hasBurstOrPending={hasBurstOrPending}
          lastUpdated={lastUpdated}
        />
      </div>

      {toast && (
        <div className="toast-banner" role="status" aria-live="polite">
          <span>{toast}</span>
        </div>
      )}

      <ConnectDeviceDialog
        open={connectOpen}
        existingSites={sites}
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
        existingSources={sources}
        busy={busy}
        onClose={() => setSubDialog({ open: false, source: null })}
        onSubmit={handleSaveSubscription}
      />
      <MobileBundleDialog
        open={mobileBundleDialog.open}
        bundle={mobileBundleDialog.bundle}
        existingBundles={mobileBundles}
        sources={sources}
        busy={busy}
        onClose={() => setMobileBundleDialog({ open: false, bundle: null })}
        onSubmit={handleSaveMobileBundle}
      />
      <MobileBundleUrlDialog
        issued={issuedBundleToken}
        onClose={() => setIssuedBundleToken(null)}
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
        mobileBundles={mobileBundles}
        fleetPolicy={fleetPolicy}
        theme={theme}
        onClose={() => setPaletteOpen(false)}
        onNavigateOverview={() => navigate({ page: "overview" })}
        onNavigateSite={(siteId) => navigate({ page: "site", siteId })}
        onNavigateSubscriptions={() => navigate({ page: "subscriptions" })}
        onNavigateMobile={() => navigate({ page: "mobile" })}
        onNavigatePolicy={() => navigate({ page: "policy" })}
        onConnectDevice={() => setConnectOpen(true)}
        onAddSubscription={() => setSubDialog({ open: true, source: null })}
        onCreateMobileBundle={() =>
          setMobileBundleDialog({ open: true, bundle: null })
        }
        onInspectSubscription={(sourceId) =>
          setInspector({ kind: "subscription", sourceId })
        }
        onCycleTheme={cycleTheme}
        onRefresh={() => void load().catch(report)}
      />
    </div>
  );
}

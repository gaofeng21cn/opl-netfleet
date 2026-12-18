import { Suspense, lazy, useCallback, useEffect, useMemo, useState } from "react";
import {
  aggregateSourceQuotas,
  classifySite,
  evaluateSiteSync,
  isActiveVisibleSite,
  isMobileSite,
} from "./api.js";
import { IconRefresh } from "./charts.js";
import {
  AppSidebar,
  AppStatusbar,
  AppTopbar,
} from "./components/shell-chrome.js";
import { useFleetMutations } from "./hooks/useFleetMutations.js";
import { useFleetPolling } from "./hooks/useFleetPolling.js";
import { useModalRegistry } from "./hooks/useModalRegistry.js";
import { useShellChromeState } from "./hooks/useShellChromeState.js";
import type { InspectorTarget } from "./inspector.js";

const AppDialogsHost = lazy(() =>
  import("./components/AppDialogsHost.js").then((m) => ({
    default: m.AppDialogsHost,
  })),
);
const InspectorDrawer = lazy(() =>
  import("./inspector.js").then((m) => ({ default: m.InspectorDrawer })),
);
import {
  FleetPolicyView,
  LoginView,
  MobileBundlesView,
  OverviewView,
  SiteDetailView,
  SubscriptionsView,
} from "./views.js";

export function App() {
  const [busy, setBusy] = useState(false);
  const [inspector, setInspector] = useState<InspectorTarget>(null);
  const clearInspector = useCallback(() => setInspector(null), []);

  const shell = useShellChromeState();
  const modals = useModalRegistry();
  const fleet = useFleetPolling({
    busy,
    modalOpen: modals.modalOpen,
    setMobileNavOpen: shell.setMobileNavOpen,
    setError: shell.setError,
    resetModals: modals.resetModals,
    onClearInspector: clearInspector,
    onTogglePalette: modals.togglePalette,
  });
  const actions = useFleetMutations({
    sites: fleet.sites,
    route: shell.route,
    navigate: shell.navigate,
    busy,
    setBusy,
    setError: shell.setError,
    showToast: shell.showToast,
    load: fleet.load,
    report: fleet.report,
    signedOut: fleet.signedOut,
    modals,
  });

  const currentRoute = shell.route;
  const activeSite = useMemo(
    () =>
      currentRoute.page === "site"
        ? fleet.sites.find((s) => s.id === currentRoute.siteId) ?? null
        : null,
    [currentRoute, fleet.sites],
  );

  useEffect(() => {
    if (fleet.auth === "signed-in" && shell.route.page === "site" && !activeSite) {
      shell.navigate({ page: "overview" });
    }
  }, [fleet.auth, shell.route, activeSite, shell.navigate]);

  const quotaMap = useMemo(
    () => aggregateSourceQuotas(fleet.sources, fleet.sites),
    [fleet.sources, fleet.sites],
  );

  const inspectorVisible = useMemo(() => {
    if (!inspector) return false;
    if (inspector.kind === "exit") {
      const s = fleet.sites.find((item) => item.id === inspector.siteId);
      return Boolean(
        s?.snapshot?.latest.egresses.some((e) => e.id === inspector.egressId),
      );
    }
    return fleet.sources.some((item) => item.id === inspector.sourceId);
  }, [inspector, fleet.sites, fleet.sources]);

  if (fleet.auth === "loading") {
    return (
      <main className="login-shell">
        <div className="loading-state" role="status">
          <IconRefresh spinning />
          <span>正在验证 OPL Cloud 登录会话…</span>
        </div>
      </main>
    );
  }

  if (fleet.auth === "signed-out") {
    return (
      <LoginView
        busy={busy}
        error={shell.error}
        effectiveTheme={shell.effectiveTheme}
        onToggleTheme={shell.toggleExplicitTheme}
        onLogin={actions.handleLogin}
      />
    );
  }

  const drawerOpen = shell.isNarrow && shell.mobileNavOpen;
  const persistentSites = fleet.sites.filter((s) => !isMobileSite(s));
  const onlineSites = persistentSites.filter((s) => s.online).length;
  const activeMobileSites = fleet.sites.filter(
    (s) => isMobileSite(s) && s.online,
  ).length;
  const visibleNavSites = fleet.sites.filter(
    (s) => isActiveVisibleSite(s) || (activeSite && s.id === activeSite.id),
  );
  const syncedSites = persistentSites.filter(
    (s) => evaluateSiteSync(s, fleet.fleetPolicy).synced,
  ).length;
  const activeMobileCount = fleet.mobileBundles.filter((b) => b.token_active).length;
  const activeSiteHealth = activeSite
    ? classifySite(activeSite, fleet.fleetPolicy).health
    : "online";

  return (
    <div
      className={
        shell.sidebarCollapsed && !shell.isNarrow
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
          onClick={shell.closeMobileNav}
        />
      )}

      <AppSidebar
        route={shell.route}
        sites={visibleNavSites}
        sources={fleet.sources}
        mobileBundles={fleet.mobileBundles}
        fleetPolicy={fleet.fleetPolicy}
        drawerOpen={drawerOpen}
        drawerCloseRef={shell.drawerCloseRef}
        onCloseMobileNav={shell.closeMobileNav}
        onNavigate={shell.navigate}
      />

      <div className="workspace">
        <AppTopbar
          route={shell.route}
          sites={visibleNavSites}
          activeSite={activeSite}
          activeSiteHealth={activeSiteHealth}
          fleetPolicy={fleet.fleetPolicy}
          user={fleet.user}
          theme={shell.theme}
          effectiveTheme={shell.effectiveTheme}
          busy={busy}
          hasBurstOrPending={fleet.hasBurstOrPending}
          lastUpdated={fleet.lastUpdated}
          isNarrow={shell.isNarrow}
          mobileNavOpen={shell.mobileNavOpen}
          sidebarCollapsed={shell.sidebarCollapsed}
          sidebarToggleRef={shell.sidebarToggleRef}
          siteCrumbMenuRef={shell.siteCrumbMenuRef}
          accountMenuRef={shell.accountMenuRef}
          onToggleSidebar={shell.toggleSidebar}
          onNavigate={shell.navigate}
          onRefresh={() => void fleet.load().catch(fleet.report)}
          onOpenPalette={() => modals.setPaletteOpen(true)}
          onSetTheme={shell.setTheme}
          onToggleExplicitTheme={shell.toggleExplicitTheme}
          onLogout={() => void actions.handleLogout()}
        />

        <div
          className={
            inspectorVisible ? "workspace-body has-inspector" : "workspace-body"
          }
        >
          <main className="main-content">
            {shell.error && (
              <div className="callout is-danger" role="alert">
                <span>{shell.error}</span>
                <button
                  type="button"
                  className="btn-inline-link"
                  onClick={() => shell.setError("")}
                >
                  关闭
                </button>
              </div>
            )}

            {shell.route.page === "overview" && (
              <OverviewView
                sites={fleet.sites}
                fleetPolicy={fleet.fleetPolicy}
                inspector={inspector}
                busy={busy}
                onOpenSite={(siteId) => shell.navigate({ page: "site", siteId })}
                onConnectDevice={() => modals.setConnectOpen(true)}
                onDispatchAction={actions.handleDispatchAction}
                onDispatchFleetCheck={() =>
                  actions.handleDispatchFleetAction("check_software_update")
                }
                onRequestFleetUpgrade={actions.requestFleetUpgrade}
                onInspect={setInspector}
              />
            )}

            {shell.route.page === "policy" && (
              <FleetPolicyView
                policy={fleet.fleetPolicy}
                sites={fleet.sites}
                busy={busy}
                onSavePolicy={actions.handleSaveFleetPolicy}
                onOpenSite={(siteId) => shell.navigate({ page: "site", siteId })}
              />
            )}

            {shell.route.page === "site" && activeSite && (
              <SiteDetailView
                site={activeSite}
                sites={fleet.sites}
                sources={fleet.sources}
                fleetPolicy={fleet.fleetPolicy}
                inspector={inspector}
                busy={busy}
                onRenameSite={(target) => modals.setRenameSiteTarget(target)}
                onSaveSiteConfig={actions.handleSaveSiteConfig}
                onDispatchAction={actions.handleDispatchAction}
                onRotateToken={actions.requestRotateToken}
                onRevokeToken={actions.requestRevokeToken}
                onDeleteSite={actions.requestDeleteSite}
                onOpenSubscriptions={() =>
                  shell.navigate({ page: "subscriptions" })
                }
                onOpenPolicy={() => shell.navigate({ page: "policy" })}
                onInspect={setInspector}
              />
            )}

            {shell.route.page === "subscriptions" && (
              <SubscriptionsView
                sites={fleet.sites}
                sources={fleet.sources}
                quotaMap={quotaMap}
                fleetPolicy={fleet.fleetPolicy}
                inspector={inspector}
                busy={busy}
                onAddSubscription={() =>
                  modals.setSubDialog({ open: true, source: null })
                }
                onEditSubscription={(source) =>
                  modals.setSubDialog({ open: true, source })
                }
                onDeleteSubscription={actions.requestDeleteSubscription}
                onSaveSiteGrants={actions.handleSaveSiteGrants}
                onOpenSite={(siteId) => shell.navigate({ page: "site", siteId })}
                onOpenMobile={() => shell.navigate({ page: "mobile" })}
                onInspect={setInspector}
              />
            )}

            {shell.route.page === "mobile" && (
              <MobileBundlesView
                sources={fleet.sources}
                mobileBundles={fleet.mobileBundles}
                busy={busy}
                onCreateMobileBundle={() =>
                  modals.setMobileBundleDialog({ open: true, bundle: null })
                }
                onEditMobileBundle={(bundle) =>
                  modals.setMobileBundleDialog({ open: true, bundle })
                }
                onRotateMobileBundleToken={actions.requestRotateMobileBundleToken}
                onRevokeMobileBundleToken={actions.requestRevokeMobileBundleToken}
                onDeleteMobileBundle={actions.requestDeleteMobileBundle}
                onOpenSubscriptions={() =>
                  shell.navigate({ page: "subscriptions" })
                }
              />
            )}
          </main>

          <Suspense fallback={null}>
            <InspectorDrawer
              target={inspector}
              sites={fleet.sites}
              sources={fleet.sources}
              quotaMap={quotaMap}
              busy={busy}
              onClose={clearInspector}
              onDispatchAction={async (siteId, kind, payload) => {
                await actions.handleDispatchAction(siteId, kind, payload);
              }}
              onEditSubscription={(source) =>
                modals.setSubDialog({ open: true, source })
              }
              onDeleteSubscription={actions.requestDeleteSubscription}
              onOpenSite={(siteId) => shell.navigate({ page: "site", siteId })}
            />
          </Suspense>
        </div>

        <AppStatusbar
          onlineSites={onlineSites}
          totalSites={persistentSites.length}
          activeMobileSites={activeMobileSites}
          syncedSites={syncedSites}
          totalSources={fleet.sources.length}
          activeMobileCount={activeMobileCount}
          totalMobileBundles={fleet.mobileBundles.length}
          hasBurstOrPending={fleet.hasBurstOrPending}
          lastUpdated={fleet.lastUpdated}
        />
      </div>

      {shell.toast && (
        <div className="toast-banner" role="status" aria-live="polite">
          <span>{shell.toast}</span>
        </div>
      )}

      <Suspense fallback={null}>
        <AppDialogsHost
          modals={modals}
          sites={fleet.sites}
          sources={fleet.sources}
          mobileBundles={fleet.mobileBundles}
          fleetPolicy={fleet.fleetPolicy}
          theme={shell.theme}
          busy={busy}
          onNavigate={shell.navigate}
          onInspect={setInspector}
          onCycleTheme={shell.cycleTheme}
          onRefresh={() => void fleet.load().catch(fleet.report)}
          onCreateSite={actions.handleCreateSite}
          onRenameSite={actions.handleRenameSite}
          onSaveSubscription={actions.handleSaveSubscription}
          onSaveMobileBundle={actions.handleSaveMobileBundle}
        />
      </Suspense>
    </div>
  );
}

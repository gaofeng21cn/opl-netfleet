import type {
  DeviceClass,
  FleetPolicy,
  MobileBundleInput,
  PublicMobileBundle,
  Site,
  Source,
  ThemeMode,
} from "../api.js";
import {
  CommandPaletteDialog,
  ConfirmDialog,
  ConnectDeviceDialog,
  MobileBundleDialog,
  MobileBundleUrlDialog,
  RenameSiteDialog,
  SubscriptionDialog,
  TokenRevealDialog,
} from "../dialogs.js";
import type { ModalRegistry } from "../hooks/useModalRegistry.js";
import type { InspectorTarget } from "../inspector.js";
import type { Route } from "./shell-chrome.js";

export function AppDialogsHost(props: {
  modals: ModalRegistry;
  sites: Site[];
  sources: Source[];
  mobileBundles: PublicMobileBundle[];
  fleetPolicy: FleetPolicy | null;
  theme: ThemeMode;
  busy: boolean;
  onNavigate: (next: Route) => void;
  onInspect: (target: InspectorTarget) => void;
  onCycleTheme: () => void;
  onRefresh: () => void;
  onCreateSite: (payload: {
    id: string;
    name: string;
    issueToken: boolean;
  }) => Promise<boolean>;
  onRenameSite: (
    id: string,
    payload: { name: string; device_class?: DeviceClass },
  ) => Promise<boolean>;
  onSaveSubscription: (payload: {
    id?: string;
    name: string;
    alias?: string;
    url: string;
    user_agent?: string;
    info_url?: string;
    quota_reset_day?: number | null;
    max_concurrent_ips?: number | null;
    billing?: "subscription" | "buyout" | null;
  }) => Promise<boolean>;
  onSaveMobileBundle: (payload: MobileBundleInput) => Promise<boolean>;
}) {
  const {
    modals,
    sites,
    sources,
    mobileBundles,
    fleetPolicy,
    theme,
    busy,
    onNavigate,
    onInspect,
    onCycleTheme,
    onRefresh,
    onCreateSite,
    onRenameSite,
    onSaveSubscription,
    onSaveMobileBundle,
  } = props;

  return (
    <>
      <ConnectDeviceDialog
        open={modals.connectOpen}
        existingSites={sites}
        busy={busy}
        onClose={() => modals.setConnectOpen(false)}
        onManualCreate={onCreateSite}
      />
      <RenameSiteDialog
        open={!!modals.renameSiteTarget}
        site={modals.renameSiteTarget}
        busy={busy}
        onClose={() => modals.setRenameSiteTarget(null)}
        onRename={onRenameSite}
      />
      <SubscriptionDialog
        open={modals.subDialog.open}
        source={modals.subDialog.source}
        existingSources={sources}
        busy={busy}
        onClose={() => modals.setSubDialog({ open: false, source: null })}
        onSubmit={onSaveSubscription}
      />
      <MobileBundleDialog
        open={modals.mobileBundleDialog.open}
        bundle={modals.mobileBundleDialog.bundle}
        existingBundles={mobileBundles}
        sources={sources}
        busy={busy}
        onClose={() =>
          modals.setMobileBundleDialog({ open: false, bundle: null })
        }
        onSubmit={onSaveMobileBundle}
      />
      <MobileBundleUrlDialog
        issued={modals.issuedBundleToken}
        onClose={() => modals.setIssuedBundleToken(null)}
      />
      <TokenRevealDialog
        issued={modals.issuedToken}
        site={sites.find((s) => s.id === modals.issuedToken?.id)}
        onClose={() => modals.setIssuedToken(null)}
      />
      <ConfirmDialog
        state={modals.confirmState}
        busy={busy}
        onClose={() => modals.setConfirmState(null)}
        onConfirm={() => modals.confirmState?.action()}
      />
      <CommandPaletteDialog
        open={modals.paletteOpen}
        sites={sites}
        sources={sources}
        mobileBundles={mobileBundles}
        fleetPolicy={fleetPolicy}
        theme={theme}
        onClose={() => modals.setPaletteOpen(false)}
        onNavigateOverview={() => onNavigate({ page: "overview" })}
        onNavigateSite={(siteId) => onNavigate({ page: "site", siteId })}
        onNavigateSubscriptions={() => onNavigate({ page: "subscriptions" })}
        onNavigateMobile={() => onNavigate({ page: "mobile" })}
        onNavigatePolicy={() => onNavigate({ page: "policy" })}
        onConnectDevice={() => modals.setConnectOpen(true)}
        onAddSubscription={() =>
          modals.setSubDialog({ open: true, source: null })
        }
        onCreateMobileBundle={() =>
          modals.setMobileBundleDialog({ open: true, bundle: null })
        }
        onInspectSubscription={(sourceId) =>
          onInspect({ kind: "subscription", sourceId })
        }
        onCycleTheme={onCycleTheme}
        onRefresh={onRefresh}
      />
    </>
  );
}

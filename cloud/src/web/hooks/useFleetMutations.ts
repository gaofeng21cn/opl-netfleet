import { useCallback } from "react";
import type { RemoteCommandKind } from "../../contracts.js";
import {
  api,
  formatCommandKind,
  type FleetActionResult,
  type FleetPolicy,
  type FleetPolicyInput,
  type MobileBundleInput,
  type PublicMobileBundle,
  type Site,
  type SiteConfigPatch,
  type Source,
} from "../api.js";
import type { Route } from "../components/shell-chrome.js";
import type { ModalRegistry } from "./useModalRegistry.js";

export function useFleetMutations(options: {
  sites: Site[];
  route: Route;
  navigate: (next: Route) => void;
  busy: boolean;
  setBusy: (busy: boolean) => void;
  setError: (msg: string) => void;
  showToast: (msg: string) => void;
  load: () => Promise<void>;
  report: (cause: unknown) => void;
  signedOut: () => void;
  modals: ModalRegistry;
}) {
  const {
    sites,
    route,
    navigate,
    setBusy,
    setError,
    showToast,
    load,
    report,
    signedOut,
    modals,
  } = options;

  const mutate = useCallback(
    async function mutateRequest<T>(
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
    },
    [load, report, setBusy, setError, showToast],
  );

  const siteLabelById = useCallback(
    (id: string) => sites.find((s) => s.id === id)?.name ?? id,
    [sites],
  );

  const handleLogin = useCallback(() => {
    setBusy(true);
    setError("");
    const returnTo = window.location.hash ? `/${window.location.hash}` : "/";
    window.location.assign(
      `/api/v1/auth/oidc/login?return_to=${encodeURIComponent(returnTo)}`,
    );
  }, [setBusy, setError]);

  const handleLogout = useCallback(async () => {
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
  }, [report, setBusy, setError, signedOut]);

  const handleCreateSite = useCallback(
    async (payload: {
      id: string;
      name: string;
      issueToken: boolean;
    }): Promise<boolean> => {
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
        if (issued) modals.setIssuedToken(issued);
      }
      navigate({ page: "site", siteId: payload.id });
      return true;
    },
    [modals, mutate, navigate],
  );

  const handleRenameSite = useCallback(
    async (
      id: string,
      payload: { name: string; device_class?: "router" | "desktop" | "mobile" },
    ): Promise<boolean> => {
      const updated = await mutate<{
        ok: true;
        id: string;
        name: string;
        device_class?: string;
      }>(
        `/sites/${id}`,
        "PUT",
        {
          name: payload.name,
          ...(payload.device_class ? { device_class: payload.device_class } : {}),
        },
        `站点设置已更新为「${payload.name}」。`,
      );
      return !!updated;
    },
    [mutate],
  );

  const handleSaveSubscription = useCallback(
    async (payload: {
      id?: string;
      name: string;
      alias?: string;
      url: string;
      user_agent?: string;
      info_url?: string;
      quota_reset_day?: number | null;
      max_concurrent_ips?: number | null;
      billing?: "subscription" | "buyout" | null;
    }): Promise<boolean> => {
      if (modals.subDialog.source) {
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
          `/subscriptions/${modals.subDialog.source.id}`,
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
    },
    [modals.subDialog.source, mutate],
  );

  const handleSaveSiteGrants = useCallback(
    async (siteId: string, subscription_ids: string[]): Promise<boolean> =>
      !!(await mutate(
        `/sites/${siteId}/grants`,
        "PUT",
        { subscription_ids },
        `已保存站点「${siteLabelById(siteId)}」的订阅授权。`,
      )),
    [mutate, siteLabelById],
  );

  const handleSaveMobileBundle = useCallback(
    async (payload: MobileBundleInput): Promise<boolean> => {
      if (modals.mobileBundleDialog.bundle) {
        const { id: _ignoreId, ...patch } = payload;
        const updated = await mutate<{ bundle: PublicMobileBundle }>(
          `/mobile-bundles/${modals.mobileBundleDialog.bundle.id}`,
          "PUT",
          patch,
          `已更新移动设备订阅「${payload.name}」。`,
        );
        return !!updated;
      }
      const created = await mutate<{
        bundle: PublicMobileBundle;
        bundle_token: string;
      }>(
        "/mobile-bundles",
        "POST",
        payload,
        `已创建移动设备订阅「${payload.name}」。`,
      );
      if (!created) return false;
      modals.setIssuedBundleToken(created);
      return true;
    },
    [modals, mutate],
  );

  const requestRotateMobileBundleToken = useCallback(
    (bundle: PublicMobileBundle) => {
      if (!bundle.token_active) {
        void mutate<{
          id: string;
          bundle_token: string;
          bundle: PublicMobileBundle;
        }>(
          `/mobile-bundles/${bundle.id}/token`,
          "POST",
          undefined,
          `已启用「${bundle.name}」并生成导入链接。`,
        ).then((res) => {
          if (res) {
            modals.setIssuedBundleToken({
              bundle: res.bundle,
              bundle_token: res.bundle_token,
            });
          }
        });
        return;
      }
      modals.setConfirmState({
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
          modals.setConfirmState(null);
          if (res) {
            modals.setIssuedBundleToken({
              bundle: res.bundle,
              bundle_token: res.bundle_token,
            });
          }
        },
      });
    },
    [modals, mutate],
  );

  const requestRevokeMobileBundleToken = useCallback(
    (bundle: PublicMobileBundle) => {
      modals.setConfirmState({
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
          modals.setConfirmState(null);
        },
      });
    },
    [modals, mutate],
  );

  const requestDeleteMobileBundle = useCallback(
    (bundle: PublicMobileBundle) => {
      modals.setConfirmState({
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
          modals.setConfirmState(null);
        },
      });
    },
    [modals, mutate],
  );

  const handleSaveFleetPolicy = useCallback(
    async (input: FleetPolicyInput): Promise<boolean> => {
      const res = await mutate<{ ok: true; policy: FleetPolicy }>(
        "/policy",
        "PUT",
        input,
        "统一策略已保存，正在自动下发至全部在线站点。",
      );
      return !!res;
    },
    [mutate],
  );

  const handleSaveSiteConfig = useCallback(
    async (siteId: string, patch: SiteConfigPatch): Promise<boolean> => {
      const label = siteLabelById(siteId);
      const res = await mutate(
        `/sites/${siteId}/config`,
        "PUT",
        patch,
        `站点「${label}」配置变更已加入下发队列。`,
      );
      return !!res;
    },
    [mutate, siteLabelById],
  );

  const handleDispatchAction = useCallback(
    async (
      siteId: string,
      kind: RemoteCommandKind,
      payload?: Record<string, unknown>,
    ): Promise<boolean> => {
      const res = await mutate(
        `/sites/${siteId}/actions`,
        "POST",
        payload ? { kind, payload } : { kind },
        `${formatCommandKind(kind)}指令已下发。`,
      );
      return !!res;
    },
    [mutate],
  );

  const handleDispatchFleetAction = useCallback(
    async (
      kind: "check_software_update" | "apply_software_update",
      actionOptions?: {
        payload?: Record<string, unknown>;
        site_ids?: string[];
        only_outdated?: boolean;
        include_offline?: boolean;
      },
    ): Promise<boolean> => {
      const label =
        kind === "check_software_update" ? "全网更新检查" : "全网批量升级";
      const res = await mutate<FleetActionResult>("/sites/actions", "POST", {
        kind,
        ...actionOptions,
      });
      if (!res) return false;
      if (res.dispatched_count > 0 && res.skipped_count > 0) {
        showToast(
          `已向 ${res.dispatched_count} 个站点下发${label}（另有 ${res.skipped_count} 个站点跳过）。`,
        );
      } else if (res.dispatched_count > 0) {
        showToast(
          `已向 ${res.dispatched_count} 个站点下发${label}，正在等待设备回执。`,
        );
      } else {
        showToast(
          `本次未下发${label}（${res.skipped_count} 个站点已跳过或已是最新）。`,
        );
      }
      return true;
    },
    [mutate, showToast],
  );

  const requestFleetUpgrade = useCallback(
    (targets: Site[]) => {
      if (targets.length === 0) return;
      const summary = targets
        .slice(0, 5)
        .map((s) => {
          const cur =
            s.snapshot?.latest.software_version?.replace(/^v/, "") || "未知";
          const avail =
            s.snapshot?.latest.available_software_version?.replace(/^v/, "") ||
            "最新";
          return `${s.name}（v${cur} → v${avail}）`;
        })
        .join("、");
      const suffix =
        targets.length > 5 ? ` 等共 ${targets.length} 台在线站点` : "";
      modals.setConfirmState({
        title: `一键升级 ${targets.length} 个站点`,
        message: `确认向以下在线站点推送软件升级：${summary}${suffix}？路由器将自动校验包签名与 SHA-256，并保留 60 秒健康回退保护。`,
        confirmLabel: `确认升级（${targets.length}）`,
        action: async () => {
          await handleDispatchFleetAction("apply_software_update", {
            payload: { component: "netfleet" },
            only_outdated: true,
            include_offline: false,
          });
          modals.setConfirmState(null);
        },
      });
    },
    [handleDispatchFleetAction, modals],
  );

  const requestRotateToken = useCallback(
    (site: Site) => {
      if (!site.token_active) {
        void mutate<{ id: string; device_token: string }>(
          `/sites/${site.id}/token`,
          "POST",
        ).then((issued) => {
          if (issued) modals.setIssuedToken(issued);
        });
        return;
      }
      modals.setConfirmState({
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
          modals.setConfirmState(null);
          if (issued) modals.setIssuedToken(issued);
        },
      });
    },
    [modals, mutate],
  );

  const requestRevokeToken = useCallback(
    (site: Site) => {
      modals.setConfirmState({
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
          modals.setConfirmState(null);
        },
      });
    },
    [modals, mutate],
  );

  const requestDeleteSite = useCallback(
    (site: Site) => {
      modals.setConfirmState({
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
          modals.setConfirmState(null);
          if (ok && route.page === "site" && route.siteId === site.id) {
            navigate({ page: "overview" });
          }
        },
      });
    },
    [modals, mutate, navigate, route],
  );

  const requestDeleteSubscription = useCallback(
    (source: Source) => {
      modals.setConfirmState({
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
          modals.setConfirmState(null);
        },
      });
    },
    [modals, mutate],
  );

  return {
    handleLogin,
    handleLogout,
    handleCreateSite,
    handleRenameSite,
    handleSaveSubscription,
    handleSaveSiteGrants,
    handleSaveMobileBundle,
    requestRotateMobileBundleToken,
    requestRevokeMobileBundleToken,
    requestDeleteMobileBundle,
    handleSaveFleetPolicy,
    handleSaveSiteConfig,
    handleDispatchAction,
    handleDispatchFleetAction,
    requestFleetUpgrade,
    requestRotateToken,
    requestRevokeToken,
    requestDeleteSite,
    requestDeleteSubscription,
  };
}

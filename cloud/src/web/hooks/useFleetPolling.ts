import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  api,
  ApiError,
  isPolicySynced,
  type AuthUser,
  type FleetPolicy,
  type PublicMobileBundle,
  type Site,
  type Source,
} from "../api.js";

export type AuthStatus = "loading" | "signed-out" | "signed-in";

export function useFleetPolling(options: {
  busy: boolean;
  modalOpen: boolean;
  setMobileNavOpen: (open: boolean) => void;
  setError: (msg: string) => void;
  resetModals: () => void;
  onClearInspector: () => void;
  onTogglePalette: () => void;
}) {
  const {
    busy,
    modalOpen,
    setMobileNavOpen,
    setError,
    resetModals,
    onClearInspector,
    onTogglePalette,
  } = options;

  const [auth, setAuth] = useState<AuthStatus>("loading");
  const [user, setUser] = useState<AuthUser | null>(null);
  const [sites, setSites] = useState<Site[]>([]);
  const [sources, setSources] = useState<Source[]>([]);
  const [mobileBundles, setMobileBundles] = useState<PublicMobileBundle[]>([]);
  const [fleetPolicy, setFleetPolicy] = useState<FleetPolicy | null>(null);
  const [lastUpdated, setLastUpdated] = useState<string>("");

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
    resetModals();
    onClearInspector();
  }, [onClearInspector, resetModals, setMobileNavOpen]);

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
    [setError, signedOut],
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
        onTogglePalette();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [auth, onTogglePalette]);

  return {
    auth,
    user,
    sites,
    sources,
    mobileBundles,
    fleetPolicy,
    lastUpdated,
    hasBurstOrPending,
    load,
    signedOut,
    report,
  };
}

import { useCallback, useEffect, useRef, useState } from "react";
import { resolveAuthErrorMessage, type ThemeMode } from "../api.js";
import {
  hashForRoute,
  parseHashRoute,
  type Route,
} from "../components/shell-chrome.js";

const NARROW_MEDIA_QUERY = "(max-width: 720px)";
const OPL_THEME_STORAGE_KEY = "opl-theme";
const OPL_THEME_COOKIE_KEY = "opl_theme";
const THEME_STORAGE_KEY = "opl-netfleet-cloud-theme";
const SIDEBAR_STORAGE_KEY = "opl-netfleet-cloud-sidebar-collapsed";
const SUITE_SUBDOMAINS = new Set([
  "www", "cloud", "workspace", "gateway", "link", "remote", "mailx", "desk", "netfleet", "status",
]);

function resolveOplCookieDomain(): string {
  if (typeof window === "undefined") return "";
  const host = (window.location.hostname || "").trim().toLowerCase();
  if (
    !host ||
    host === "localhost" ||
    host.endsWith(".localhost") ||
    host.endsWith(".github.io") ||
    host.endsWith(".run.app") ||
    host.endsWith(".workers.dev") ||
    /^[0-9.]+$/.test(host) ||
    host.includes(":")
  ) {
    return "";
  }
  const parts = host.split(".");
  if (parts.length >= 3 && SUITE_SUBDOMAINS.has(parts[0]!)) {
    return `.${parts.slice(1).join(".")}`;
  }
  if (parts.length === 2) {
    return `.${host}`;
  }
  return "";
}

function readOplThemeCookie(): ThemeMode | null {
  if (typeof document === "undefined") return null;
  const raw = String(Reflect.get(document, "cookie") ?? "");
  const match = raw.match(/(?:^|;\s*)opl_theme=(light|dark|system)(?:;|$)/);
  return match ? (match[1] as ThemeMode) : null;
}

function writeOplThemeCookie(mode: ThemeMode): void {
  if (typeof document === "undefined") return;
  try {
    const cookieDomain = resolveOplCookieDomain();
    const isHttps = typeof window !== "undefined" && window.location?.protocol === "https:";
    const domainPart = cookieDomain ? `; Domain=${cookieDomain}` : "";
    const securePart = cookieDomain || isHttps ? "; Secure" : "";
    Reflect.set(
      document,
      "cookie",
      `${OPL_THEME_COOKIE_KEY}=${mode}${domainPart}; Path=/; Max-Age=31536000; SameSite=Lax${securePart}`,
    );
  } catch {
    // Ignore restricted cookie contexts.
  }
}

function readInitialThemeMode(): ThemeMode {
  const cookieMode = readOplThemeCookie();
  if (cookieMode === "light" || cookieMode === "dark" || cookieMode === "system") {
    return cookieMode;
  }
  try {
    const oplSaved = window.localStorage.getItem(OPL_THEME_STORAGE_KEY);
    if (oplSaved === "light" || oplSaved === "dark") {
      writeOplThemeCookie(oplSaved);
      return oplSaved;
    }
    const saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    if (saved === "light" || saved === "dark") {
      window.localStorage.setItem(OPL_THEME_STORAGE_KEY, saved);
      writeOplThemeCookie(saved);
      return saved;
    }
    if (saved === "system") {
      return "system";
    }
  } catch {
    // Ignore storage errors.
  }
  return "system";
}

function resolveEffectiveTheme(mode: ThemeMode): "light" | "dark" {
  if (mode === "light" || mode === "dark") return mode;
  return window.matchMedia("(prefers-color-scheme: dark)").matches
    ? "dark"
    : "light";
}

export function useShellChromeState() {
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
  const [sidebarCollapsed, setSidebarCollapsed] = useState<boolean>(() => {
    try {
      return window.localStorage.getItem(SIDEBAR_STORAGE_KEY) === "1";
    } catch {
      return false;
    }
  });
  const [isNarrow, setIsNarrow] = useState(
    () => window.matchMedia(NARROW_MEDIA_QUERY).matches,
  );
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [theme, setTheme] = useState<ThemeMode>(() => readInitialThemeMode());
  const [effectiveTheme, setEffectiveTheme] = useState<"light" | "dark">(() =>
    resolveEffectiveTheme(readInitialThemeMode()),
  );

  const sidebarToggleRef = useRef<HTMLButtonElement>(null);
  const drawerCloseRef = useRef<HTMLButtonElement>(null);
  const accountMenuRef = useRef<HTMLDetailsElement>(null);
  const siteCrumbMenuRef = useRef<HTMLDetailsElement>(null);

  useEffect(() => {
    try {
      window.localStorage.setItem(
        SIDEBAR_STORAGE_KEY,
        sidebarCollapsed ? "1" : "0",
      );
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
    if (isNarrow && mobileNavOpen) {
      drawerCloseRef.current?.focus({ preventScroll: true });
    }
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

  useEffect(() => {
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const apply = (mode: ThemeMode) => {
      const nextEffective = resolveEffectiveTheme(mode);
      setEffectiveTheme(nextEffective);
      document.documentElement.setAttribute("data-theme", nextEffective);
      const meta = document.querySelector<HTMLMetaElement>(
        'meta[name="color-scheme"]',
      );
      if (meta) {
        meta.content = mode === "system" ? "light dark" : mode;
      }
    };

    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, theme);
      if (theme === "system") {
        window.localStorage.removeItem(OPL_THEME_STORAGE_KEY);
      } else {
        window.localStorage.setItem(OPL_THEME_STORAGE_KEY, theme);
      }
    } catch {
      // Ignore storage errors.
    }
    writeOplThemeCookie(theme);
    apply(theme);

    const onSystemChange = () => {
      if (theme === "system") apply("system");
    };
    const onStorage = (ev: StorageEvent) => {
      if (ev.key === OPL_THEME_STORAGE_KEY || ev.key === THEME_STORAGE_KEY) {
        const synced = readInitialThemeMode();
        setTheme(synced);
        apply(synced);
      }
    };
    media.addEventListener("change", onSystemChange);
    window.addEventListener("storage", onStorage);
    return () => {
      media.removeEventListener("change", onSystemChange);
      window.removeEventListener("storage", onStorage);
    };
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

  const cycleTheme = useCallback(() => {
    setTheme((prev) =>
      prev === "system" ? "light" : prev === "light" ? "dark" : "system",
    );
  }, []);

  const toggleExplicitTheme = useCallback(() => {
    const currentEffective = resolveEffectiveTheme(theme);
    const target: "light" | "dark" =
      currentEffective === "dark" ? "light" : "dark";
    const systemPrefers: "light" | "dark" = window.matchMedia(
      "(prefers-color-scheme: dark)",
    ).matches
      ? "dark"
      : "light";
    setTheme(target === systemPrefers ? "system" : target);
  }, [theme]);

  const toggleSidebar = useCallback(() => {
    if (isNarrow) setMobileNavOpen((prev) => !prev);
    else setSidebarCollapsed((prev) => !prev);
  }, [isNarrow]);

  return {
    route,
    navigate,
    error,
    setError,
    toast,
    showToast,
    theme,
    effectiveTheme,
    setTheme,
    cycleTheme,
    toggleExplicitTheme,
    sidebarCollapsed,
    isNarrow,
    mobileNavOpen,
    setMobileNavOpen,
    closeMobileNav,
    toggleSidebar,
    sidebarToggleRef,
    drawerCloseRef,
    accountMenuRef,
    siteCrumbMenuRef,
  };
}

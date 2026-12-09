import { useCallback, useEffect, useRef, useState } from "react";
import { resolveAuthErrorMessage, type ThemeMode } from "../api.js";
import {
  hashForRoute,
  parseHashRoute,
  type Route,
} from "../components/shell-chrome.js";

const NARROW_MEDIA_QUERY = "(max-width: 720px)";
const THEME_STORAGE_KEY = "opl-netfleet-cloud-theme";
const SIDEBAR_STORAGE_KEY = "opl-netfleet-cloud-sidebar-collapsed";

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
  const [theme, setTheme] = useState<ThemeMode>(() => {
    const saved = window.localStorage.getItem(THEME_STORAGE_KEY);
    return saved === "light" || saved === "dark" || saved === "system"
      ? saved
      : "system";
  });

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

  const cycleTheme = useCallback(() => {
    setTheme((prev) =>
      prev === "system" ? "light" : prev === "light" ? "dark" : "system",
    );
  }, []);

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
    setTheme,
    cycleTheme,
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

import {
  OplAppSwitcher,
  OplBrandLockup,
  OplLiquidGlassIcon,
  OplThemeToggle,
} from "../components/OplBrandChrome.js";

export function LoginView({
  busy,
  error,
  effectiveTheme,
  onToggleTheme,
  onLogin,
}: {
  busy: boolean;
  error: string;
  effectiveTheme: "light" | "dark";
  onToggleTheme: () => void;
  onLogin: () => void;
}) {
  return (
    <div className="login-page">
      <header className="login-topbar">
        <nav className="login-topbar-inner" aria-label="One Person Lab 导航">
          <div className="opl-brand-anchor">
            <OplAppSwitcher current="netfleet" />
            <OplBrandLockup product="NetFleet" />
          </div>
          <div className="login-topbar-actions">
            <OplThemeToggle
              effectiveTheme={effectiveTheme}
              onToggle={onToggleTheme}
            />
          </div>
        </nav>
      </header>
      <main className="login-shell">
        <section className="login-card" aria-labelledby="login-title">
          <div className="login-brand">
            <OplLiquidGlassIcon size={38} className="login-brand-icon" />
            <div className="login-heading">
              <span className="login-eyebrow">ONE PERSON LAB · INTELLIGENT NETWORK</span>
              <h1 id="login-title">One Person Lab / NetFleet</h1>
              <p className="muted">多站点智能网关编排、策略分发与加密订阅控制面</p>
            </div>
          </div>
          <div className="form-stack">
            <div className="login-feature-strip">
              <span>Passkey 通行密钥免密</span>
              <span>·</span>
              <span>AES-256-GCM 订阅密封</span>
              <span>·</span>
              <span>多租户严格隔离</span>
            </div>
            {error && (
              <p className="inline-error" role="alert">
                {error}
              </p>
            )}
            <button
              type="button"
              className="btn primary btn-full"
              disabled={busy}
              onClick={onLogin}
            >
              {busy ? "正在跳转至 OPL Cloud…" : "使用 OPL Cloud 通行证登录"}
            </button>
          </div>
        </section>
      </main>
    </div>
  );
}

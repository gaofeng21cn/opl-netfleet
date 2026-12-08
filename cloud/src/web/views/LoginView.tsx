import { BrandMark, IconRefresh, IconShield } from "../charts.js";

export function LoginView({
  busy,
  error,
  onLogin,
}: {
  busy: boolean;
  error: string;
  onLogin: () => void;
}) {
  return (
    <main className="login-shell">
      <section className="login-card" aria-labelledby="login-title">
        <div className="login-brand">
          <BrandMark />
          <div className="login-heading">
            <span className="login-eyebrow">OPL FAMILY NETWORK CONSOLE</span>
            <h1 id="login-title">OPL NetFleet Cloud</h1>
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
  );
}

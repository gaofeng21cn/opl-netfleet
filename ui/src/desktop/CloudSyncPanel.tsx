import { Cloud, CloudOff, Eye, EyeOff, RefreshCw, ShieldCheck, Upload } from 'lucide-react';
import { useEffect, useId, useRef, useState } from 'react';
import { ConfirmDialog } from '../components/ConfirmDialog';
import type { DesktopNetFleetClient } from './client';
import type { RunAction } from './panels';
import type { CloudStatusSnapshot, DesktopSnapshot } from './types';

function formatSyncTime(ts?: number | null): string {
  if (!ts) return '尚未同步';
  return new Date(ts * 1000).toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function defaultDeviceLabel(platform: DesktopSnapshot['runtime']['platform'], cloud?: CloudStatusSnapshot | null): string {
  if (cloud?.name?.trim()) return cloud.name.trim();
  if (cloud?.hostname?.trim()) return cloud.hostname.trim();
  if (platform === 'ipados') return '我的 iPad';
  if (platform === 'ios') return '我的 iPhone';
  return '我的 Mac';
}

export function CloudSyncPanel({
  snapshot,
  client,
  run,
  disabled = false,
  compact = false,
  onManualSetup,
  onOpenSettings,
}: {
  snapshot: DesktopSnapshot;
  client: DesktopNetFleetClient;
  run: RunAction;
  disabled?: boolean;
  compact?: boolean;
  onManualSetup?: () => void;
  onOpenSettings?: () => void;
}) {
  const uid = useId();
  const cloud = snapshot.cloud;
  const connected = Boolean(cloud?.connected);
  const platform = snapshot.runtime.platform;
  const isAppleMobile = platform === 'ios' || platform === 'ipados';
  const deviceClass = isAppleMobile ? 'mobile' : 'desktop';
  const demoMode = Boolean(snapshot.apple?.demoMode);

  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [totpCode, setTotpCode] = useState('');
  const [needs2FA, setNeeds2FA] = useState(false);
  const [deviceName, setDeviceName] = useState(() => defaultDeviceLabel(platform, cloud));
  const [advancedOpen, setAdvancedOpen] = useState(false);
  const [authMode, setAuthMode] = useState<'oauth' | 'grant' | 'token' | 'bundle'>('oauth');
  const [origin, setOrigin] = useState('');
  const [siteId, setSiteId] = useState('');
  const [grantToken, setGrantToken] = useState('');
  const [deviceToken, setDeviceToken] = useState('');
  const [bundleUrl, setBundleUrl] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const [confirmDisconnect, setConfirmDisconnect] = useState(false);
  const totpInputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (cloud?.name && !deviceName) {
      setDeviceName(cloud.name);
    }
  }, [cloud?.name, deviceName]);

  useEffect(() => {
    if (needs2FA) {
      totpInputRef.current?.focus();
    }
  }, [needs2FA]);

  if (connected && cloud) {
    const revAligned =
      cloud.desired_revision == null || cloud.applied_revision === cloud.desired_revision;
    const lastOk = cloud.last_ok !== false;
    const statusLabel = !lastOk ? '同步异常' : revAligned ? '已连接 · 已同步' : '正在同步';

    if (compact) {
      return (
        <section className="nf-cloud-banner" aria-label="OPL Cloud 同步状态">
          <div className="nf-cloud-banner-main">
            <span className={`nf-mac-status-dot ${lastOk ? 'is-running' : 'is-warning'}`} aria-hidden="true" />
            <div>
              <strong>OPL Cloud · {cloud.name || cloud.site_id || '当前设备'}</strong>
              <small>
                {cloud.managed_subscriptions_mode === 'cloud' ? '云端统一托管' : '本地订阅'} · 版本 rev {cloud.applied_revision} · {formatSyncTime(cloud.last_attempted_at)}
              </small>
            </div>
          </div>
          <div className="nf-desktop-inline">
            <button
              type="button"
              className="nf-button-secondary"
              disabled={disabled}
              onClick={() => void run('同步 OPL Cloud', () => client.cloudSync())}
            >
              <RefreshCw aria-hidden="true" />
              立即同步
            </button>
            {onOpenSettings && (
              <button type="button" className="nf-button-secondary" onClick={onOpenSettings}>
                账户与同步设置
              </button>
            )}
          </div>
        </section>
      );
    }

    const canAdopt = cloud.local_subscription_count > 0 && cloud.managed_subscriptions_mode !== 'cloud';
    return (
      <section className="nf-config-section nf-cloud-card" aria-label="OPL Cloud 云端同步">
        <div className="nf-config-section-heading nf-cloud-head">
          <div>
            <div className="nf-desktop-inline">
              <h2>OPL Cloud 自动同步</h2>
              <span className={`nf-qual-pill ${lastOk ? 'is-ok' : 'is-warning'}`}>{statusLabel}</span>
            </div>
            <p>已接入统一订阅资源池与策略配置中心；授权变更与新订阅将自动下发到本设备。</p>
          </div>
          <div className="nf-desktop-inline">
            <button
              type="button"
              className="nf-button-secondary"
              disabled={disabled}
              onClick={() => void run('同步 OPL Cloud', () => client.cloudSync())}
            >
              <RefreshCw aria-hidden="true" />
              立即同步
            </button>
            {canAdopt && !isAppleMobile && (
              <button
                type="button"
                className="nf-button-secondary"
                disabled={disabled}
                onClick={() => void run('上传本地订阅到 OPL Cloud', () => client.cloudAdopt())}
              >
                <Upload aria-hidden="true" />
                上传本地订阅
              </button>
            )}
            <button
              type="button"
              className="nf-button-secondary"
              disabled={disabled}
              onClick={() => setConfirmDisconnect(true)}
            >
              <CloudOff aria-hidden="true" />
              断开连接
            </button>
          </div>
        </div>

        <div className="nf-policy-grid">
          <dl className="nf-cloud-span-full"><dt>设备 / 站点</dt><dd>{cloud.name || cloud.site_id || '已绑定'}{cloud.site_id && cloud.name !== cloud.site_id ? ` · ${cloud.site_id}` : ''}</dd></dl>
          <dl className="nf-cloud-span-full"><dt>服务地址</dt><dd>{cloud.origin || 'https://netfleet.medopl.com'}</dd></dl>
          <dl><dt>托管模式</dt><dd>{cloud.managed_subscriptions_mode === 'cloud' ? '云端自动下发' : `本地管理（${cloud.local_subscription_count} 项）`}</dd></dl>
          <dl><dt>策略版本</dt><dd>订阅 rev {cloud.applied_revision} · 策略 rev {cloud.applied_policy_revision}</dd></dl>
          <dl className="nf-cloud-span-full"><dt>最近同步</dt><dd>{formatSyncTime(cloud.last_attempted_at)}</dd></dl>
        </div>

        {cloud.last_error && (
          <p className="nf-inline-warning" role="alert">最近同步提示：{cloud.last_error}</p>
        )}

        {confirmDisconnect && (
          <ConfirmDialog
            title="断开 OPL Cloud 同步"
            description="将清除本机保存的云端设备凭据并停止自动同步；已缓存的订阅和策略会保留在本地。"
            confirmLabel="确认断开"
            busy={disabled}
            onCancel={() => setConfirmDisconnect(false)}
            onConfirm={() => {
              setConfirmDisconnect(false);
              void run('断开 OPL Cloud 同步', () => client.cloudDisconnect());
            }}
          />
        )}
      </section>
    );
  }

  const submitPrimary = async (event: React.FormEvent) => {
    event.preventDefault();
    setFormError(null);
    const cleanEmail = email.trim();
    const cleanName = deviceName.trim();
    const cleanOrigin = origin.trim();
    const cleanSite = siteId.trim();

    if (authMode === 'bundle') {
      const cleanBundle = bundleUrl.trim();
      if (!cleanBundle) {
        setFormError('请粘贴完整的 OPL Cloud 移动合成订阅链接。');
        return;
      }
      const ok = await run('导入 OPL Cloud 移动订阅', () => client.importMobileBundle(cleanBundle));
      if (ok) setBundleUrl('');
      return;
    }

    if (authMode === 'token') {
      if (!cleanOrigin || !cleanSite || !deviceToken.trim()) {
        setFormError('请完整填写自建 Cloud 地址、站点 ID 与设备令牌。');
        return;
      }
      const ok = await run('绑定 OPL Cloud 设备令牌', () =>
        client.cloudBind({
          origin: cleanOrigin,
          site_id: cleanSite,
          name: cleanName || undefined,
          device_token: deviceToken.trim(),
        }),
      );
      if (ok) setDeviceToken('');
      return;
    }

    if (authMode === 'grant') {
      if (!cleanOrigin || !grantToken.trim()) {
        setFormError('请完整填写自建 Cloud 地址与一次性授权 Token。');
        return;
      }
      const ok = await run('使用授权 Token 接入 Cloud', () =>
        client.cloudEnroll({
          origin: cleanOrigin,
          grant_token: grantToken.trim(),
          site_id: cleanSite || undefined,
          name: cleanName || undefined,
          device_class: deviceClass,
        }),
      );
      if (ok) setGrantToken('');
      return;
    }

    if (!cleanEmail || !password) {
      setFormError('请输入 OPL Cloud 注册邮箱与密码。');
      return;
    }

    try {
      const ok = await run('登录 OPL Cloud 并自动同步', async () => {
        try {
          return await client.cloudEnroll({
            ...(cleanOrigin ? { origin: cleanOrigin } : {}),
            email: cleanEmail,
            password,
            ...(totpCode.trim() ? { totp_code: totpCode.trim() } : {}),
            ...(cleanSite ? { site_id: cleanSite } : {}),
            name: cleanName || undefined,
            device_class: deviceClass,
          });
        } catch (err) {
          const msg = err instanceof Error ? err.message : String(err);
          if (/两步验证|requires_2fa|totp/i.test(msg)) {
            setNeeds2FA(true);
          }
          throw err;
        }
      });
      if (ok) {
        setPassword('');
        setTotpCode('');
      }
    } catch (reason) {
      setFormError(reason instanceof Error ? reason.message : String(reason));
    }
  };

  if (compact) {
    return (
      <section className="nf-cloud-banner" aria-label="登录 OPL Cloud">
        <div className="nf-cloud-banner-main">
          <Cloud aria-hidden="true" />
          <div>
            <strong>登录 OPL Cloud 自动下发订阅与分流策略</strong>
            <small>同一套账号订阅池可在 OpenWrt、macOS、iPhone 与 iPad 之间自动同步。</small>
          </div>
        </div>
        <div className="nf-desktop-inline">
          {onOpenSettings && (
            <button type="button" className="nf-button-primary" onClick={onOpenSettings}>
              前往登录
            </button>
          )}
          {isAppleMobile && !demoMode && (
            <button
              type="button"
              className="nf-button-secondary"
              disabled={disabled}
              onClick={() => void run('进入演示模式', () => client.setDemoMode(true))}
            >
              离线体验（演示模式）
            </button>
          )}
        </div>
      </section>
    );
  }

  return (
    <section className="nf-config-section nf-cloud-card" aria-label="登录 OPL Cloud">
      <div className="nf-config-section-heading">
        <div className="nf-desktop-inline">
          <Cloud aria-hidden="true" />
          <h2>登录 OPL Cloud，自动下发订阅与策略</h2>
        </div>
        <p>使用 OPL 账号登录后，自动分配席位、拉取可用机场订阅并生成智能分流方案，无需手动复制订阅地址。</p>
      </div>

      {formError && (
        <p className="nf-inline-warning" role="alert" aria-live="polite">{formError}</p>
      )}

      <form className="nf-form-rows nf-cloud-form" onSubmit={submitPrimary} noValidate>
        {authMode === 'oauth' && (
          <>
            <div className="nf-form-row">
              <label htmlFor={`${uid}-email`}>
                OPL Cloud 邮箱
                <p>默认通过 cloud.medopl.com 自动发现您的 NetFleet 控制台。</p>
              </label>
              <input
                id={`${uid}-email`}
                name="email"
                type="email"
                autoComplete="username"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                enterKeyHint="next"
                placeholder="name@example.com"
                value={email}
                onChange={e => { setEmail(e.target.value); setFormError(null); }}
                required
              />
            </div>

            <div className="nf-form-row">
              <label htmlFor={`${uid}-password`}>
                登录密码
                <p>仅用于一次性安全换取本机独立设备令牌。</p>
              </label>
              <div className="nf-password-field">
                <input
                  id={`${uid}-password`}
                  name="password"
                  type={showPassword ? 'text' : 'password'}
                  autoComplete="current-password"
                  enterKeyHint={needs2FA ? 'next' : 'done'}
                  placeholder="输入账号密码"
                  value={password}
                  onChange={e => { setPassword(e.target.value); setFormError(null); }}
                  required
                />
                <button
                  type="button"
                  className="nf-icon-button"
                  aria-pressed={showPassword}
                  aria-label={showPassword ? '隐藏密码' : '显示密码'}
                  onClick={() => setShowPassword(v => !v)}
                >
                  {showPassword ? <EyeOff aria-hidden="true" /> : <Eye aria-hidden="true" />}
                </button>
              </div>
            </div>

            {(needs2FA || totpCode.length > 0) && (
              <div className="nf-form-row">
                <label htmlFor={`${uid}-totp`}>
                  两步验证码（2FA）
                  <p>请输入认证器 App 中的 6 位动态数字。</p>
                </label>
                <input
                  ref={totpInputRef}
                  id={`${uid}-totp`}
                  name="totp_code"
                  type="text"
                  inputMode="numeric"
                  autoComplete="one-time-code"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  maxLength={8}
                  enterKeyHint="done"
                  placeholder="6 位数字验证码"
                  value={totpCode}
                  onChange={e => setTotpCode(e.target.value)}
                />
              </div>
            )}

            <div className="nf-form-row">
              <label htmlFor={`${uid}-device-name`}>
                设备显示名称
                <p>在 OPL Cloud 多端控制台识别此设备，可随时修改。</p>
              </label>
              <input
                id={`${uid}-device-name`}
                name="name"
                type="text"
                autoComplete="off"
                placeholder={defaultDeviceLabel(platform, cloud)}
                value={deviceName}
                onChange={e => setDeviceName(e.target.value)}
              />
            </div>
          </>
        )}

        {authMode !== 'oauth' && authMode !== 'bundle' && (
          <>
            <div className="nf-form-row">
              <label htmlFor={`${uid}-origin`}>
                Cloud 服务地址
                <p>填写自建 NetFleet Cloud 控制面的 HTTPS 根地址。</p>
              </label>
              <input
                id={`${uid}-origin`}
                name="origin"
                type="url"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="https://netfleet.example.com"
                value={origin}
                onChange={e => setOrigin(e.target.value)}
              />
            </div>

            <div className="nf-form-row">
              <label htmlFor={`${uid}-site`}>
                站点 ID{authMode === 'grant' ? '（可选）' : ''}
                <p>小写字母、数字和连字符，例如 iphone-pro 或 mac-studio。</p>
              </label>
              <input
                id={`${uid}-site`}
                name="site_id"
                type="text"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="my-device"
                value={siteId}
                onChange={e => setSiteId(e.target.value)}
              />
            </div>

            {authMode === 'grant' ? (
              <div className="nf-form-row">
                <label htmlFor={`${uid}-grant`}>
                  一次性授权 Token
                  <p>在 Cloud 控制台“新增站点 / 绑定设备”生成的 device:enroll 授权令牌。</p>
                </label>
                <input
                  id={`${uid}-grant`}
                  name="grant_token"
                  type="password"
                  autoComplete="off"
                  value={grantToken}
                  onChange={e => setGrantToken(e.target.value)}
                />
              </div>
            ) : (
              <div className="nf-form-row">
                <label htmlFor={`${uid}-devtok`}>
                  预签发设备令牌
                  <p>43 位站点 device_token，适合预先在控制台创建站点的场景。</p>
                </label>
                <input
                  id={`${uid}-devtok`}
                  name="device_token"
                  type="password"
                  autoComplete="off"
                  value={deviceToken}
                  onChange={e => setDeviceToken(e.target.value)}
                />
              </div>
            )}
          </>
        )}

        {authMode === 'bundle' && (
          <div className="nf-form-row">
            <label htmlFor={`${uid}-bundle`}>
              移动端合成订阅链接
              <p>从 OPL Cloud 移动接入页复制的 opl-netfleet:// 或 HTTPS 合流链接。</p>
            </label>
            <input
              id={`${uid}-bundle`}
              name="bundle_url"
              type="password"
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              placeholder="opl-netfleet://bundle?... 或 https://..."
              value={bundleUrl}
              onChange={e => setBundleUrl(e.target.value)}
            />
          </div>
        )}

        <div className="nf-desktop-actions">
          <button type="submit" className="nf-button-primary" disabled={disabled}>
            <ShieldCheck aria-hidden="true" />
            {authMode === 'oauth'
              ? '登录并自动同步'
              : authMode === 'bundle'
                ? '导入移动合成订阅'
                : '接入并同步'}
          </button>

          {authMode === 'oauth' && !needs2FA && (
            <button type="button" className="nf-button-secondary" onClick={() => setNeeds2FA(true)}>
              输入 2FA 验证码
            </button>
          )}

          {isAppleMobile && !snapshot.runtime.configured && !demoMode && (
            <button
              type="button"
              className="nf-button-secondary"
              disabled={disabled}
              onClick={() => void run('开启离线演示模式', () => client.setDemoMode(true))}
            >
              离线体验（演示模式）
            </button>
          )}

          {onManualSetup && (
            <button type="button" className="nf-button-secondary" disabled={disabled} onClick={onManualSetup}>
              手动添加订阅
            </button>
          )}
        </div>
      </form>

      <details
        className="nf-advanced-settings nf-cloud-advanced"
        open={advancedOpen}
        onToggle={e => setAdvancedOpen((e.currentTarget as HTMLDetailsElement).open)}
      >
        <summary>高级接入方式（自建 Cloud / 授权 Token{isAppleMobile ? ' / 移动合成链接' : ''}）</summary>
        <div className="nf-form-rows">
          <div className="nf-form-row">
            <label htmlFor={`${uid}-mode`}>
              接入模式
              <p>日常使用推荐默认“OPL Cloud 账号登录”，其余用于自建实例或预签发设备。</p>
            </label>
            <select
              id={`${uid}-mode`}
              value={authMode}
              onChange={e => {
                setAuthMode(e.target.value as typeof authMode);
                setFormError(null);
              }}
            >
              <option value="oauth">OPL Cloud 账号登录（自动发现）</option>
              <option value="grant">授权 Token 接入（Grant Token）</option>
              <option value="token">预签发设备令牌（Device Token）</option>
              {isAppleMobile && <option value="bundle">移动合成订阅链接（opl-netfleet://）</option>}
            </select>
          </div>

          {authMode === 'oauth' && (
            <div className="nf-form-row">
              <label htmlFor={`${uid}-custom-origin`}>
                自建实例地址（可选）
                <p>留空使用官方 OPL Cloud；自建控制台请填写 HTTPS 根地址。</p>
              </label>
              <input
                id={`${uid}-custom-origin`}
                type="url"
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                placeholder="https://netfleet.medopl.com（留空自动发现）"
                value={origin}
                onChange={e => setOrigin(e.target.value)}
              />
            </div>
          )}
        </div>
      </details>
    </section>
  );
}

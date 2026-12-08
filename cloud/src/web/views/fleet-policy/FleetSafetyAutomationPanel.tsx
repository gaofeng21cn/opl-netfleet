import type { FleetPolicyInput } from "../../api.js";
import { DurationField } from "../../components/form-controls.js";

export function FleetSafetyAutomationPanel({
  draft,
  busy,
  updateDraft,
}: {
  draft: FleetPolicyInput;
  busy: boolean;
  updateDraft: (updater: (prev: FleetPolicyInput) => FleetPolicyInput) => void;
}) {
  return (
      <div className="detail-split">
        <section className="panel" aria-labelledby="fleet-direct-heading">
          <div className="panel-toolbar">
            <div className="panel-title-group">
              <h2 id="fleet-direct-heading">防失联护栏与底层网络加速</h2>
              <span className="trunk-pill-badge is-neutral">全局护栏</span>
            </div>
          </div>
          <div className="fleet-form-section">
            <div className="fleet-toggle-row">
              <div>
                <strong>Tailscale 异地组网直连旁路（推荐常开）</strong>
                <p className="field-hint">
                  硬件级放行 <code>tailscale.com</code> / <code>ts.net</code> 与{" "}
                  <code>UDP 3478 / 40000 / 41641</code>，确保异地组网 P2P 打洞直通，不绕道机场节点。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.tailscale_bypass}
                  disabled={busy}
                  aria-label="启用 Tailscale 异地组网直连旁路"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: {
                        ...prev.safety,
                        tailscale_bypass: event.target.checked,
                      },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>
                  {draft.safety.tailscale_bypass ? "已开启" : "已关闭"}
                </span>
              </label>
            </div>

            <div className="fleet-toggle-row">
              <div>
                <strong>代理流量 QUIC 抑制（UDP/443）</strong>
                <p className="field-hint">
                  阻断代理域名的 UDP 443 请求使其平滑回落至 TCP/HTTP2，消除跨境 UDP 限速导致的音视频缓冲卡顿。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.block_proxy_quic}
                  disabled={busy}
                  aria-label="启用代理流量 QUIC 抑制"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: {
                        ...prev.safety,
                        block_proxy_quic: event.target.checked,
                      },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>
                  {draft.safety.block_proxy_quic ? "已开启" : "已关闭"}
                </span>
              </label>
            </div>

            <div className="fleet-toggle-row">
              <div>
                <strong>直连下载智能 CDN 优选总引擎（推荐常开）</strong>
                <p className="field-hint">
                  为上方设为「默认直连」的系统与主机游戏卡片（Apple、Microsoft、Steam、Xbox、PSN、Switch）提供多 IP 并发测速与国内镜像加速；单一平台可在对应业务卡片上单独切为「普通 DNS 直连」。
                </p>
              </div>
              <label className="fleet-switch-label">
                <input
                  type="checkbox"
                  className="native-switch"
                  checked={draft.safety.direct_cdn_opt !== false}
                  disabled={busy}
                  aria-label="启用直连下载智能 CDN 优选总引擎"
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      safety: {
                        ...prev.safety,
                        direct_cdn_opt: event.target.checked,
                      },
                    }))
                  }
                  {...({ switch: "" } as Record<string, string>)}
                />
                <span>
                  {draft.safety.direct_cdn_opt !== false ? "已开启" : "已关闭"}
                </span>
              </label>
            </div>

            <details className="advanced-box">
              <summary>高级选项：锁定签名规则包版本</summary>
              <div className="advanced-body field-group">
                <label htmlFor="fleet-rule-bundle-pin">
                  规则包版本号（留空自动跟随云端最新签名规则包）
                </label>
                <input
                  id="fleet-rule-bundle-pin"
                  type="text"
                  placeholder="例如 2026.12.05.1（留空自动更新）"
                  value={draft.safety.rule_bundle_pin ?? ""}
                  disabled={busy}
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  onChange={(event) => {
                    const trimmed = event.target.value.trim();
                    updateDraft((prev) => ({
                      ...prev,
                      safety: {
                        ...prev.safety,
                        rule_bundle_pin: trimmed ? trimmed : null,
                      },
                    }));
                  }}
                />
              </div>
            </details>
          </div>
        </section>

        <section className="panel" aria-labelledby="fleet-auto-heading">
          <div className="panel-toolbar">
            <h2 id="fleet-auto-heading">全网自动化调度周期</h2>
          </div>
          <div className="fleet-form-section">
            <div className="form-grid-2">
              <label className="check-field no-top-margin">
                <input
                  type="checkbox"
                  checked={draft.automation.enabled}
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      automation: {
                        ...prev.automation,
                        enabled: event.target.checked,
                      },
                    }))
                  }
                />
                <span>启用后台自动测速选优</span>
              </label>
              <label className="check-field no-top-margin">
                <input
                  type="checkbox"
                  checked={draft.automation.subscription_refresh_enabled}
                  onChange={(event) =>
                    updateDraft((prev) => ({
                      ...prev,
                      automation: {
                        ...prev.automation,
                        subscription_refresh_enabled: event.target.checked,
                      },
                    }))
                  }
                />
                <span>启用定时自动刷新上游订阅</span>
              </label>
            </div>

            <DurationField
              id="fleet-sel-interval"
              label="自动测速选优周期"
              seconds={draft.automation.selection_interval_seconds}
              minSeconds={300}
              maxSeconds={86400}
              disabled={busy}
              presets={[
                [900, "15 分钟"],
                [1800, "30 分钟"],
                [3600, "1 小时"],
                [7200, "2 小时"],
              ]}
              allowedUnits={["minutes", "hours"]}
              onChange={(secs) =>
                updateDraft((prev) => ({
                  ...prev,
                  automation: {
                    ...prev.automation,
                    selection_interval_seconds: secs,
                  },
                }))
              }
            />

            <DurationField
              id="fleet-sub-interval"
              label="上游订阅刷新周期"
              seconds={draft.automation.subscription_refresh_interval_seconds}
              minSeconds={3600}
              maxSeconds={604800}
              disabled={busy}
              presets={[
                [21600, "6 小时"],
                [43200, "12 小时"],
                [86400, "1 天"],
                [259200, "3 天"],
              ]}
              allowedUnits={["hours", "days"]}
              onChange={(secs) =>
                updateDraft((prev) => ({
                  ...prev,
                  automation: {
                    ...prev.automation,
                    subscription_refresh_interval_seconds: secs,
                  },
                }))
              }
            />
          </div>
        </section>
      </div>
  );
}

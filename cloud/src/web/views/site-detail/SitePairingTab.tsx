import type { Site } from "../../api.js";
import { IconKey, IconShield, IconTrash } from "../../charts.js";

export function SitePairingTab({
  site,
  configExample,
  busy,
  onRotateToken,
  onRevokeToken,
  onDeleteSite,
}: {
  site: Site;
  configExample: string;
  busy: boolean;
  onRotateToken: (site: Site) => void;
  onRevokeToken: (site: Site) => void;
  onDeleteSite: (site: Site) => void;
}) {
  return (
            <div className="detail-stack">
              <div className="subpanel">
                <div className="subpanel-head">
                  <div>
                    <h3>设备认证凭据与配对状态</h3>
                    <p className="muted">
                      推荐在路由器管理界面使用 OPL Cloud 通行证账号自动配对；设备凭据经 SHA-256 单向摘要校验，重新签发后旧凭据立即失效。
                    </p>
                    <p className="muted mono-xs">
                      站点标识：<code>{site.id}</code>
                      {site.device_id ? (
                        <>
                          {" "}
                          · 硬件设备标识：<code>{site.device_id}</code>
                        </>
                      ) : null}
                    </p>
                  </div>
                  <div className="header-actions">
                    <button
                      type="button"
                      className="btn primary"
                      disabled={busy}
                      onClick={() => onRotateToken(site)}
                    >
                      <IconKey />
                      <span>
                        {site.token_active ? "重新签发设备凭据" : "签发设备凭据"}
                      </span>
                    </button>
                    {site.token_active && (
                      <button
                        type="button"
                        className="btn secondary"
                        disabled={busy}
                        onClick={() => onRevokeToken(site)}
                      >
                        吊销当前凭据
                      </button>
                    )}
                  </div>
                </div>

                <details className="advanced-box">
                  <summary>查看路由器离线手工接入配置示例</summary>
                  <div className="advanced-body">
                    <div className="terminal-panel">
                      <div className="terminal-bar">
                        <span className="mono-xs">
                          /etc/opl-netfleet/site-sync/config.json（权限 0600）
                        </span>
                        <span className="mono-xs">
                          {site.token_active ? "凭据有效" : "尚未签发凭据"}
                        </span>
                      </div>
                      <pre className="terminal-code">
                        <code>{configExample}</code>
                      </pre>
                    </div>
                  </div>
                </details>

                <div className="callout is-info">
                  <span>
                    <IconShield />{" "}
                    <strong>断网自动保护：</strong>{" "}
                    当云端暂不可达或下发配置未通过本机自检时，路由器会自动保留既有可用订阅与运行规则，绝不中断局域网网络。
                  </span>
                </div>
              </div>

              <div
                className="danger-zone-panel"
                role="region"
                aria-label="危险操作区"
              >
                <div className="danger-zone-copy">
                  <h3>移除此网关站点</h3>
                  <p className="muted">
                    从云端永久移除「{site.name}」（标识 <code>{site.id}</code>
                    ），立即撤销其设备凭据、释放占用的上游并发 IP 席位并清除历史监控快照。路由器本地已有网络连接不会中断。
                  </p>
                </div>
                <button
                  type="button"
                  className="btn danger-outline"
                  disabled={busy}
                  onClick={() => onDeleteSite(site)}
                >
                  <IconTrash />
                  <span>永久删除此站点</span>
                </button>
              </div>
            </div>
  );
}

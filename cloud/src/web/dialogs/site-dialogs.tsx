import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { deriveSlugId, type DeviceClass, type Site } from "../api.js";
import { IconCheck, IconCopy } from "../charts.js";
import { ModalDialog } from "./modal-base.js";

export function ConnectDeviceDialog({
  open,
  existingSites = [],
  busy,
  onClose,
  onManualCreate,
}: {
  open: boolean;
  existingSites?: Site[];
  busy: boolean;
  onClose: () => void;
  onManualCreate: (payload: {
    id: string;
    name: string;
    issueToken: boolean;
  }) => Promise<boolean>;
}) {
  const [manualName, setManualName] = useState("");
  const [customSiteId, setCustomSiteId] = useState("");
  const [issueToken, setIssueToken] = useState(true);
  const [localError, setLocalError] = useState("");
  const [copiedPart, setCopiedPart] = useState<"origin" | "cli" | null>(null);

  const origin = window.location.origin;
  const cliCommand = useMemo(
    () =>
      [
        "printf 'OPL Gateway 邮箱: '; read -r E; printf '密码: '; stty -echo; read -r P; stty echo; echo",
        `printf '{"email":"%s","password":"%s"}\\n' "$E" "$P" | curl --unix-socket /var/run/opl-netfleet/netfleetd.sock -fsS -X POST -H 'Content-Type: application/json' --data-binary @- http://localhost/v1/cloud/enroll`,
      ].join("\n"),
    [],
  );

  useEffect(() => {
    if (!open) {
      setManualName("");
      setCustomSiteId("");
      setLocalError("");
      setIssueToken(true);
      setCopiedPart(null);
    }
  }, [open]);

  const existingSiteIds = useMemo(
    () => existingSites.map((item) => item.id),
    [existingSites],
  );
  const autoSiteId = useMemo(
    () =>
      deriveSlugId(manualName, "", existingSiteIds, {
        prefix: "site",
        allowUnderscore: false,
      }),
    [manualName, existingSiteIds],
  );

  function copy(kind: "origin" | "cli", value: string) {
    void navigator.clipboard
      .writeText(value)
      .then(() => {
        setCopiedPart(kind);
        window.setTimeout(() => setCopiedPart(null), 2000);
      })
      .catch(() => {});
  }

  async function submitManual(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const name = manualName.trim();
    if (!name) {
      setLocalError("请填写站点显示名称。");
      return;
    }
    const id = (customSiteId.trim() || autoSiteId).toLowerCase();
    if (!/^[a-z][a-z0-9-]{1,47}$/.test(id)) {
      setLocalError("站点标识须以小写字母开头，仅含 2–48 位小写字母、数字或连字符。");
      return;
    }
    const ok = await onManualCreate({ id, name, issueToken });
    if (ok) onClose();
  }

  return (
    <ModalDialog
      open={open}
      title="接入新网关站点"
      labelledBy="connect-device-title"
      onClose={onClose}
      className="modal-lg"
    >
      <div className="modal-body form-stack">
        <div className="callout is-info">
          <span>
            无需预先在云端创建站点。在 OpenWrt 路由器端直接使用您当前登录本控制台的{" "}
            <strong>OPL Cloud 通行证账号（即设备端提示的 OPL Gateway 邮箱与密码）</strong>{" "}
            登录即可自动发现并完成认领；路由器仅换取独立设备凭据，不落盘保存账号密码。
          </span>
        </div>

        <ol className="connect-steps">
          <li className="connect-step">
            <span className="connect-step-num" aria-hidden="true">
              1
            </span>
            <div className="connect-step-body">
              <strong>在路由器 LuCI 界面一键配对（推荐）</strong>
              <p className="muted">
                打开 OpenWrt 管理后台「服务 → OPL NetFleet → 系统与更新 → 云端多站点同步」，输入您的 OPL Cloud 邮箱与密码登录即可。
              </p>
              <p className="field-hint">
                如使用自建私有控制面，可在插件高级设置中填入当前控制面地址：
              </p>
              <div className="origin-copy-bar">
                <code className="origin-copy-url">{origin}</code>
                <button
                  type="button"
                  className="btn secondary btn-sm"
                  onClick={() => copy("origin", origin)}
                >
                  {copiedPart === "origin" ? <IconCheck /> : <IconCopy />}
                  <span>{copiedPart === "origin" ? "已复制" : "复制地址"}</span>
                </button>
              </div>
            </div>
          </li>
          <li className="connect-step">
            <span className="connect-step-num" aria-hidden="true">
              2
            </span>
            <div className="connect-step-body">
              <strong>或通过 OpenWrt SSH 终端无痕配对</strong>
              <p className="muted">
                命令会通过隐藏输入读取密码并经本机接口一次性交换设备凭据，避免密码进入进程列表或命令历史：
              </p>
              <div className="terminal-panel">
                <div className="terminal-bar">
                  <span className="mono-xs">OpenWrt 终端命令（/v1/cloud/enroll）</span>
                  <button
                    type="button"
                    className="btn-inline"
                    onClick={() => copy("cli", cliCommand)}
                  >
                    {copiedPart === "cli" ? <IconCheck /> : <IconCopy />}
                    <span>{copiedPart === "cli" ? "已复制" : "复制命令"}</span>
                  </button>
                </div>
                <pre className="terminal-code">
                  <code>{cliCommand}</code>
                </pre>
              </div>
            </div>
          </li>
        </ol>

        <details className="advanced-box">
          <summary>高级选项：离线预注册站点与签发一次性设备凭据</summary>
          <form className="advanced-body form-stack" onSubmit={submitManual}>
            <div className="field-split">
              <div className="field-group">
                <label htmlFor="new-site-name">站点显示名称</label>
                <input
                  id="new-site-name"
                  name="name"
                  type="text"
                  required
                  maxLength={120}
                  value={manualName}
                  onChange={(event) => setManualName(event.target.value)}
                  placeholder="例如：家里主路由 / 实验室网关"
                  autoComplete="off"
                />
              </div>
              <div className="field-group">
                <label htmlFor="new-site-id">站点标识 ID（可选）</label>
                <input
                  id="new-site-id"
                  name="id"
                  type="text"
                  maxLength={48}
                  value={customSiteId}
                  onChange={(event) => setCustomSiteId(event.target.value)}
                  placeholder={`留空自动使用 ${autoSiteId}`}
                  autoComplete="off"
                />
              </div>
            </div>
            <label className="checkbox-inline">
              <input
                type="checkbox"
                checked={issueToken}
                onChange={(event) => setIssueToken(event.target.checked)}
              />
              <span>创建后立即签发一次性设备凭据（Token）</span>
            </label>
            {localError && (
              <p className="inline-error" role="alert">
                {localError}
              </p>
            )}
            <div className="modal-actions">
              <button type="submit" className="btn secondary" disabled={busy}>
                {busy ? "创建中…" : "预注册站点"}
              </button>
            </div>
          </form>
        </details>

        <footer className="modal-actions">
          <button type="button" className="btn primary" onClick={onClose}>
            完成
          </button>
        </footer>
      </div>
    </ModalDialog>
  );
}

export function RenameSiteDialog({
  open,
  site,
  busy,
  onClose,
  onRename,
}: {
  open: boolean;
  site: Site | null;
  busy: boolean;
  onClose: () => void;
  onRename: (
    id: string,
    payload: { name: string; device_class?: DeviceClass },
  ) => Promise<boolean>;
}) {
  const [name, setName] = useState("");
  const [deviceClass, setDeviceClass] = useState<DeviceClass>("router");
  const [localError, setLocalError] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open && site) {
      setName(site.name);
      setDeviceClass(site.device_class ?? "router");
      setLocalError("");
    }
  }, [open, site]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!site) return;
    const trimmed = name.trim();
    if (!trimmed) {
      setLocalError("请填写站点显示名称。");
      return;
    }
    if (trimmed.length > 120) {
      setLocalError("站点显示名称长度不能超过 120 个字符。");
      return;
    }
    const ok = await onRename(site.id, {
      name: trimmed,
      device_class: deviceClass,
    });
    if (ok) onClose();
  }

  return (
    <ModalDialog
      open={open && !!site}
      title={site ? `编辑站点 · ${site.name}` : "编辑站点"}
      labelledBy="rename-site-title"
      initialFocusRef={inputRef}
      onClose={onClose}
      className="modal-sm"
    >
      <form className="modal-body form-stack" onSubmit={submit}>
        <div className="field-group">
          <label htmlFor="rename-site-name">站点显示名称</label>
          <input
            ref={inputRef}
            id="rename-site-name"
            name="name"
            type="text"
            required
            maxLength={120}
            value={name}
            onChange={(event) => setName(event.target.value)}
            placeholder="例如：主节点网关"
            autoComplete="off"
          />
          <p className="field-hint">
            不会影响设备 ID（<code>{site?.id ?? ""}</code>）或已签发的设备凭据。
          </p>
        </div>
        <div className="field-group">
          <label htmlFor="rename-site-class">设备类型</label>
          <select
            id="rename-site-class"
            name="device_class"
            value={deviceClass}
            onChange={(event) => setDeviceClass(event.target.value as DeviceClass)}
          >
            <option value="router">路由器网关（7×24 常驻在线监控）</option>
            <option value="desktop">桌面端（macOS）</option>
            <option value="mobile">移动设备（用就显示 · 休眠自动隐藏）</option>
          </select>
          <p className="field-hint">
            设为「移动设备」后，设备未启用隧道休眠时不显示在站点总览/侧边栏，也不触发离线告警。
          </p>
        </div>
        {localError && (
          <p className="inline-error" role="alert">
            {localError}
          </p>
        )}
        <footer className="modal-actions">
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={onClose}
          >
            取消
          </button>
          <button type="submit" className="btn primary" disabled={busy}>
            {busy ? "保存中…" : "保存设置"}
          </button>
        </footer>
      </form>
    </ModalDialog>
  );
}

export function TokenRevealDialog({
  issued,
  site,
  onClose,
}: {
  issued: { id: string; device_token: string } | null;
  site?: Site;
  onClose: () => void;
}) {
  const [copiedPart, setCopiedPart] = useState<"token" | "config" | null>(null);

  useEffect(() => {
    setCopiedPart(null);
  }, [issued]);

  const configSnippet = useMemo(() => {
    if (!issued) return "";
    const sections = Object.fromEntries(
      (site?.grants.length ? site.grants : ["provider-a"]).map((id) => [
        id,
        id.replace(/-/g, "_"),
      ]),
    );
    return JSON.stringify(
      {
        enabled: true,
        origin: window.location.origin,
        site_id: issued.id,
        token: issued.device_token,
        sections,
      },
      null,
      2,
    );
  }, [issued, site]);

  function copy(kind: "token" | "config", value: string) {
    void navigator.clipboard
      .writeText(value)
      .then(() => {
        setCopiedPart(kind);
        window.setTimeout(() => setCopiedPart(null), 2000);
      })
      .catch(() => {});
  }

  return (
    <ModalDialog
      open={!!issued}
      title={issued ? `设备 Token 已签发 · ${issued.id}` : "设备 Token"}
      labelledBy="token-dialog-title"
      onClose={onClose}
      className="modal-lg"
    >
      {issued && (
        <div className="modal-body form-stack">
          <div className="callout is-warn">
            该一次性设备密钥仅在本次显示，服务端数据库只保存单向 SHA-256 哈希。关闭前请复制并写入目标路由器私有配置文件。
          </div>
          <div className="terminal-panel">
            <div className="terminal-bar">
              <span className="mono-xs">一次性设备 BEARER TOKEN</span>
              <button
                type="button"
                className="btn-inline"
                onClick={() => copy("token", issued.device_token)}
              >
                {copiedPart === "token" ? <IconCheck /> : <IconCopy />}
                <span>{copiedPart === "token" ? "已复制" : "复制 Token"}</span>
              </button>
            </div>
            <pre className="terminal-code">
              <code>{issued.device_token}</code>
            </pre>
          </div>
          <div className="terminal-panel">
            <div className="terminal-bar">
              <span className="mono-xs">
                /etc/opl-netfleet/site-sync/config.json（权限 0600）
              </span>
              <button
                type="button"
                className="btn-inline"
                onClick={() => copy("config", configSnippet)}
              >
                {copiedPart === "config" ? <IconCheck /> : <IconCopy />}
                <span>{copiedPart === "config" ? "已复制" : "复制配置 JSON"}</span>
              </button>
            </div>
            <pre className="terminal-code">
              <code>{configSnippet}</code>
            </pre>
          </div>
          <footer className="modal-actions">
            <button type="button" className="btn primary" onClick={onClose}>
              我已保存，完成
            </button>
          </footer>
        </div>
      )}
    </ModalDialog>
  );
}

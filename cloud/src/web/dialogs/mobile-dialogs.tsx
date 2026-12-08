import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import {
  formatBillingLabel,
  formatMobileProfileSlug,
  formatMobileProfileTitle,
  formatSeatSummary,
  formatSourceDisplay,
  suggestDefaultMobileBundleName,
  type MobileBundleInput,
  type MobileProviderDelivery,
  type PublicMobileBundle,
  type Source,
} from "../api.js";
import { IconCheck, IconCopy } from "../charts.js";
import { ModalDialog } from "./modal-base.js";

function availableSeatsForBundle(
  src: Source,
  editingBundle: PublicMobileBundle | null,
): number | null {
  if (src.max_concurrent_ips == null) return null;
  const currentlyHeld =
    editingBundle &&
    editingBundle.token_active &&
    editingBundle.grants.includes(src.id)
      ? editingBundle.reserved_ips
      : 0;
  const usedByOthers = Math.max(0, (src.allocated_ips ?? 0) - currentlyHeld);
  return Math.max(0, src.max_concurrent_ips - usedByOthers);
}

export function MobileBundleDialog({
  open,
  bundle,
  existingBundles = [],
  sources,
  busy,
  onClose,
  onSubmit,
}: {
  open: boolean;
  bundle: PublicMobileBundle | null;
  existingBundles?: PublicMobileBundle[];
  sources: Source[];
  busy: boolean;
  onClose: () => void;
  onSubmit: (payload: MobileBundleInput) => Promise<boolean>;
}) {
  const [bundleSlug, setBundleSlug] = useState("");
  const [name, setName] = useState("");
  const [reservedIps, setReservedIps] = useState(1);
  const [grants, setGrants] = useState<string[]>([]);
  const [roles, setRoles] = useState<Record<string, "primary" | "reserve">>({});
  const [delivery, setDelivery] = useState<MobileProviderDelivery>("proxy_url");
  const [bypassText, setBypassText] = useState("");
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    if (!open) return;
    setLocalError("");
    if (bundle) {
      setBundleSlug(bundle.id);
      setName(bundle.name);
      setReservedIps(bundle.reserved_ips);
      setGrants([...bundle.grants]);
      setRoles({ ...bundle.provider_roles });
      setDelivery(bundle.provider_delivery);
      setBypassText(bundle.bypass_ssids.join(", "));
    } else {
      setBundleSlug("");
      setName(suggestDefaultMobileBundleName(existingBundles));
      setReservedIps(1);
      setGrants([]);
      setRoles({});
      setDelivery("proxy_url");
      setBypassText("");
    }
  }, [open, bundle, existingBundles]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const trimmedName = name.trim();
    const trimmedId = bundleSlug.trim();
    if (!bundle && trimmedId && !/^[a-z][a-z0-9_-]{1,47}$/.test(trimmedId)) {
      setLocalError("自定义订阅标识须以小写字母开头，仅含 2–48 位小写字母、数字、下划线或连字符。");
      return;
    }
    if (!trimmedName) {
      setLocalError("请填写移动设备订阅名称。");
      return;
    }
    if (!Number.isInteger(reservedIps) || reservedIps < 1 || reservedIps > 64) {
      setLocalError("预留并发 IP 席位数须为 1–64 的整数。");
      return;
    }
    if (grants.length === 0) {
      setLocalError("请至少勾选 1 条有可用席位的上游机场订阅。");
      return;
    }
    const bypassSsids = bypassText
      .split(/[,，\n]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    if (
      bypassSsids.length > 16 ||
      bypassSsids.some(
        (s) =>
          s.length > 32 ||
          /[:,]/.test(s) ||
          s.toLowerCase() === "default" ||
          s.toLowerCase() === "cellular",
      )
    ) {
      setLocalError("绕过 Wi-Fi SSID 最多 16 个，且单名称不可含冒号或保留词 default/cellular。");
      return;
    }
    for (const gid of grants) {
      const src = sources.find((s) => s.id === gid);
      if (!src) continue;
      const avail = availableSeatsForBundle(src, bundle);
      if (avail !== null && avail < reservedIps) {
        setLocalError(
          `订阅「${formatSourceDisplay(src)}」仅剩 ${avail} 个可用并发 IP 席位，无法分配 ${reservedIps} 个席位。`,
        );
        return;
      }
    }
    const cleanRoles: Record<string, "primary" | "reserve"> = {};
    for (const gid of grants) {
      cleanRoles[gid] = roles[gid] ?? "primary";
    }
    const ok = await onSubmit({
      ...(bundle ? {} : trimmedId ? { id: trimmedId } : {}),
      name: trimmedName,
      reserved_ips: reservedIps,
      grants: [...new Set(grants)].sort(),
      provider_roles: cleanRoles,
      provider_delivery: delivery,
      bypass_ssids: [...new Set(bypassSsids)],
    });
    if (ok) onClose();
  }

  return (
    <ModalDialog
      open={open}
      title={bundle ? `编辑移动设备订阅 · ${bundle.name}` : "新建移动设备订阅"}
      labelledBy="mobile-bundle-dialog-title"
      onClose={onClose}
      className="modal-lg"
    >
      <form className="modal-body form-stack" onSubmit={submit}>
        <div className="callout is-info">
          <span>
            从上游订阅池勾选要纳入此设备包的机场子集并设定角色：并发席位已满的订阅会自动锁定；同时包含「主用」与「灾备」时，主用组走 <code>smart</code> 零探测优选，灾备组保持零流量休眠，仅在主用全部不可用时自动接管。
          </span>
        </div>

        <div className="field-split">
          <div className="field-group">
            <label htmlFor="mb-name">移动订阅名称</label>
            <input
              id="mb-name"
              type="text"
              required
              maxLength={120}
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="例如：主力手机与笔电 / 出差备用"
              autoComplete="off"
            />
          </div>
          <div className="field-group">
            <label htmlFor="mb-ips">预留并发 IP 席位（同时在外网在线设备数）</label>
            <input
              id="mb-ips"
              type="number"
              min={1}
              max={64}
              required
              value={reservedIps}
              onChange={(e) => setReservedIps(Math.max(1, Number(e.target.value) || 1))}
            />
          </div>
        </div>

        <div className="field-group">
          <label>选择纳入的上游订阅与主备角色</label>
          <div className="table-wrapper">
            <table className="data-table is-compact">
              <thead>
                <tr>
                  <th scope="col">纳入</th>
                  <th scope="col">上游订阅</th>
                  <th scope="col">计费与并发席位余量</th>
                  <th scope="col">角色</th>
                </tr>
              </thead>
              <tbody>
                {sources.map((src) => {
                  const checked = grants.includes(src.id);
                  const avail = availableSeatsForBundle(src, bundle);
                  const insufficient = avail !== null && avail < reservedIps;
                  const seatInfo = formatSeatSummary(src);
                  const hasPrimaryChecked = grants.some(
                    (gid) => gid !== src.id && (roles[gid] ?? "primary") === "primary",
                  );
                  const fallbackDefaultRole =
                    src.billing === "buyout" && hasPrimaryChecked ? "reserve" : "primary";
                  const role = roles[src.id] ?? fallbackDefaultRole;
                  return (
                    <tr key={src.id}>
                      <td>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={insufficient && !checked}
                          aria-label={`将 ${formatSourceDisplay(src)} 纳入移动设备订阅`}
                          onChange={() => {
                            if (checked) {
                              setGrants((prev) => prev.filter((id) => id !== src.id));
                            } else {
                              setGrants((prev) => [...prev, src.id]);
                              setRoles((prev) => ({
                                ...prev,
                                [src.id]: prev[src.id] ?? fallbackDefaultRole,
                              }));
                            }
                          }}
                        />
                      </td>
                      <th scope="row">
                        <strong>{formatSourceDisplay(src)}</strong>
                        <div className="mono-xs muted">{src.id}</div>
                      </th>
                      <td>
                        <span className="exit-chip">{formatBillingLabel(src.billing)}</span>{" "}
                        <span
                          className={
                            seatInfo.full || insufficient
                              ? "rev-pill is-pending tabular"
                              : "rev-pill is-synced tabular"
                          }
                        >
                          {seatInfo.label}
                        </span>
                      </td>
                      <td>
                        <select
                          className="compact-select"
                          value={role}
                          disabled={!checked}
                          onChange={(e) =>
                            setRoles((prev) => ({
                              ...prev,
                              [src.id]: e.target.value === "reserve" ? "reserve" : "primary",
                            }))
                          }
                        >
                          <option value="primary">主用（日常智能优选）</option>
                          <option value="reserve">灾备（主用全断时唤醒，平时 0 流量）</option>
                        </select>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>

        <div className="field-group">
          <label htmlFor="mb-ssids">
            回家 / 办公室 Wi-Fi 自动直连释放席位（可选，多个 Wi-Fi 名称用逗号分隔）
          </label>
          <input
            id="mb-ssids"
            type="text"
            value={bypassText}
            onChange={(e) => setBypassText(e.target.value)}
            placeholder="例如：Home-WiFi, Office-5G（连入已纳管路由器的 Wi-Fi 时自动直连释放并发席位）"
            autoComplete="off"
          />
        </div>

        <details className="advanced-box">
          <summary>高级选项（节点脱敏下发方式与自定义标识）</summary>
          <div className="advanced-body field-split">
            <div className="field-group">
              <label htmlFor="mb-delivery">节点下发模式</label>
              <select
                id="mb-delivery"
                value={delivery}
                onChange={(e) =>
                  setDelivery(e.target.value === "direct_url" ? "direct_url" : "proxy_url")
                }
              >
                <option value="proxy_url">
                  云端脱敏代理（推荐：隐藏原始机场链接 + 多账号自动去重）
                </option>
                <option value="direct_url">直连原始机场链接</option>
              </select>
            </div>
            {!bundle ? (
              <div className="field-group">
                <label htmlFor="mb-id">自定义标识（可选）</label>
                <input
                  id="mb-id"
                  type="text"
                  maxLength={48}
                  value={bundleSlug}
                  onChange={(e) => setBundleSlug(e.target.value)}
                  placeholder="留空自动生成，如 netfleet-mobile"
                  autoComplete="off"
                />
              </div>
            ) : (
              <div className="field-group">
                <label>订阅标识</label>
                <input type="text" value={bundle.id} disabled />
              </div>
            )}
          </div>
        </details>

        {localError && (
          <p className="inline-error" role="alert">
            {localError}
          </p>
        )}

        <footer className="modal-actions">
          <button type="button" className="btn secondary" disabled={busy} onClick={onClose}>
            取消
          </button>
          <button type="submit" className="btn primary" disabled={busy}>
            {busy ? "保存中…" : bundle ? "保存配置" : "创建并生成导入链接"}
          </button>
        </footer>
      </form>
    </ModalDialog>
  );
}

export function MobileBundleUrlDialog({
  issued,
  onClose,
}: {
  issued: { bundle: PublicMobileBundle; bundle_token: string } | null;
  onClose: () => void;
}) {
  const [copiedPart, setCopiedPart] = useState<"stash" | "mihomo" | null>(null);

  useEffect(() => {
    setCopiedPart(null);
  }, [issued]);

  const urls = useMemo(() => {
    if (!issued) return null;
    const origin = window.location.origin;
    const slug = formatMobileProfileSlug(issued.bundle.id);
    const title = formatMobileProfileTitle(issued.bundle.name);
    const stashUrl = `${origin}/api/v1/mobile/${issued.bundle_token}/${slug}.yaml`;
    const mihomoUrl = `${origin}/api/v1/mobile/${issued.bundle_token}/${slug}.yaml?target=mihomo`;
    const stashDeepLink = `stash://install-config?url=${encodeURIComponent(stashUrl)}&name=${encodeURIComponent(title)}`;
    return { stashUrl, mihomoUrl, stashDeepLink };
  }, [issued]);

  function copy(kind: "stash" | "mihomo", value: string) {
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
      open={Boolean(issued && urls)}
      title={issued ? `移动合成订阅链接已就绪 · ${issued.bundle.name}` : "移动合成订阅链接"}
      labelledBy="mobile-url-dialog-title"
      onClose={onClose}
      className="modal-lg"
    >
      {issued && urls && (
        <div className="modal-body form-stack">
          <div className="callout is-warn">
            该专属订阅链接内含一次性展示的 43 位独立吊销凭据（数据库仅存 SHA-256 摘要，不暴露原始机场地址）。请在 iOS / macOS 的 Stash 中一键导入或复制保存；日后若设备遗失，可随时单独吊销或轮转该链接并立即释放并发 IP 席位。
          </div>

          <div className="inline-actions">
            <a className="btn primary" href={urls.stashDeepLink}>
              在 Stash 中一键安装此配置
            </a>
            <button
              type="button"
              className="btn secondary"
              onClick={() => copy("stash", urls.stashUrl)}
            >
              {copiedPart === "stash" ? <IconCheck /> : <IconCopy />}
              <span>{copiedPart === "stash" ? "已复制 Stash 链接" : "复制 Stash 订阅 URL"}</span>
            </button>
          </div>

          <div className="terminal-panel">
            <div className="terminal-bar">
              <span className="mono-xs">Stash 专属订阅地址（含 smart 零探测优选 + 按量灾备 lazy）</span>
              <button
                type="button"
                className="btn-inline"
                onClick={() => copy("stash", urls.stashUrl)}
              >
                {copiedPart === "stash" ? <IconCheck /> : <IconCopy />}
                <span>{copiedPart === "stash" ? "已复制" : "复制 URL"}</span>
              </button>
            </div>
            <pre className="terminal-code">
              <code>{urls.stashUrl}</code>
            </pre>
          </div>

          <div className="terminal-panel">
            <div className="terminal-bar">
              <span className="mono-xs">Mihomo / Clash.Meta 兼容订阅地址（可选）</span>
              <button
                type="button"
                className="btn-inline"
                onClick={() => copy("mihomo", urls.mihomoUrl)}
              >
                {copiedPart === "mihomo" ? <IconCheck /> : <IconCopy />}
                <span>{copiedPart === "mihomo" ? "已复制" : "复制 URL"}</span>
              </button>
            </div>
            <pre className="terminal-code">
              <code>{urls.mihomoUrl}</code>
            </pre>
          </div>

          <footer className="modal-actions">
            <button type="button" className="btn primary" onClick={onClose}>
              我已导入或保存，完成
            </button>
          </footer>
        </div>
      )}
    </ModalDialog>
  );
}

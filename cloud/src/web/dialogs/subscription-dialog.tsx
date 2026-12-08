import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import { deriveSlugId, formatSeatSummary, formatSourceDisplay, type Source } from "../api.js";
import { IconEye } from "../charts.js";
import { ModalDialog } from "./modal-base.js";

export function SubscriptionDialog({
  open,
  source,
  existingSources = [],
  busy,
  onClose,
  onSubmit,
}: {
  open: boolean;
  source?: Source | null;
  existingSources?: Source[];
  busy: boolean;
  onClose: () => void;
  onSubmit: (payload: {
    id?: string;
    name: string;
    alias?: string;
    url: string;
    user_agent?: string;
    info_url?: string;
    quota_reset_day?: number | null;
    max_concurrent_ips?: number | null;
    billing?: "subscription" | "buyout" | null;
  }) => Promise<boolean>;
}) {
  const [nameInput, setNameInput] = useState("");
  const [aliasInput, setAliasInput] = useState("");
  const [urlInput, setUrlInput] = useState("");
  const [customId, setCustomId] = useState("");
  const [showUrl, setShowUrl] = useState(false);
  const [localError, setLocalError] = useState("");
  const formRef = useRef<HTMLFormElement>(null);
  const nameRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (open) {
      setNameInput(source?.name ?? "");
      setAliasInput(source?.alias ?? "");
      setUrlInput("");
      setCustomId("");
      setShowUrl(false);
      setLocalError("");
    } else {
      formRef.current?.reset();
    }
  }, [open, source]);

  const existingIds = useMemo(
    () => existingSources.map((item) => item.id),
    [existingSources],
  );

  const autoId = useMemo(
    () =>
      deriveSlugId(
        aliasInput.trim() ? `${nameInput}-${aliasInput}` : nameInput,
        urlInput,
        existingIds,
        { prefix: "sub", allowUnderscore: true },
      ),
    [nameInput, aliasInput, urlInput, existingIds],
  );

  const effectiveId = source ? source.id : customId.trim().toLowerCase() || autoId;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const data = new FormData(event.currentTarget);
    const name = nameInput.trim();
    const alias = aliasInput.trim();
    const url = urlInput.trim();
    const id = effectiveId;
    const userAgent = String(data.get("user_agent") ?? "").trim();
    const infoUrl = String(data.get("info_url") ?? "").trim();
    const resetDayRaw = String(data.get("quota_reset_day") ?? "").trim();
    const quotaResetDay = resetDayRaw ? Number(resetDayRaw) : null;
    const maxIpsRaw = String(data.get("max_concurrent_ips") ?? "").trim();
    const maxConcurrentIps = maxIpsRaw ? Number(maxIpsRaw) : null;
    const billingRaw = String(data.get("billing") ?? "").trim();
    const billing: "subscription" | "buyout" | null =
      billingRaw === "subscription" || billingRaw === "buyout"
        ? billingRaw
        : null;

    if (!name) {
      setLocalError("请填写机场或订阅显示名称。");
      return;
    }
    if (!source && !/^[a-z][a-z0-9_-]{1,47}$/.test(id)) {
      setLocalError("自定义订阅标识须以小写字母开头，仅含 2–48 位小写字母、数字、下划线或连字符。");
      return;
    }
    if ((!source || url.length > 0) && !url.startsWith("https://")) {
      setLocalError("订阅链接必须以 https:// 开头，且不可包含内嵌账号密码。");
      return;
    }
    if (infoUrl.length > 0 && !infoUrl.startsWith("https://")) {
      setLocalError("独立流量查询地址必须以 https:// 开头。");
      return;
    }
    if (
      quotaResetDay !== null &&
      (!Number.isInteger(quotaResetDay) || quotaResetDay < 1 || quotaResetDay > 31)
    ) {
      setLocalError("每月流量重置日须为 1–31 的整数。");
      return;
    }
    if (
      maxConcurrentIps !== null &&
      (!Number.isInteger(maxConcurrentIps) ||
        maxConcurrentIps < 1 ||
        maxConcurrentIps > 1024)
    ) {
      setLocalError("并发 IP 席位上限须为 1–1024 的整数（留空代表不限制）。");
      return;
    }
    const ok = await onSubmit({
      id: source ? undefined : id,
      name,
      alias,
      url,
      user_agent: userAgent || "clash.meta",
      ...(infoUrl ? { info_url: infoUrl } : {}),
      quota_reset_day: quotaResetDay,
      max_concurrent_ips: maxConcurrentIps,
      billing,
    });
    if (ok) onClose();
  }

  return (
    <ModalDialog
      open={open}
      title={source ? `编辑上游订阅 · ${formatSourceDisplay(source)}` : "添加上游加密订阅"}
      labelledBy="sub-dialog-title"
      initialFocusRef={nameRef}
      onClose={onClose}
      className="modal-md"
    >
      <form ref={formRef} key={source?.id ?? "new"} className="modal-body form-stack" onSubmit={submit}>
        <div className="field-split">
          <div className="field-group">
            <label htmlFor="sub-name">机场 / 订阅名称</label>
            <input
              ref={nameRef}
              id="sub-name"
              name="name"
              type="text"
              required
              maxLength={120}
              value={nameInput}
              onChange={(event) => setNameInput(event.target.value)}
              placeholder="例如：主力专线 / Kuromis"
              autoComplete="off"
            />
          </div>
          <div className="field-group">
            <label htmlFor="sub-alias">多账号备注（可选）</label>
            <input
              id="sub-alias"
              name="alias"
              type="text"
              maxLength={120}
              value={aliasInput}
              onChange={(event) => setAliasInput(event.target.value)}
              placeholder="例如：Gmail 账户"
              autoComplete="off"
            />
          </div>
        </div>

        <div className="field-group">
          <label htmlFor="sub-url">HTTPS 订阅链接</label>
          <div className="composite-field">
            <input
              id="sub-url"
              name="url"
              type={showUrl ? "url" : "password"}
              autoComplete="off"
              required={!source}
              maxLength={2048}
              value={urlInput}
              onChange={(event) => setUrlInput(event.target.value)}
              placeholder={
                source
                  ? "留空则保留当前已加密链接"
                  : "https://provider.example.invalid/subscribe?..."
              }
            />
            <button
              type="button"
              className="composite-action-btn"
              aria-label={showUrl ? "隐藏订阅链接" : "显示订阅链接"}
              onClick={() => setShowUrl((prev) => !prev)}
            >
              <IconEye open={showUrl} />
            </button>
          </div>
          <p className="field-hint">
            使用 AES-256-GCM 信封加密存储，保存后永不向浏览器回显明文
            {!source ? (
              <>
                {" · 自动生成标识："}
                <code>{effectiveId}</code>
              </>
            ) : null}
          </p>
        </div>

        <div className="field-split">
          <div className="field-group">
            <label htmlFor="sub-max-ips">并发 IP 席位上限（留空不限）</label>
            <input
              id="sub-max-ips"
              name="max_concurrent_ips"
              type="number"
              min={1}
              max={1024}
              defaultValue={source?.max_concurrent_ips ?? ""}
              placeholder="例如：2 或 5，留空不限制"
            />
          </div>
          <div className="field-group">
            <label htmlFor="sub-billing">计费类型</label>
            <select
              id="sub-billing"
              name="billing"
              defaultValue={source?.billing ?? ""}
            >
              <option value="">未标注</option>
              <option value="subscription">包月套餐（按周期重置流量）</option>
              <option value="buyout">按量买断（无周期清零）</option>
            </select>
          </div>
        </div>

        <details className="advanced-box">
          <summary>高级选项（每月重置日、客户端 UA、用量地址与自定义标识）</summary>
          <div className="advanced-body form-stack">
            <div className="field-split">
              <div className="field-group">
                <label htmlFor="sub-reset-day">每月流量重置日（1–31，可选）</label>
                <input
                  id="sub-reset-day"
                  name="quota_reset_day"
                  type="number"
                  min={1}
                  max={31}
                  defaultValue={source?.quota_reset_day ?? ""}
                  placeholder="留空不设置"
                />
              </div>
              <div className="field-group">
                <label htmlFor="sub-ua">拉取客户端标识 (User-Agent)</label>
                <input
                  id="sub-ua"
                  name="user_agent"
                  type="text"
                  maxLength={64}
                  defaultValue={source?.user_agent ?? "clash.meta"}
                  placeholder="clash.meta"
                  autoComplete="off"
                />
              </div>
            </div>
            <div className="field-group">
              <label htmlFor="sub-info-url">独立流量查询地址（可选）</label>
              <input
                id="sub-info-url"
                name="info_url"
                type="url"
                maxLength={2048}
                placeholder={
                  source?.has_info_url
                    ? "留空则保留当前已加密查询地址"
                    : "https://...（仅当机场订阅头不含流量信息时填写）"
                }
                autoComplete="off"
              />
            </div>
            {!source && (
              <div className="field-group">
                <label htmlFor="sub-id">自定义英文标识（可选）</label>
                <input
                  id="sub-id"
                  name="id"
                  type="text"
                  maxLength={48}
                  value={customId}
                  onChange={(event) => setCustomId(event.target.value)}
                  placeholder={`留空自动使用 ${autoId}`}
                  autoComplete="off"
                />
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
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={onClose}
          >
            取消
          </button>
          <button type="submit" className="btn primary" disabled={busy}>
            {busy ? "保存中…" : source ? "保存修改" : "加密并添加"}
          </button>
        </footer>
      </form>
    </ModalDialog>
  );
}

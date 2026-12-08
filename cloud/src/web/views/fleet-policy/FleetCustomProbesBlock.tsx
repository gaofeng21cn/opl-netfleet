import { useMemo, useState, type FormEvent } from "react";
import {
  deriveSlugId,
  type FleetPolicyInput,
  type FleetPolicyProbe,
} from "../../api.js";
import { IconPlus } from "../../charts.js";

export function FleetCustomProbesBlock({
  draft,
  customProbes,
  cardChoices,
  busy,
  onError,
  updateDraft,
}: {
  draft: FleetPolicyInput;
  customProbes: FleetPolicyProbe[];
  cardChoices: { id: string; label: string }[];
  busy: boolean;
  onError: (msg: string) => void;
  updateDraft: (updater: (prev: FleetPolicyInput) => FleetPolicyInput) => void;
}) {
  const [newProbeOpen, setNewProbeOpen] = useState(false);
  const [newProbeCustomId, setNewProbeCustomId] = useState("");
  const [newProbeLabel, setNewProbeLabel] = useState("");
  const [newProbeService, setNewProbeService] = useState("overseas-default");
  const [newProbeKind, setNewProbeKind] = useState<"http" | "tls" | "ssh">("http");
  const [newProbeMode, setNewProbeMode] = useState<"required" | "advisory">("advisory");
  const [newProbeUrl, setNewProbeUrl] = useState("");
  const [newProbeHost, setNewProbeHost] = useState("");
  const [newProbePort, setNewProbePort] = useState("443");
  const [newProbeStatus, setNewProbeStatus] = useState("200");
  const [newProbeBody, setNewProbeBody] = useState("");

  const autoProbeId = useMemo(
    () =>
      deriveSlugId(
        newProbeLabel,
        newProbeKind === "http" ? newProbeUrl : newProbeHost,
        draft.service_probes.map((p) => p.id),
        { prefix: "probe", allowUnderscore: false, maxLen: 32 },
      ),
    [newProbeLabel, newProbeKind, newProbeUrl, newProbeHost, draft.service_probes],
  );

  function addCustomProbe(event: FormEvent) {
    event.preventDefault();
    const label = newProbeLabel.trim();
    if (!label) {
      onError("请填写自定义探针显示名称。");
      return;
    }
    const id = (newProbeCustomId.trim() || autoProbeId).toLowerCase();
    if (!/^[a-z0-9][a-z0-9-]{0,63}$/.test(id)) {
      onError("探针标识仅支持小写字母、数字和连字符。");
      return;
    }
    if (draft.service_probes.some((p) => p.id === id)) {
      onError(`探针标识「${id}」已存在。`);
      return;
    }
    if (draft.service_probes.length >= 16) {
      onError("最多支持 16 条业务探针。");
      return;
    }
    let entry: FleetPolicyProbe;
    if (newProbeKind === "http") {
      if (!newProbeUrl.trim().startsWith("https://")) {
        onError("HTTPS 探针目标地址必须以 https:// 开头。");
        return;
      }
      const codes = newProbeStatus
        .split(",")
        .map((x) => Number(x.trim()))
        .filter((x) => Number.isInteger(x) && x >= 100 && x <= 599);
      if (codes.length === 0) {
        onError("请填写合法的预期 HTTP 状态码（如 200 或 200,204）。");
        return;
      }
      entry = {
        id,
        label,
        service: newProbeService,
        enabled: true,
        mode: newProbeMode,
        kind: "http",
        timeout_ms: 8000,
        url: newProbeUrl.trim(),
        method: "GET",
        expected_status: codes.length === 1 ? codes[0] : codes,
        ...(newProbeBody.trim()
          ? { expected_body_contains: newProbeBody.trim() }
          : {}),
      };
    } else {
      const port = Number(newProbePort);
      if (
        !newProbeHost.trim() ||
        !Number.isInteger(port) ||
        port < 1 ||
        port > 65535
      ) {
        onError("TLS / SSH 探针需填写合法主机名与端口号（1–65535）。");
        return;
      }
      entry = {
        id,
        label,
        service: newProbeService,
        enabled: true,
        mode: newProbeMode,
        kind: newProbeKind,
        timeout_ms: 5000,
        host: newProbeHost.trim(),
        port,
        ...(newProbeKind === "tls" ? { verify_cert: true } : {}),
      };
    }
    updateDraft((prev) => ({
      ...prev,
      service_probes: [...prev.service_probes, entry],
    }));
    setNewProbeCustomId("");
    setNewProbeLabel("");
    setNewProbeUrl("");
    setNewProbeHost("");
    setNewProbeBody("");
    setNewProbeOpen(false);
  }

  return (
        <div className="fleet-custom-probes-block">
          <div className="subpanel-head">
            <div className="panel-title-group">
              <strong>自定义业务探针</strong>
              <span className="count-badge tabular">
                {customProbes.length} 条
              </span>
            </div>
            <button
              type="button"
              className="btn secondary btn-sm"
              disabled={busy}
              onClick={() => setNewProbeOpen((prev) => !prev)}
            >
              <IconPlus />
              <span>{newProbeOpen ? "收起表单" : "添加自定义探针"}</span>
            </button>
          </div>

          {customProbes.length > 0 && (
            <div
              tabIndex={0}
              role="region"
              aria-label="自定义业务探针"
              className="table-wrapper"
            >
              <table className="data-table is-compact">
                <thead>
                  <tr>
                    <th scope="col">探针名称</th>
                    <th scope="col">关联业务</th>
                    <th scope="col">检测目标</th>
                    <th scope="col">作用方式</th>
                    <th scope="col" className="col-right">
                      操作
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {customProbes.map((probe) => (
                    <tr key={probe.id}>
                      <th scope="row" className="sticky-col">
                        <strong>{probe.label || probe.id}</strong>
                        <div className="mono-xs muted">{probe.id}</div>
                      </th>
                      <td>
                        <span className="exit-chip">{probe.service}</span>
                      </td>
                      <td>
                        <code>
                          {probe.kind === "http"
                            ? probe.url
                            : `${probe.host}:${probe.port}`}
                        </code>
                      </td>
                      <td>
                        <span className="exit-chip">
                          {probe.mode === "required" ? "准入门槛" : "仅做观测"}
                        </span>
                      </td>
                      <td className="col-right">
                        <div className="inline-actions justify-end">
                          <label className="fleet-switch-label">
                            <input
                              type="checkbox"
                              className="native-switch"
                              checked={probe.enabled}
                              disabled={busy}
                              aria-label={`启用 ${probe.label || probe.id}`}
                              onChange={(event) =>
                                updateDraft((prev) => ({
                                  ...prev,
                                  service_probes: prev.service_probes.map((p) =>
                                    p.id === probe.id
                                      ? { ...p, enabled: event.target.checked }
                                      : p,
                                  ),
                                }))
                              }
                              {...({ switch: "" } as Record<string, string>)}
                            />
                          </label>
                          <button
                            type="button"
                            className="btn danger-outline btn-sm"
                            disabled={busy}
                            onClick={() =>
                              updateDraft((prev) => ({
                                ...prev,
                                service_probes: prev.service_probes.filter(
                                  (p) => p.id !== probe.id,
                                ),
                              }))
                            }
                          >
                            移除
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {newProbeOpen && (
            <form className="probe-create-card" onSubmit={addCustomProbe}>
              <div className="form-grid-3">
                <div className="field-group">
                  <label htmlFor="probe-label">探针名称</label>
                  <input
                    id="probe-label"
                    required
                    placeholder="例如：内网网关可用性"
                    value={newProbeLabel}
                    onChange={(event) => setNewProbeLabel(event.target.value)}
                  />
                </div>
                <div className="field-group">
                  <label htmlFor="probe-service">关联业务卡片</label>
                  <select
                    id="probe-service"
                    value={newProbeService}
                    onChange={(event) => setNewProbeService(event.target.value)}
                  >
                    <option value="overseas-default">海外加速总出口</option>
                    {cardChoices.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.label}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="field-group">
                  <label htmlFor="probe-mode">探针作用</label>
                  <select
                    id="probe-mode"
                    value={newProbeMode}
                    onChange={(event) =>
                      setNewProbeMode(
                        event.target.value as "required" | "advisory",
                      )
                    }
                  >
                    <option value="advisory">仅做观测（不阻断选路）</option>
                    <option value="required">准入门槛（未通过则剔除节点）</option>
                  </select>
                </div>
                <div className="field-group">
                  <label htmlFor="probe-kind">检测协议</label>
                  <select
                    id="probe-kind"
                    value={newProbeKind}
                    onChange={(event) => {
                      const k = event.target.value as "http" | "tls" | "ssh";
                      setNewProbeKind(k);
                      if (k === "ssh" && newProbePort === "443") {
                        setNewProbePort("22");
                      }
                      if (k === "tls" && newProbePort === "22") {
                        setNewProbePort("465");
                      }
                    }}
                  >
                    <option value="http">HTTPS 接口状态</option>
                    <option value="tls">TLS 证书握手</option>
                    <option value="ssh">SSH 端口握手</option>
                  </select>
                </div>

                {newProbeKind === "http" ? (
                  <>
                    <div className="field-group">
                      <label htmlFor="probe-url">HTTPS 检测地址</label>
                      <input
                        id="probe-url"
                        type="url"
                        required
                        placeholder="https://service.example.invalid/health"
                        value={newProbeUrl}
                        onChange={(event) => setNewProbeUrl(event.target.value)}
                      />
                    </div>
                    <div className="field-group">
                      <label htmlFor="probe-status">预期状态码</label>
                      <input
                        id="probe-status"
                        placeholder="200 或 200,204"
                        value={newProbeStatus}
                        onChange={(event) =>
                          setNewProbeStatus(event.target.value)
                        }
                      />
                    </div>
                    <div className="field-group">
                      <label htmlFor="probe-body">预期响应包含文字（可选）</label>
                      <input
                        id="probe-body"
                        placeholder="留空不校验正文"
                        value={newProbeBody}
                        onChange={(event) => setNewProbeBody(event.target.value)}
                      />
                    </div>
                  </>
                ) : (
                  <>
                    <div className="field-group">
                      <label htmlFor="probe-host">目标主机名或 IP</label>
                      <input
                        id="probe-host"
                        required
                        placeholder="git.example.invalid"
                        value={newProbeHost}
                        onChange={(event) => setNewProbeHost(event.target.value)}
                      />
                    </div>
                    <div className="field-group">
                      <label htmlFor="probe-port">端口号</label>
                      <input
                        id="probe-port"
                        type="number"
                        min={1}
                        max={65535}
                        value={newProbePort}
                        onChange={(event) => setNewProbePort(event.target.value)}
                      />
                    </div>
                  </>
                )}

                <div className="field-group">
                  <label htmlFor="probe-custom-id">自定义标识（可选）</label>
                  <input
                    id="probe-custom-id"
                    placeholder={`留空自动使用 ${autoProbeId}`}
                    value={newProbeCustomId}
                    autoCapitalize="none"
                    autoCorrect="off"
                    spellCheck={false}
                    onChange={(event) =>
                      setNewProbeCustomId(event.target.value)
                    }
                  />
                </div>
              </div>
              <div className="inline-actions justify-end">
                <button
                  type="button"
                  className="btn secondary btn-sm"
                  onClick={() => setNewProbeOpen(false)}
                >
                  取消
                </button>
                <button
                  type="submit"
                  className="btn primary btn-sm"
                  disabled={busy}
                >
                  确认添加探针
                </button>
              </div>
            </form>
          )}
        </div>
  );
}

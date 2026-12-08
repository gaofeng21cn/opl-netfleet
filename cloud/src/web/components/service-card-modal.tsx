import { useEffect, useMemo, useRef, useState, type FormEvent } from "react";
import type { AvailableRegion } from "../../contracts.js";
import {
  formatRegionName,
  formatRemainingTTL,
  type HeartbeatServiceCard,
} from "../api.js";
import { IconCheck, IconClose, ServiceRuleGlyph } from "../charts.js";
import { DurationField } from "./form-controls.js";

const TTL_PRESETS: { seconds: number; label: string }[] = [
  { seconds: 1800, label: "30 分钟" },
  { seconds: 7200, label: "2 小时" },
  { seconds: 28800, label: "8 小时" },
  { seconds: 86400, label: "24 小时" },
];

export function CloudServiceCardModal({
  card,
  regions,
  busy,
  onClose,
  onSubmit,
}: {
  card: HeartbeatServiceCard;
  regions: { id: string; name: string; available_count?: number }[];
  busy: boolean;
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const [baseTrunk, setBaseTrunk] = useState<"direct" | "overseas">(
    card.base_trunk,
  );
  const [activation, setActivation] = useState<
    "follow_trunk" | "temporary" | "permanent"
  >(card.activation === "follow_trunk" ? "temporary" : card.activation);
  const [ttlSeconds, setTtlSeconds] = useState(7200);
  const [targetChoice, setTargetChoice] = useState<string>(() => {
    if (card.target_mode === "direct") return "direct";
    if (
      card.target_mode === "region" &&
      (card.manual_region_id || card.region_id)
    ) {
      return `region:${card.manual_region_id || card.region_id}`;
    }
    return "auto";
  });

  useEffect(() => {
    const el = dialogRef.current;
    if (el && !el.open) el.showModal();
  }, []);

  const usableRegions = useMemo(
    () =>
      regions.filter((r) => r.available_count == null || r.available_count > 0),
    [regions],
  );

  async function handleConfirm(event: FormEvent) {
    event.preventDefault();
    const payload: Record<string, unknown> = {
      id: card.id,
      activation,
      reconnect: true,
    };
    if (baseTrunk !== card.base_trunk) {
      payload.base_trunk = baseTrunk;
    }
    if (activation !== "follow_trunk") {
      if (activation === "temporary") {
        payload.ttl_seconds = ttlSeconds;
      }
      if (targetChoice === "direct") {
        payload.target_mode = "direct";
      } else if (targetChoice.startsWith("region:")) {
        payload.target_mode = "region";
        payload.region = targetChoice.slice(7);
      } else {
        payload.target_mode = "auto";
      }
    }
    await onSubmit(payload);
  }

  return (
    <dialog
      ref={dialogRef}
      className="modal"
      onClose={onClose}
      onClick={(e) => {
        if (e.target === dialogRef.current) onClose();
      }}
    >
      <div className="modal-head">
        <div>
          <h2>单站业务策略 · {card.display_name || card.id}</h2>
          <span className="mono-xs muted">
            出厂默认归属：
            {card.preset_trunk === "direct" ? "默认直连" : "海外加速"} ·
            下发后自动刷新活动连接
          </span>
        </div>
        <button
          type="button"
          className="icon-btn"
          aria-label="关闭"
          onClick={onClose}
        >
          <IconClose />
        </button>
      </div>
      <form className="modal-body" onSubmit={(e) => void handleConfirm(e)}>
        <div className="field-group">
          <label>1. 默认归属（未单独切区时的日常通道）</label>
          <div className="segmented-group" role="group" aria-label="默认归属">
            <button
              type="button"
              className={
                baseTrunk === "direct" ? "seg-btn is-active" : "seg-btn"
              }
              onClick={() => setBaseTrunk("direct")}
            >
              默认直连
            </button>
            <button
              type="button"
              className={
                baseTrunk === "overseas" ? "seg-btn is-active" : "seg-btn"
              }
              onClick={() => setBaseTrunk("overseas")}
            >
              海外加速
            </button>
          </div>
        </div>

        <div className="field-group">
          <label>2. 本站点分流方式</label>
          <div
            className="cloud-quick-choice-grid"
            role="radiogroup"
            aria-label="分流方式"
          >
            <button
              type="button"
              className={
                activation === "follow_trunk"
                  ? "cloud-quick-choice is-active"
                  : "cloud-quick-choice"
              }
              onClick={() => setActivation("follow_trunk")}
            >
              <strong>跟随默认归属</strong>
              <span className="mono-xs muted">
                走{baseTrunk === "direct" ? "默认直连" : "海外加速"}，探针休眠
              </span>
            </button>
            <button
              type="button"
              className={
                activation === "temporary"
                  ? "cloud-quick-choice is-active"
                  : "cloud-quick-choice"
              }
              onClick={() => setActivation("temporary")}
            >
              <strong>限时接管</strong>
              <span className="mono-xs muted">到期自动恢复默认归属</span>
            </button>
            <button
              type="button"
              className={
                activation === "permanent"
                  ? "cloud-quick-choice is-active"
                  : "cloud-quick-choice"
              }
              onClick={() => {
                setActivation("permanent");
                if (targetChoice === "direct") setTargetChoice("auto");
              }}
            >
              <strong>常驻独立选优</strong>
              <span className="mono-xs muted">保留专属分组与资格探针</span>
            </button>
          </div>
        </div>

        {activation === "temporary" && (
          <div className="field-group">
            <label>限时接管时长（到期自动归位）</label>
            <div className="preset-pills" role="group" aria-label="限时接管时长">
              {TTL_PRESETS.map((item) => (
                <button
                  key={item.seconds}
                  type="button"
                  className={
                    ttlSeconds === item.seconds
                      ? "preset-pill is-active"
                      : "preset-pill"
                  }
                  onClick={() => setTtlSeconds(item.seconds)}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>
        )}

        {activation !== "follow_trunk" && (
          <div className="field-group">
            <label htmlFor="cloud-card-target">目标出口或地区</label>
            <select
              id="cloud-card-target"
              className="compact-select"
              value={targetChoice}
              onChange={(e) => setTargetChoice(e.target.value)}
            >
              <option value="auto">海外自动选优（按资格与最低延迟）</option>
              {usableRegions.map((reg) => (
                <option key={reg.id} value={`region:${reg.id}`}>
                  锁定地区：{formatRegionName(reg.name, reg.id)}
                </option>
              ))}
              {activation === "temporary" && baseTrunk === "overseas" && (
                <option value="direct">临时强制直连（不经代理）</option>
              )}
            </select>
          </div>
        )}

        <div className="modal-actions">
          {!card.is_custom &&
            (card.trunk_customized || card.activation !== "follow_trunk") && (
              <button
                type="button"
                className="btn secondary mr-auto"
                disabled={busy}
                onClick={() =>
                  void onSubmit({
                    id: card.id,
                    reset_preset: true,
                    reconnect: true,
                  })
                }
              >
                恢复出厂预设
              </button>
            )}
          <button
            type="button"
            className="btn secondary"
            disabled={busy}
            onClick={onClose}
          >
            取消
          </button>
          <button type="submit" className="btn primary" disabled={busy}>
            {busy ? "下发中…" : "立即下发"}
          </button>
        </div>
      </form>
    </dialog>
  );
}

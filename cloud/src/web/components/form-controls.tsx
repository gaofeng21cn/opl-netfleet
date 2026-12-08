import { useEffect, useMemo, useState } from "react";
import { COMMON_FLEET_REGIONS, formatDurationSeconds, formatRegionName } from "../api.js";
import { IconChevronDown, IconClose } from "../charts.js";

type DurationUnit = "minutes" | "hours" | "days";

const UNIT_FACTORS: Record<DurationUnit, number> = {
  minutes: 60,
  hours: 3600,
  days: 86400,
};

function pickDurationUnit(seconds: number, allowedUnits: DurationUnit[]): DurationUnit {
  if (allowedUnits.includes("days") && seconds >= 86400 && seconds % 86400 === 0) {
    return "days";
  }
  if (allowedUnits.includes("hours") && seconds >= 3600 && seconds % 3600 === 0) {
    return "hours";
  }
  return allowedUnits[0] ?? "minutes";
}

export function DurationField({
  id,
  label,
  seconds,
  minSeconds,
  maxSeconds,
  presets,
  allowedUnits,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  seconds: number;
  minSeconds: number;
  maxSeconds: number;
  presets: readonly (readonly [number, string])[];
  allowedUnits: DurationUnit[];
  disabled?: boolean;
  onChange: (nextSeconds: number) => void;
}) {
  const [unit, setUnit] = useState<DurationUnit>(() =>
    pickDurationUnit(seconds, allowedUnits),
  );

  useEffect(() => {
    const natural = pickDurationUnit(seconds, allowedUnits);
    const factor = UNIT_FACTORS[unit];
    if (seconds % factor !== 0) {
      setUnit(natural);
    }
  }, [seconds, allowedUnits, unit]);

  const factor = UNIT_FACTORS[unit];
  const displayNumber = Math.max(1, Math.round(seconds / factor));
  const minInUnit = Math.max(1, Math.ceil(minSeconds / factor));
  const maxInUnit = Math.max(minInUnit, Math.floor(maxSeconds / factor));

  function handleNumberChange(raw: string) {
    const parsed = Number(raw);
    if (!Number.isFinite(parsed) || parsed <= 0) return;
    const clamped = Math.min(maxSeconds, Math.max(minSeconds, Math.round(parsed * factor)));
    onChange(clamped);
  }

  function handleUnitChange(nextUnit: DurationUnit) {
    setUnit(nextUnit);
    const nextFactor = UNIT_FACTORS[nextUnit];
    const converted = Math.round(seconds / nextFactor) * nextFactor;
    const clamped = Math.min(maxSeconds, Math.max(minSeconds, converted || nextFactor));
    onChange(clamped);
  }

  return (
    <div className="field-group">
      <div className="duration-label-row">
        <label htmlFor={id}>{label}</label>
        <span className="mono-xs muted tabular">
          当前：{formatDurationSeconds(seconds)}
        </span>
      </div>
      <div className="duration-control-row">
        <div className="preset-pills" role="group" aria-label={`${label}快捷预设`}>
          {presets.map(([presetSecs, presetLabel]) => (
            <button
              key={presetSecs}
              type="button"
              disabled={disabled}
              className={
                seconds === presetSecs ? "preset-pill is-active" : "preset-pill"
              }
              onClick={() => {
                setUnit(pickDurationUnit(presetSecs, allowedUnits));
                onChange(presetSecs);
              }}
            >
              {presetLabel}
            </button>
          ))}
        </div>
        <div className="composite-field is-compact duration-composite">
          <input
            id={id}
            type="number"
            min={minInUnit}
            max={maxInUnit}
            disabled={disabled}
            value={displayNumber}
            onChange={(event) => handleNumberChange(event.target.value)}
          />
          <select
            aria-label={`${label}时间单位`}
            disabled={disabled}
            value={unit}
            onChange={(event) => handleUnitChange(event.target.value as DurationUnit)}
          >
            {allowedUnits.includes("minutes") && <option value="minutes">分钟</option>}
            {allowedUnits.includes("hours") && <option value="hours">小时</option>}
            {allowedUnits.includes("days") && <option value="days">天</option>}
          </select>
        </div>
      </div>
    </div>
  );
}

export function RegionExclusionPicker({
  scopeLabel,
  hint,
  excludedIds,
  disabled,
  onChange,
}: {
  scopeLabel: string;
  hint?: string;
  excludedIds: string[];
  disabled?: boolean;
  onChange: (nextExcluded: string[]) => void;
}) {
  const [expanded, setExpanded] = useState(false);
  const excludedSet = useMemo(() => new Set(excludedIds), [excludedIds]);

  const excludedLabels = useMemo(
    () =>
      COMMON_FLEET_REGIONS.filter((r) => excludedSet.has(r.id)).map((r) => r.label),
    [excludedSet],
  );

  function toggle(regionId: string) {
    const next = new Set(excludedSet);
    if (next.has(regionId)) next.delete(regionId);
    else next.add(regionId);
    onChange([...next]);
  }

  return (
    <div className="region-exclusion-box">
      <div className="region-exclusion-summary">
        <div className="region-exclusion-copy">
          <span className="mono-xs muted">地区排除：</span>
          {excludedLabels.length > 0 ? (
            <div className="exclusion-tag-list">
              {excludedLabels.map((lbl) => (
                <span key={lbl} className="exclusion-tag">
                  已排除 {lbl}
                </span>
              ))}
            </div>
          ) : (
            <span className="mono-xs muted">不限制（全部可用地区均参与自动选优）</span>
          )}
        </div>
        <button
          type="button"
          className="btn-text-action"
          disabled={disabled}
          aria-expanded={expanded}
          onClick={() => setExpanded((prev) => !prev)}
        >
          <span>{expanded ? "收起" : "编辑排除"}</span>
          <IconChevronDown />
        </button>
      </div>
      {hint && <span className="field-hint">{hint}</span>}
      {expanded && (
        <div className="region-exclusion-grid" role="group" aria-label={`${scopeLabel}排除国家与地区`}>
          {COMMON_FLEET_REGIONS.map((reg) => {
            const isExcluded = excludedSet.has(reg.id);
            return (
              <button
                key={reg.id}
                type="button"
                disabled={disabled}
                aria-pressed={isExcluded}
                className={
                  isExcluded
                    ? "exclusion-choice is-excluded"
                    : "exclusion-choice"
                }
                onClick={() => toggle(reg.id)}
              >
                <span className="exclusion-choice-mark" aria-hidden="true">
                  {isExcluded ? "×" : "+"}
                </span>
                <span>{reg.label}</span>
              </button>
            );
          })}
          {excludedIds.length > 0 && (
            <button
              type="button"
              className="btn-text-action"
              disabled={disabled}
              onClick={() => onChange([])}
            >
              清空排除
            </button>
          )}
        </div>
      )}
    </div>
  );
}

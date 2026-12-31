import { useRef, useState, type CSSProperties } from "react";
import { Gauge, Infinity as InfinityIcon } from "lucide-react";
import type { TranslationKey } from "../../../../../shared/locales/translation-key";
import type { ModelOption, ModelServiceTier } from "../../../../../shared/schema";
import { Select } from "../../../components/select";
import { effortDescriptions, effortLabels, orderedEfforts } from "./model-catalog";
import { useT } from "../../../i18n";

const speedLabels = new Map<string, TranslationKey>([
  ["priority", "Fast"], ["fast", "Fast"], ["ultrafast", "Ultrafast"],
]);

export function SpeedIcon({ tier = "" }: { tier?: string }) {
  if (!tier) {
    return <Gauge className="model-speed-icon" data-tier="standard" size={14} aria-hidden="true" />;
  }
  return <svg className="model-speed-icon" data-tier={tier} width={16} height={16} viewBox="0 0 24 24" fill="none" aria-hidden="true">
    {tier === "ultrafast" && <path d="M17.25 2.95 15.8 7.5h4.72a.75.75 0 0 1 .58 1.23L11.1 20.6" stroke="currentColor" strokeWidth={1.6} strokeLinecap="round" strokeLinejoin="round" />}
    <path d="M12.4 2.7a.75.75 0 0 1 1.28.7l-1.52 5.04h5.06c.62 0 .96.73.56 1.2L8.2 20.85a.75.75 0 0 1-1.3-.68l1.48-5.5H3.6a.75.75 0 0 1-.56-1.25Z" fill="currentColor" />
  </svg>;
}

export function speedTierLabel(tier: ModelServiceTier | undefined, t: ReturnType<typeof useT>) {
  if (!tier) return t("Standard");
  const label = speedLabels.get(tier.id) ?? speedLabels.get(tier.name.toLowerCase());
  return label ? t(label) : tier.name || tier.id;
}

function speedTierDescription(modelID: string, tier: ModelServiceTier, t: ReturnType<typeof useT>) {
  const label = speedLabels.get(tier.id) ?? speedLabels.get(tier.name.toLowerCase());
  if (label === "Ultrafast") return t("The fastest available responses for latency-sensitive work.");
  if (label === "Fast") {
    const speed = /^(\d+(?:\.\d+)?)x speed(, increased usage)?\.?$/i.exec(tier.description.trim());
    if (!speed) return t("Faster responses");
    // The Codex desktop label for GPT-6.2 Sol uses 1.5x when the CLI catalog reports 2x.
    const multiplier = modelID === "gpt-6.2-sol" && speed[1] === "2" ? "1.5" : speed[1];
    return t(speed[2] ? "{multiplier}x speed, increased usage" : "{multiplier}x speed", { multiplier });
  }
  return tier.description;
}

export function EffortSlider({ model, effort, serviceTier, disabled, preview, onPreview, onSave }: {
  model: ModelOption;
  effort: string;
  serviceTier: string;
  disabled: boolean;
  preview: string | null;
  onPreview: (value: string | null) => void;
  onSave: (effort: string, serviceTier: string) => Promise<boolean>;
}) {
  const t = useT();
  const [hovered, setHovered] = useState<number | null>(null);
  const [previousEffort, setPreviousEffort] = useState("");
  const pending = useRef(false);
  // Codex reports Persistent as an effort, but it replaces the slider selection.
  const efforts = model.reasoningEfforts ?? [];
  const supportsPersistent = efforts.some((choice) => choice.reasoningEffort === "persistent");
  const persistent = supportsPersistent && effort === "persistent";
  const choices = orderedEfforts(efforts.filter((choice) => choice.reasoningEffort !== "persistent"));
  const restoreEffort = choices.some((choice) => choice.reasoningEffort === previousEffort) ? previousEffort : "";
  const rangeDisabled = disabled || persistent || choices.length < 2;
  const hoveredChoice = !rangeDisabled && hovered !== null ? choices[hovered] : undefined;
  const tiers = model.serviceTiers || [];
  const speed = tiers.some((tier) => tier.id === serviceTier) ? serviceTier : "";
  const value = preview ?? effort;
  const sliderValue = (persistent ? restoreEffort : value) || model.defaultReasoningEffort;
  const index = Math.max(0, choices.findIndex((choice) => choice.reasoningEffort === sliderValue));
  const option = choices[index];
  const effortLabel = (level: string) => effortLabels[level] ? t(effortLabels[level]) : level;
  const label = effortLabel(value);
  const description = effortDescriptions[value] ? t(effortDescriptions[value]) : option?.description || "";
  const commit = async (next: string, tier = speed) => {
    if (disabled || pending.current) return;
    onPreview(null);
    if (next === effort && tier === serviceTier) return;
    pending.current = true;
    try { await onSave(next, tier); }
    finally { pending.current = false; }
  };
  return <div className="effort-control">
    {efforts.length > 0 && <div className="effort-control-heading">
      <span>{t("Reasoning effort")}</span>
      <strong data-effort={value}>{label}</strong>
    </div>}
    {efforts.length > 0 && <p className="effort-description">{description}</p>}
    {choices.length > 0 && <div className="effort-range-wrap" style={{ "--effort-progress": `${choices.length > 1 ? index / (choices.length - 1) * 100 : 0}%` } as CSSProperties}>
      <div className="effort-range-track" aria-hidden="true">
        {!persistent && <div className="effort-range-fill" />}
        {choices.map((choice) => <i key={choice.reasoningEffort} data-hovered={choice === hoveredChoice} />)}
      </div>
      {hoveredChoice && <span className="effort-range-tip" aria-hidden="true">{effortLabel(hoveredChoice.reasoningEffort)}</span>}
      <input type="range" className="effort-range" aria-label={t("Reasoning effort")} aria-valuetext={`${label}：${description}`} min={0} max={Math.max(0, choices.length - 1)} step={1} value={index} disabled={rangeDisabled}
        onChange={(event) => onPreview(choices[Number(event.currentTarget.value)].reasoningEffort)}
        onPointerMove={(event) => {
          if (event.pointerType === "touch") return;
          const { left, width } = event.currentTarget.getBoundingClientRect();
          // Match the native thumb's 14px inset at either end of the range.
          const position = Math.max(0, Math.min(1, (event.clientX - left - 14) / Math.max(1, width - 28)));
          setHovered(Math.round(position * (choices.length - 1)));
        }}
        onPointerLeave={() => setHovered(null)}
        onPointerDown={(event) => event.currentTarget.setPointerCapture(event.pointerId)}
        onPointerUp={(event) => void commit(choices[Number(event.currentTarget.value)].reasoningEffort)}
        onPointerCancel={() => onPreview(null)}
        onKeyUp={(event) => { if (["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Home", "End", "PageUp", "PageDown"].includes(event.key)) void commit(choices[Number(event.currentTarget.value)].reasoningEffort); }}
        onBlur={() => { if (preview !== null) void commit(preview); }} />
    </div>}
    {supportsPersistent && <button type="button" className="effort-persistent" disabled={disabled}
      aria-label={t("Persistent")} aria-pressed={persistent}
      aria-description={t(effortDescriptions.persistent)}
      onClick={() => {
        if (!persistent) setPreviousEffort(effort);
        void commit(persistent ? restoreEffort : "persistent");
      }}>
      <InfinityIcon size={18} aria-hidden="true" />
    </button>}
    {tiers.length > 0 && <div className="effort-control-heading model-speed">
      <span>{t("Response speed")}</span>
      <Select compact label={t("Response speed")} value={speed} disabled={disabled} options={[
        { value: "", label: t("Standard"), description: t("Default speed"), icon: <SpeedIcon /> },
        ...tiers.map((tier) => ({
          value: tier.id,
          label: speedTierLabel(tier, t),
          description: speedTierDescription(model.aliasId ?? model.id, tier, t),
          icon: <SpeedIcon tier={tier.id} />,
        })),
      ]} onChange={(tier) => void commit(effort, tier)} />
    </div>}
  </div>;
}

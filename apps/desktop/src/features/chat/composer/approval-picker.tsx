import { useId, useRef, useState } from "react";
import { Check, Hand, LoaderCircle, ShieldAlert, ShieldCheck } from "lucide-react";
import { Modal } from "../../../components/modal";
import { useErrorT, useT } from "../../../i18n";
import type { TranslationKey } from "../../../../../shared/locales/translation-key";

const modes: { value: string; label: TranslationKey; short: TranslationKey; description: TranslationKey; icon: typeof Hand }[] = [
  { value: "ask", label: "Request approval", short: "Request approval", description: "Ask before actions that need permission.", icon: Hand },
  { value: "auto", label: "Approve for me", short: "Approve for me", description: "Let the Agent review actions and ask when needed.", icon: ShieldCheck },
  { value: "full", label: "Full access permissions", short: "Full access", description: "Access the internet and files on your computer without approval.", icon: ShieldAlert },
];

export function ApprovalPicker({ value, compact, disabled, onSave, hostName }: {
  value?: string;
  compact: boolean;
  disabled: boolean;
  hostName?: string;
  onSave: (mode: string) => Promise<void>;
}) {
  const t = useT();
  const errorT = useErrorT();
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const menu = useRef<HTMLDivElement>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [learnMore, setLearnMore] = useState(false);
  const [confirmFull, setConfirmFull] = useState(false);
  const selected = modes.find((mode) => mode.value === value) || modes[0];
  const Icon = selected.icon;
  const describe = (mode: (typeof modes)[number]) => mode.value === "full" && hostName
    ? t("Access the internet and files on {device} without approval.", { device: hostName }) : t(mode.description);
  const save = async (mode: string) => {
    if (disabled || saving) return;
    if (mode === "full" && selected.value !== "full" && !confirmFull) {
      menu.current?.hidePopover();
      setError("");
      setConfirmFull(true);
      return;
    }
    setSaving(true);
    setError("");
    try {
      await onSave(mode);
      setConfirmFull(false);
      menu.current?.hidePopover();
    } catch (error) {
      setError((error as Error).message);
    } finally {
      setSaving(false);
    }
  };
  return <div className="approval-picker">
    <button ref={trigger} type="button" className="approval-pill" data-mode={selected.value} data-compact={compact}
      popoverTarget={id} aria-label={t("Approval mode") + ": " + t(selected.short)} aria-haspopup="menu"
      disabled={disabled || saving} title={disabled ? t("Change permissions when this Bot finishes working") : t(selected.label)}>
      {saving ? <LoaderCircle size={15} className="spin" /> : <Icon size={16} />}
      {!compact && <span>{t(selected.short)}</span>}
    </button>
    <div id={id} ref={menu} popover="auto" role="menu" aria-label={t("Approval mode")} className="approval-menu"
      onToggle={(event) => {
        if (event.newState !== "open") return;
        setError("");
        const rect = trigger.current!.getBoundingClientRect();
        const width = Math.min(420, window.innerWidth - 24);
        Object.assign(menu.current!.style, {
          width: `${width}px`, left: `${Math.max(12, Math.min(rect.left, window.innerWidth - width - 12))}px`,
          bottom: `${window.innerHeight - rect.top + 9}px`, maxHeight: `${Math.max(0, rect.top - 20)}px`,
        });
        menu.current?.querySelector<HTMLButtonElement>('[aria-checked="true"]')?.focus();
      }}
      onKeyDown={(event) => {
        if (!["ArrowUp", "ArrowDown", "Home", "End"].includes(event.key)) return;
        event.preventDefault();
        const buttons = [...menu.current!.querySelectorAll<HTMLButtonElement>('[role="menuitemradio"]')];
        const index = buttons.indexOf(document.activeElement as HTMLButtonElement);
        const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1
          : (index + (event.key === "ArrowDown" ? 1 : -1) + buttons.length) % buttons.length;
        buttons[next]?.focus();
      }}>
      <div className="approval-menu-heading"><span>{t("How should Yobo approve actions?")}</span>
        <button type="button" onClick={() => { menu.current?.hidePopover(); setLearnMore(true); }}>{t("Learn more")}</button>
      </div>
      {modes.map((mode) => <button key={mode.value} type="button" role="menuitemradio" aria-checked={selected.value === mode.value}
        className="approval-option" data-mode={mode.value} disabled={saving} onClick={() => void save(mode.value)}>
        <mode.icon size={20} /><span><strong>{t(mode.label)}</strong><small>{describe(mode)}</small></span>
        {selected.value === mode.value && <Check size={19} />}
      </button>)}
      {error && <p className="approval-picker-error" role="alert">{errorT(error)}</p>}
    </div>
    {confirmFull && <Modal title={t("Full access permissions")} onClose={() => setConfirmFull(false)}>
      <div className="modal-content approval-help">
        <p>{describe(modes[2])}</p>
        <p>{t("Permissions are saved for this Bot. App connections and account access still require authorization.")}</p>
        {error && <p role="alert">{errorT(error)}</p>}
      </div>
      <footer>
        <button className="secondary" disabled={saving} onClick={() => setConfirmFull(false)}>{t("Cancel")}</button>
        <button className="primary" disabled={disabled || saving} onClick={() => void save("full")}>{t("Enable full access")}</button>
      </footer>
    </Modal>}
    {learnMore && <Modal title={t("Approval mode")} onClose={() => setLearnMore(false)}>
      <div className="modal-content approval-help">
        {modes.map((mode) => <p key={mode.value}><strong>{t(mode.label)}</strong><br />{describe(mode)}</p>)}
        <p>{t("Automatic review depends on the Agent. Requests it cannot review still need your approval.")}</p>
        <p>{t("Permissions are saved for this Bot. App connections and account access still require authorization.")}</p>
      </div>
    </Modal>}
  </div>;
}

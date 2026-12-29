import { useCallback, useEffect, useRef, useState } from "react";
import { Bell, X } from "lucide-react";
import { assistantCommand } from "../../../../shared/api";
import type { AssistantSettings, Reminder } from "../../../../shared/schema";
import { IconButton } from "../../components/icon-button";
import { Modal } from "../../components/modal";
import { Select } from "../../components/select";
import { useErrorT, useT } from "../../i18n";
import "./assistant.css";

export function AssistantIntro({ settings, refresh, onSettings }: {
  settings: AssistantSettings;
  refresh: () => Promise<unknown>;
  onSettings: () => void;
}) {
  const t = useT();
  const [visible, setVisible] = useState(!settings.introduced);
  const [failed, setFailed] = useState(false);
  const banner = useRef<HTMLElement>(null);
  const recording = useRef(false);
  const recordDisplay = useCallback(() => {
    if (settings.introduced || recording.current || document.hidden || !document.hasFocus() ||
      !banner.current?.checkVisibility({ visibilityProperty: true })) return;
    recording.current = true;
    setFailed(false);
    void assistantCommand({ action: "introduce", timeZone: Intl.DateTimeFormat().resolvedOptions().timeZone })
      .then(refresh).catch(() => setFailed(true)).finally(() => { recording.current = false; });
  }, [settings.introduced, refresh]);
  useEffect(() => {
    if (!visible || settings.introduced) return;
    let frame = 0;
    const displayed = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(recordDisplay);
      });
    };
    displayed();
    window.addEventListener("focus", displayed);
    document.addEventListener("visibilitychange", displayed);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("focus", displayed);
      document.removeEventListener("visibilitychange", displayed);
    };
  }, [visible, settings.introduced, recordDisplay]);
  if (!visible) return null;
  return (
    <aside className="assistant-intro" ref={banner} aria-label={t("Proactive reminders")}>
      <Bell size={16} aria-hidden="true" />
      <p>{t("For reminders, Yobo sends messages from this chat to your selected model in the background. The first check covers up to 7 days. Model charges may apply.")}{" "}
        <button className="text-button" onClick={onSettings}>{t("Manage reminders")}</button>
        {failed && <>{" "}<button className="text-button" onClick={recordDisplay}>{t("Retry")}</button></>}
      </p>
      <IconButton icon={X} label={t("Dismiss reminder introduction")} onClick={() => {
        recordDisplay();
        setVisible(false);
      }} />
    </aside>
  );
}

const reminderStatuses = {
  waiting: "Waiting for a check",
  notified: "Reminder sent",
  snoozed: "Scheduled for later",
  done: "Handled",
  ignored: "Ignored",
  expired: "Expired",
  cancelled: "Canceled",
  invalid: "Source changed",
  suggestion: "Suggestion",
  superseded: "Source changed",
  inactive: "Reminder no longer active",
} as const;

export function ReminderActions({ reminder, canAct, onLocate, refresh, onContinue }: {
  reminder: Reminder;
  canAct: boolean;
  onLocate?: () => void;
  refresh: () => Promise<unknown>;
  onContinue?: () => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [snoozing, setSnoozing] = useState(false);
  const active = reminder.status === undefined || reminder.status === "notified" || reminder.status === "snoozed";
  const status = reminder.status && reminderStatuses[reminder.status as keyof typeof reminderStatuses];
  const checkAt = reminder.status === "snoozed" && reminder.checkAt &&
    new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(reminder.checkAt));
  async function change(action: "done" | "ignore" | "snooze", checkAt?: string, requestId: string = crypto.randomUUID()) {
    setPending(true);
    setError("");
    try {
      await assistantCommand({ action, reminderId: reminder.id, checkAt, requestId });
      setSnoozing(false);
      await refresh().catch(() => {});
    } catch (error) {
      setError((error as Error).message);
    } finally {
      setPending(false);
    }
  }
  return (
    <div className="assistant-reminder-actions">
      {onLocate && <button className="text-button" onClick={onLocate}>{t("View original message")}</button>}
      {status && reminder.status !== "notified" && <small className="muted">{t(status)}{checkAt && " · " + checkAt}</small>}
      {active && <>
        <button className="text-button" disabled={!canAct || pending} onClick={() => void change("done")}>{t("Mark handled")}</button>
        <button className="text-button" disabled={!canAct || pending} onClick={() => { setError(""); setSnoozing(true); }}>{t("Remind me later")}</button>
        <button className="text-button" disabled={!canAct || pending} onClick={() => void change("ignore")}>{t("Ignore reminder")}</button>
        {reminder.workNeedsReview && <small className="muted">{t("Result needs review")}</small>}
        {onContinue && !reminder.workNeedsReview && reminder.status !== "snoozed" && <button className="text-button" disabled={!canAct || pending} onClick={onContinue}>{t("Continue from reminder")}</button>}
      </>}
      {snoozing && active ? <SnoozeReminder reminder={reminder} pending={pending} error={error}
        onClose={() => { if (!pending) { setSnoozing(false); setError(""); } }}
        onSave={(checkAt, requestId) => void change("snooze", checkAt, requestId)} /> :
        error && <p className="error-text" role="alert">{errorT(error)}</p>}
    </div>
  );
}

function SnoozeReminder({ reminder, pending, error, onClose, onSave }: {
  reminder: Reminder;
  pending: boolean;
  error: string;
  onClose: () => void;
  onSave: (checkAt: string, requestId: string) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [opened] = useState(Date.now);
  const options = [1, 5, 15, 30, 60, 120, 720, 1440].map((minutes) => opened + minutes * 60_000)
    .filter((time) => time < Date.parse(reminder.expiresAt));
  const [selected, setSelected] = useState(options[0] ?? 0);
  const request = useRef({ time: selected, id: "" });
  const format = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });
  return (
    <Modal title={t("Remind me later")} onClose={onClose}>
      <form className="modal-content" onSubmit={(event) => {
        event.preventDefault();
        if (!selected || pending) return;
        if (!request.current.id || request.current.time !== selected) request.current = { time: selected, id: crypto.randomUUID() };
        onSave(new Date(selected).toISOString(), request.current.id);
      }}>
        {!!options.length ? <div className="assistant-field">
          {t("Check again at")}
          <Select value={String(selected)} label={t("Check again at")} disabled={pending} onChange={(value) => setSelected(Number(value))}
            options={options.map((time) => ({ value: String(time), label: format.format(time) }))} />
        </div> : <p>{t("There is no time left to schedule another reminder.")}</p>}
        {error && <p className="error-text" role="alert">{errorT(error)}</p>}
        <div className="row">
          <button type="button" className="secondary" disabled={pending} onClick={onClose}>{t("Cancel")}</button>
          {!!options.length && <button className="primary" disabled={pending}>{t("Save")}</button>}
        </div>
      </form>
    </Modal>
  );
}

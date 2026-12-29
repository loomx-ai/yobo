import { useId, useState, type ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { api } from "../../../../shared/api";
import type { Routine } from "../../../../shared/schema";
import type { Routine as RoutineSummary } from "../../../../shared/device-sync";
import { useT, useErrorT } from "../../i18n";
import { Modal } from "../../components/modal";
import { getDesktop } from "../../platform/desktop";
import { scheduleText } from "./schedule-text";
import { DingTalkEventConnection, dingTalkEventKind, dingTalkSetupStatus } from "./dingtalk-event-connection";
import "./bot-routines.css";

type ListProps = { routines: Routine[]; locale: string; offline: boolean; refresh: () => Promise<unknown> };
type RoutineAction = "pause" | "resume";

export function BotRoutines({ routines, ...props }: ListProps) {
  return <RoutineList>{routines.map((routine) => <RoutineRow key={routine.id} routine={routine} {...props} />)}</RoutineList>;
}

export function RoutineList({ children }: { children: ReactNode[] }) {
  const t = useT();
  const heading = useId();
  return <section className="bot-routines" aria-labelledby={heading}>
    <h3 id={heading}>{t("Automatic tasks")}</h3>
    {children.length ? <ul className="section-card">{children}</ul>
      : <p className="bot-routines-empty">{t("Ask this Bot to set one up in chat.")}</p>}
  </section>;
}

export function RoutineSummaryRow({ routine, locale, onInspect, onToggle, disabled, offline }: {
  routine: RoutineSummary; locale: string; onInspect: () => void;
  onToggle: (action: RoutineAction) => void; disabled: boolean; offline: boolean;
}) {
  const t = useT();
  const errorT = useErrorT();
  const trigger = routine.eventTrigger;
  const unavailable = routine.listenerStatus === "unavailable";
  const needsSetup = routine.listenerStatus === "needs_configuration";
  const dingTalkStatus = dingTalkSetupStatus(routine.listenerStatus);
  const ended = !trigger && !routine.holdReason && !routine.nextAt && (routine.enabled ||
    (routine.schedule?.kind === "once" && Date.parse(routine.schedule.onceAt!) <= Date.now()));
  const on = routine.enabled && !ended && !unavailable && !needsSetup;
  const setupStatus = trigger?.kind === dingTalkEventKind ? "Connect DingTalk" : "Needs configuration";
  const sourceStatus = unavailable
    ? (trigger?.kind === "dingtalk_preview" ? "Set up event filters in chat" : "Event source unavailable")
    : needsSetup ? setupStatus : undefined;
  let summary: string | undefined;
  if (dingTalkStatus) {
    summary = t(dingTalkStatus);
  } else if (sourceStatus) {
    summary = t(sourceStatus);
  } else if (routine.holdReason) {
    summary = t(routine.migrationIdentity ? "Needs configuration" : "Needs attention");
  } else if (trigger) {
    const status = !on ? "Task paused" : offline || routine.listenerStatus === "offline" ? "Offline"
      : routine.listenerStatus === "listening" ? "Listening" : "Waiting to connect";
    summary = trigger.kind === "worker"
      ? t(status) + (on && !offline && routine.listenerStatus === "listening" && routine.eventActionBlocked ? " · " + t("Action needs configuration") : "")
      : t(trigger.kind === "dingtalk" || trigger.kind === dingTalkEventKind ? "DingTalk" : "CLI query") + " · " + t(status);
  } else if (ended) {
    summary = t("Schedule ended");
  } else if (routine.schedule) {
    summary = scheduleText(routine.schedule, locale, t);
  }
  return <div className="routine-row">
    <button type="button" className="routine-details-trigger" aria-haspopup="dialog" onClick={onInspect}>
      <span className="routine-title"><span>{routine.name}</span><ChevronRight size={12} aria-hidden="true" /></span>
      {summary && <small title={routine.holdReason ? errorT(routine.holdReason) : summary}>{summary}</small>}
    </button>
    <button type="button" role="switch" aria-checked={on} aria-label={routine.name}
      disabled={disabled || offline || ended || !!sourceStatus} title={t(sourceStatus ?? (on ? "Pause" : "Resume"))} onClick={() => onToggle(on ? "pause" : "resume")} />
  </div>;
}

export function RoutineTriggerDetails({ routine, locale }: { routine: RoutineSummary; locale: string }) {
  const t = useT();
  const { eventTrigger, schedule, nextAt } = routine;
  if (eventTrigger) {
    const trigger = routine.listenerStatus === "unavailable" ? "This automatic task's event source is no longer supported."
      : eventTrigger.kind === "query" ? "A new result from a CLI query"
      : eventTrigger.kind === "unconfigured" || eventTrigger.kind === "worker" ? "Needs configuration"
      : "Matching DingTalk events";
    return <><dt>{t("Trigger")}</dt><dd className="routine-prompt">{eventTrigger.condition || t(trigger)}</dd></>;
  }
  if (!schedule) return null;
  return <>
    <dt>{t("Schedule")}</dt>
    <dd title={nextAt ? t("Next scheduled run: {time}", {
      time: new Date(nextAt).toLocaleString(locale, {
        timeZone: schedule.timeZone, year: "numeric", month: "2-digit", day: "2-digit",
        hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
      }) + " · " + schedule.timeZone,
    }) : undefined}>{scheduleText(schedule, locale, t)}</dd>
    <dt>{t("Time zone")}</dt>
    <dd>{schedule.timeZone}</dd>
  </>;
}

function RoutineRow({ routine, locale, offline, refresh }: Omit<ListProps, "routines"> & { routine: Routine }) {
  const t = useT();
  const errorT = useErrorT();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [showDetails, setShowDetails] = useState(false);
  async function chooseDirectory() {
    setPending(true);
    setError("");
    try {
      const workdir = await getDesktop()?.chooseDirectory();
      if (!workdir) return;
      await api(`/routines/${routine.id}/migration-directory`, { workdir, expectedVersion: routine.stateVersion }, "PATCH");
      await refresh();
    } catch (cause) {
      setError((cause as Error).message);
    } finally {
      setPending(false);
    }
  }
  async function toggle(action: RoutineAction) {
    setPending(true);
    setError("");
    try {
      await api(`/routines/${routine.id}/control`, {
        action, expectedVersion: routine.stateVersion, requestId: crypto.randomUUID(),
      });
    } catch (e) {
      setError((e as Error).message);
    } finally {
      try { await refresh(); } catch (e) { setError((e as Error).message); }
      setPending(false);
    }
  }
  return <li>
    <RoutineSummaryRow routine={routine} locale={locale} disabled={pending || !!(routine.eventTrigger && routine.migrationDependency)} offline={offline}
      onInspect={() => setShowDetails(true)} onToggle={(action) => void toggle(action)} />
    {error && <p role="alert" className="error-text">{errorT(error)}</p>}
    {showDetails && <Modal title={routine.name} onClose={() => setShowDetails(false)}>
      <dl className="modal-content routine-details">
        <RoutineTriggerDetails routine={routine} locale={locale} />
        <dt>{t(routine.eventTrigger ? "Task instructions" : "Prompt")}</dt>
        <dd className="routine-prompt">{routine.instructions}</dd>
        {routine.eventTrigger?.kind === dingTalkEventKind && dingTalkSetupStatus(routine.listenerStatus) && <><dt>{t("DingTalk")}</dt><dd>
          <DingTalkEventConnection routine={routine} refresh={refresh} disabled={offline || !!routine.migrationDependency} />
        </dd></>}
        {routine.migrationDependency && !routine.eventTrigger && <><dt>{t("Working directory")}</dt><dd>
          <button className="secondary" disabled={pending || offline} onClick={() => void chooseDirectory()}>{t("Choose working directory")}</button>
        </dd></>}
        {error && <dd role="alert" className="error-text">{errorT(error)}</dd>}
      </dl>
    </Modal>}
  </li>;
}

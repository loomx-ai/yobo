import type { Delivery, Message, Run, State, WorkItem } from "../../../../shared/schema";
import type { Message as SyncedMessage } from "../../../../shared/device-sync";
import { translateError, translator, type Locale } from "../../i18n.ts";

const statuses = {
  completed: "Completed", failed: "Failed", missed: "Missed", interrupted: "Interrupted", cancelled: "Canceled",
} as const;

const skipped = {
  overlap: "The previous run is still active.",
  capacity: "All automatic execution slots are busy.",
  first_start_expired: "The scheduled start window has passed.",
} as const;

// Old deliveries stored an English envelope. Only unwrap a proven, posted delivery.
function legacyFields(d: Delivery, m: Message, w?: WorkItem, run?: Run): Delivery | undefined {
  if (!w?.routineName || !run || !d.text || d.text !== m.text) return;
  const header = w.routineName + " · ";
  if (!d.text.startsWith(header)) return;
  const [status, ...parts] = d.text.slice(header.length).split("\n\n");
  if (!Object.hasOwn(statuses, status)) return;
  let text = parts.join("\n\n");
  const error = status === run.status ? run.error : undefined;
  if (error && text.trim() === error) text = "";
  else if (error && text.endsWith("\n" + error)) text = text.slice(0, -error.length - 1);
  else return { ...d, routineName: w.routineName, workStatus: status, text };
  return { ...d, routineName: w.routineName, workStatus: status, text, workError: error };
}

type WorkMessage = Message & { diagnostic?: string };

function renderedError(reason: string, locale: Locale, fallback: string) {
  const text = translateError(reason, locale);
  if (locale !== "en" && text === reason && reason && !/\p{Script=Han}/u.test(reason)) {
    return { text: fallback, diagnostic: reason };
  }
  return { text, diagnostic: undefined };
}

function formatWorkResult(d: Pick<Delivery, "workStatus" | "routineName" | "workError" | "nextAt" | "held" | "recovered" | "text" | "files">,
  locale: Locale, empty = !d.text && !d.workError && !d.files?.length) {
  const t = translator(locale);
  const label = statuses[d.workStatus as keyof typeof statuses];
  const header = d.routineName && label ? d.routineName + " · " + (d.recovered ? t("Routine recovered") : t(label)) : "";
  const error = renderedError(d.workError ?? "", locale, header ? "" : t("Failed"));
  const body = empty ? translateError("Execution ended without a usable result.", locale) : d.text;
  const lines = [header, body, error.text];
  if (d.held) lines.push(t("Needs attention"));
  if (d.nextAt) {
    const next = new Date(d.nextAt);
    if (Number.isFinite(next.getTime())) lines.push(t("Next scheduled run: {time}", {
      time: next.toLocaleString(locale, { dateStyle: "short", timeStyle: "short" }),
    }));
  }
  return { text: lines.filter(Boolean).join("\n\n"), diagnostic: error.diagnostic };
}

export function formatSyncedWorkResult(message: Partial<SyncedMessage>, text: string, locale: Locale) {
  if (message.routineNoticeName) return formatRoutineNotice(text, message.routineNoticeName, locale);
  const result = message.workResult;
  if (!result) return { text };
  return formatWorkResult({ ...result,
    text: result.hasResult ? text.slice(result.bodyStart, result.bodyEnd).trim() : undefined,
    workError: result.hasError ? text.slice(result.bodyEnd).trim() : undefined,
  }, locale, !result.hasResult && !result.hasError && !message.files?.length);
}

function formatRoutineNotice(text: string, name: string, locale: Locale, reason = text.slice(name.length + 3)) {
  if (!text.startsWith(name + " · ")) return { text };
  const key = skipped[reason as keyof typeof skipped];
  const notice = renderedError(key ?? reason, locale, translator(locale)("Needs attention"));
  return { text: name + " · " + notice.text, diagnostic: notice.diagnostic };
}

export function localizeWorkMessages(st: State, locale: Locale): WorkMessage[] {
  const byMessage = new Map(st.deliveries.filter(d => d.messageId).map(d => [d.messageId, d]));
  const work = new Map(st.workItems.map(w => [w.id, w]));
  const runs = new Map(st.runs.map(r => [r.id, r]));
  const routines = new Map(st.routines.map(r => [r.id, r]));
  return st.messages.map(m => {
    if (m.source === "routine_notice") {
      const name = m.routineNotice?.name ?? routines.get(m.routineId ?? "")?.name;
      return name ? { ...m, ...formatRoutineNotice(m.text, name, locale, m.routineNotice?.reason) } : m;
    }
    const record = byMessage.get(m.id);
    if (!record || m.exchangeKind || m.role !== "assistant" || record.runId !== m.runId) return m;
    const d = record.workStatus ? record : legacyFields(record, m, work.get(record.workItemId), runs.get(m.runId ?? ""));
    if (!d) return m;
    return { ...m, ...formatWorkResult(d, locale) };
  });
}

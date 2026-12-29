import type { Detail, Live } from "./device-sync.ts";

export type LiveFrame = { scope: string; liveRevision: number; runs: Live[] };

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true });

const terminalRunStatuses = new Set(["missed", "completed", "cancelled", "failed", "interrupted"]);

export function visibleLiveRuns(runs: Live[], detail?: Pick<Detail, "messages" | "removedMessages" | "runs">, removedRuns?: ReadonlySet<string>): Live[] {
  if (!runs.length) return runs;
  const committedMessages = new Set(detail?.removedMessages);
  for (const message of detail?.messages ?? []) committedMessages.add(message.id);
  const committedRuns = new Map(detail?.runs?.map(({ id, value }) => [id, value]));
  return runs.filter((run) => {
    if (committedMessages.has(run.position.id) || removedRuns?.has(run.runId)) return false;
    const committed = committedRuns.get(run.runId);
    // A paginated detail can omit an older active Run. Its preview comes from the live stream.
    return !committed || (!terminalRunStatuses.has(committed.status) &&
      (!committed.attemptEpoch || committed.attemptEpoch === run.attemptEpoch));
  });
}

export function applyLiveFrame(previous: LiveFrame | undefined, event: "live_snapshot" | "live_delta", frame: LiveFrame): LiveFrame | undefined {
  if (!Number.isSafeInteger(frame.liveRevision) || frame.liveRevision < 1 || !Array.isArray(frame.runs)) return;
  if (previous && frame.liveRevision <= previous.liveRevision) return previous;
  if (event === "live_snapshot") {
    for (const run of frame.runs) {
      const { startByte, fromByte, throughByte } = run;
      if (startByte === undefined && fromByte === undefined && throughByte === undefined) continue;
      if (startByte === undefined || throughByte === undefined || !Number.isSafeInteger(startByte) || startByte < 0 ||
          startByte !== fromByte || !Number.isSafeInteger(throughByte) || throughByte - startByte !== encoder.encode(run.text).length) return;
    }
    return frame;
  }
  if (!previous || previous.scope !== frame.scope || frame.liveRevision !== previous.liveRevision + 1 || !frame.runs.length) return;

  const runs = new Map(previous.runs.map((run) => [run.runId, run]));
  const patched = new Set<string>();
  for (const run of frame.runs) {
    const old = runs.get(run.runId);
    const { startByte, fromByte, throughByte } = run;
    if (!old || !old.attemptEpoch || old.attemptEpoch !== run.attemptEpoch || old.position.id !== run.position.id || patched.has(run.runId) ||
        startByte === undefined || fromByte === undefined || throughByte === undefined || old.startByte === undefined ||
        !Number.isSafeInteger(startByte) || !Number.isSafeInteger(fromByte) || !Number.isSafeInteger(throughByte) ||
        startByte < old.startByte || startByte > fromByte || fromByte !== old.throughByte ||
        throughByte - fromByte !== encoder.encode(run.text).length) return;
    try {
      const retained = decoder.decode(encoder.encode(old.text).subarray(startByte - old.startByte));
      runs.set(run.runId, { ...run, fromByte: startByte, text: retained + run.text });
      patched.add(run.runId);
    } catch {
      return undefined;
    }
  }
  return { ...frame, runs: [...runs.values()] };
}

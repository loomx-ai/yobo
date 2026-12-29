import type { ConversationView } from "../../../../shared/schema.ts";
import { currentReplyRun } from "./transcript/reply-state.ts";

type Active = { status: string; phase?: string; worker?: boolean; nested?: boolean };

// A present (even empty) owner projection supersedes every legacy heuristic.
export function conversationActions<T extends Active>(view: ConversationView | undefined,
  active: readonly T[], id: (run: T) => string, last: { id?: string; runId?: string } | undefined,
  writable: boolean, legacyPeer = false) {
  const legacy = !view && legacyPeer;
  const legacyStop = writable && legacy && active.length === 1 ? active[0] : undefined;
  const progress = view ? active.find(run => id(run) === view.progressRunId)
    : currentReplyRun(active.filter(run => !run.nested), run => id(run) === last?.runId);
  const editable = writable && (legacy ? last?.id : view?.editMessageId);
  return {
    progress, legacyStop, stopVersion: writable ? view?.stopVersion : undefined,
    stopping: !!view?.stopping || legacyStop?.status === "cancelling",
    canEdit: (message: string, historical?: boolean) => !historical && editable === message,
    editBlocked: view?.editBlocked, editHarness: view?.editHarness,
  };
}

// Resolve anchors against the page being displayed. A late stream must not
// duplicate a committed reply or resurrect a Run removed by its owner.
export function streamAnchors<T extends { runId: string; position: { id: string; beforeMessageId?: string } }>(
  messages: readonly { id: string }[], streams: readonly T[], view?: ConversationView,
) {
  const seen = new Set(messages.map(m => m.id));
  const anchors = new Map<string | undefined, T[]>();
  for (const stream of streams) {
    const { id, beforeMessageId } = stream.position;
    if (seen.has(id) || (view?.progress && !view.progress[stream.runId])) continue;
    const anchor = beforeMessageId && seen.has(beforeMessageId) ? beforeMessageId : undefined;
    const entries = anchors.get(anchor) ?? [];
    entries.push(stream);
    anchors.set(anchor, entries);
    seen.add(id);
  }
  return anchors;
}

export function composerAction(retry: boolean, canStop: boolean, text: string, files: boolean) {
  if (retry) return "receipt";
  return canStop && !text.trim() && !files ? "stop" : "send";
}

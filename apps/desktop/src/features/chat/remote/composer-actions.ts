import { sameCursor, type BuildCommand, type Cursor, type Detail, type DeviceConnection, type EditBase, type Message, type Row } from "../../../../../shared/device-sync.ts";
import { readMessageText } from "../../../../../shared/device-sync-text.ts";
import { answerConflict, answerIsCurrent, selectAnswer, type AnswerTarget } from "../composer/answer-target.ts";

type Scope = Omit<Cursor, "sequence">;

type RemoteAnswer = AnswerTarget & { scope: Scope; requiresApproval: boolean };
type RemoteEdit = EditBase & {
  scope: Scope; executionRevision: number; workspaceRef: string; refreshAfterHarnessMismatch?: boolean;
  files?: { id: string; name: string }[];
  quote?: Message["quote"];
  quoteRole?: string;
  previous?: { text: string; quote?: Message["quote"]; quoteRole?: string };
};

// The outbox consumes an ordinary string draft atomically. Targeted drafts are
// stored as one record so restoring the text can never lose the command type.
export type RemoteDraft = string
  | { text: string; answer: RemoteAnswer; edit?: never }
  | { text: string; edit: RemoteEdit; answer?: never };

function scopeOf({ environmentId, scope, dataEpoch, authorizationVersion }: Cursor): Scope {
  return { environmentId, scope, dataEpoch, authorizationVersion };
}

export function sameScope(a: Scope, b: Scope) {
  return a.environmentId === b.environmentId && a.scope === b.scope && a.dataEpoch === b.dataEpoch &&
    a.authorizationVersion === b.authorizationVersion;
}

export function selectRemoteAnswer(cursor: Cursor, row: Row<Message>): RemoteAnswer {
  if (!row.value || row.conversationId !== cursor.scope) throw Error(answerConflict);
  return { ...selectAnswer(cursor.scope, row.id, row.value), scope: scopeOf(cursor), requiresApproval: row.value.source === "event_task" };
}

export function answerCommand(build: BuildCommand, detail: Detail, native: boolean, target: RemoteAnswer, text: string) {
  const visible = detail.messages.find((row) => row.id === target.id);
  if (!sameScope(target.scope, detail.cursor) || detail.channel || !detail.permissions.includes("send") ||
      (target.requiresApproval && (!native || !detail.permissions.includes("approve"))) ||
      detail.removedMessages?.includes(target.id) || (visible && (!visible.value || visible.conversationId !== target.conversationId)) ||
      !answerIsCurrent(target, detail.cursor.scope, visible?.value)) throw Error(answerConflict);
  const questionId = target.id;
  return target.workItemId
    ? build("work.answer", target.workItemId, { questionId, text })
    : build("message.send", target.conversationId, { questionId, text, workspaceRef: detail.workspaceRef, executionRevision: detail.executionRevision });
}

export async function readEditableMessage(connection: Pick<DeviceConnection, "json">, cursor: Cursor, row: Row<Message>, signal: AbortSignal) {
  const path = "/conversations/" + encodeURIComponent(cursor.scope);
  const fresh = await connection.json<Detail>(path, undefined, signal);
  signal.throwIfAborted();
  if (!sameScope(fresh.cursor, cursor) || !fresh.permissions.includes("send") || fresh.channel ||
      fresh.editBase?.messageId !== row.id || row.conversationId !== cursor.scope) return;
  let latest = fresh.messages.find((message) => message.id === row.id);
  let files = fresh.files;
  if (!latest) {
    const page = await connection.json<Pick<Detail, "cursor" | "messages" | "files">>(path + "/history?at=" + encodeURIComponent(row.id), undefined, signal);
    signal.throwIfAborted();
    // Never combine an edit base with a row fetched from another snapshot.
    if (!sameCursor(page.cursor, fresh.cursor)) return;
    latest = page.messages.find((message) => message.id === row.id);
    files = page.files;
  }
  if (latest?.revision !== row.revision || latest.conversationId !== cursor.scope ||
      latest.value?.role !== "user" || latest.value.historical) return;
  const full = await readMessageText(connection, latest, fresh.cursor, signal);
  signal.throwIfAborted();
  if (!full.value) return;
  const edit: RemoteEdit = { ...fresh.editBase, scope: scopeOf(fresh.cursor),
    files: full.value.files?.map(id => ({ id, name: files?.find(file => file.id === id)?.value?.name ?? id })),
    quote: full.value.quote, quoteRole: full.value.quoteSourceRole,
    executionRevision: fresh.executionRevision, workspaceRef: fresh.workspaceRef };
  return { edit, text: full.value.text };
}

import { sha256, SyncError, type Cursor, type DeviceConnection, type Row } from "./device-sync.ts";

const encoder = new TextEncoder();
const invalidText = () => new SyncError(502, "invalid_message_text");

export async function readMessageText<T>(connection: Pick<DeviceConnection, "json">, row: Row<T>, cursor: Cursor, signal: AbortSignal): Promise<Row<T>> {
  const ref = row.textReference;
  if (!ref) return row;
  if (row.kind !== "message" || row.conversationId !== cursor.scope || !row.value ||
      !Number.isSafeInteger(ref.bytes) || ref.bytes <= 0 || !/^[a-f0-9]{64}$/.test(ref.checksum) || (ref.replay && !ref.snapshot)) {
    throw invalidText();
  }
  const path = `/conversations/${encodeURIComponent(cursor.scope)}/messages/${encodeURIComponent(row.id)}/text`;
  const query = new URLSearchParams({ revision: String(row.revision), dataEpoch: cursor.dataEpoch,
    authorizationVersion: String(cursor.authorizationVersion) });
  if (ref.snapshot) query.set("snapshot", ref.snapshot);
  if (ref.replay) query.set("replay", "1");
  const chunks: string[] = [];
  for (let offset = 0; offset < ref.bytes;) {
    signal.throwIfAborted();
    query.set("offset", String(offset));
    const part = await connection.json<{ text: string; nextOffset: number }>(path + "?" + query, undefined, signal);
    if (typeof part?.text !== "string") throw invalidText();
    const length = encoder.encode(part.text).byteLength;
    if (length < 1 || length > 32 * 1024 || part.nextOffset !== offset + length || part.nextOffset > ref.bytes) throw invalidText();
    chunks.push(part.text);
    offset = part.nextOffset;
  }
  const text = chunks.join("");
  if (await sha256(encoder.encode(text)) !== ref.checksum) throw invalidText();
  signal.throwIfAborted();
  return { ...row, value: { ...row.value, text }, textReference: undefined };
}

// Only the interactive viewer may recover an evicted history page this way.
// Restart at byte zero and verify the same authority, revision and checksum.
// Downloads and replay keep their original snapshot semantics.
export async function readVisibleMessageText<T>(connection: Pick<DeviceConnection, "json">, row: Row<T>, cursor: Cursor, signal: AbortSignal) {
  try {
    return await readMessageText(connection, row, cursor, signal);
  } catch (error) {
    const ref = row.textReference;
    if (!ref?.snapshot || ref.replay || !(error instanceof SyncError) || error.status !== 410 || error.message !== "snapshot_expired") throw error;
    return readMessageText(connection, { ...row, textReference: { ...ref, snapshot: undefined } }, cursor, signal);
  }
}

export async function readMessageRows<T>(connection: Pick<DeviceConnection, "json">, rows: Row<T>[], cursor: Cursor, signal: AbortSignal) {
  for (const [index, row] of rows.entries()) {
    if (row.textReference) rows[index] = await readMessageText(connection, row, cursor, signal);
  }
  return rows;
}

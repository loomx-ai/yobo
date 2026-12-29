import assert from "node:assert/strict";
import test from "node:test";
import { sha256, SyncError, type Row } from "./device-sync.ts";
import { readMessageText, readVisibleMessageText } from "./device-sync-text.ts";

const cursor = { environmentId: "host", scope: "chat", dataEpoch: "e", authorizationVersion: 3, sequence: 100 };
const text = "a".repeat(40000);
const signal = new AbortController().signal;

async function historyRow() {
  const checksum = await sha256(new TextEncoder().encode(text));
  return { id: "message", conversationId: "chat", botId: "bot", kind: "message", revision: 7, value: { text: "preview" },
    textReference: { snapshot: "view", bytes: text.length, checksum } } satisfies Row;
}

test("expanding an expired browsing row revalidates the entire original revision", async () => {
  const row = await historyRow();
  const calls: string[] = [];
  const connection = { async json<T>(path: string) {
    const url = new URL(path, "http://localhost");
    const q = url.searchParams;
    assert.equal(url.pathname, "/conversations/chat/messages/message/text");
    assert.deepEqual([q.get("revision"), q.get("dataEpoch"), q.get("authorizationVersion")], ["7", "e", "3"]);
    const offset = Number(q.get("offset"));
    calls.push((q.get("snapshot") ?? "current") + "/" + offset);
    if (q.has("snapshot") && offset > 0) throw new SyncError(410, "snapshot_expired");
    const chunk = text.slice(offset, offset + 20000);
    return { text: chunk, nextOffset: offset + chunk.length } as T;
  } };
  const result = await readVisibleMessageText(connection, row, cursor, signal);
  assert.equal(result.value?.text, text);
  assert.equal(row.textReference.snapshot, "view");
  assert.deepEqual(calls, ["view/0", "view/20000", "current/0", "current/20000"]);
});

test("expansion fails closed on changed text, replay, revocation or repeated expiry", async () => {
  const row = await historyRow();
  let calls = 0;
  const expired = new SyncError(410, "snapshot_expired");
  const failed = { async json<T>(): Promise<T> { calls++; throw expired; } };
  await assert.rejects(readMessageText(failed, row, cursor, signal), expired);
  await assert.rejects(readVisibleMessageText(failed, { ...row, textReference: { ...row.textReference, replay: true } }, cursor, signal), expired);
  assert.equal(calls, 2, "downloads and replay must stay bound to their pinned snapshot");
  await assert.rejects(readVisibleMessageText(failed, row, cursor, signal), expired);
  assert.equal(calls, 4);
  for (const changed of [new SyncError(409, "message_text_changed"), new SyncError(403, "access_revoked")]) {
    const connection = { async json<T>(path: string): Promise<T> {
      if (path.includes("snapshot=")) throw expired;
      throw changed;
    } };
    await assert.rejects(readVisibleMessageText(connection, row, cursor, signal), changed);
  }
  const corrupt = { async json<T>(path: string) {
    if (path.includes("snapshot=")) throw expired;
    return { text: "b".repeat(20000), nextOffset: Number(new URL(path, "http://localhost").searchParams.get("offset")) + 20000 } as T;
  } };
  await assert.rejects(readVisibleMessageText(corrupt, row, cursor, signal), /invalid_message_text/);
});

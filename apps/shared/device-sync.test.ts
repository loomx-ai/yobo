import assert from "node:assert/strict";
import { test } from "node:test";
import { commandBuilder, mergeRows, readSharedFile, sameCursor, sendQueued, sha256, SyncError, type BuildCommand, type DeviceConnection, type Row } from "./device-sync.ts";

// Compiled by tsc. Every invalid example must remain a type error.
function checkCommandPayloads(command: BuildCommand) {
  const message = { text: "hello", workspaceRef: "ref" };
  const edit = { ...message, editMessageId: "m", executionRevision: 1, messageVersion: "v", tailVersion: "t" };
  command("message.send", "c", edit);
  command("routine.patch", "r", { name: "new", expectedNameRevision: 1, instructions: "new", expectedInstructionRevision: 2 });
  // @ts-expect-error The host needs the observed workspace.
  command("message.send", "c", { text: "hello" });
  // @ts-expect-error A run and its attempt are inseparable.
  command("message.send", "c", { ...message, runId: "r" });
  // @ts-expect-error An edit must carry all of its preconditions.
  command("message.send", "c", { ...message, editMessageId: "m" });
  // @ts-expect-error An edit and an answer cannot share a target.
  command("message.send", "c", { ...edit, questionId: "q" });
  // @ts-expect-error Unknown keys are rejected by the wire decoder.
  command("message.send", "c", { ...message, unexpected: true });
  const misplaced = { ...message, handoffId: "h" };
  // @ts-expect-error Intermediate objects must not smuggle keys from other commands.
  command("message.send", "c", misplaced);
  // @ts-expect-error An answer needs a question.
  command("work.answer", "w", { text: "hello" });
  // @ts-expect-error Revisions must match the fields being changed.
  command("routine.patch", "r", { name: "new" });
  // @ts-expect-error Both fields need their own revisions.
  command("routine.patch", "r", { name: "new", expectedNameRevision: 1, instructions: "new" });
}

const cursor = { environmentId: "A", dataEpoch: "e", authorizationVersion: 1, scope: "c", sequence: 10 };
test("cursors bind the environment, data epoch, authorization, scope, and sequence", () => {
  assert.ok(sameCursor(cursor, { ...cursor }));
  for (const key of Object.keys(cursor) as (keyof typeof cursor)[]) {
    assert.ok(!sameCursor(cursor, { ...cursor, [key]: "different" }));
  }
});

test("replay coalesces a repeated revision and applies a deletion in chronological position", () => {
  const row = { kind: "message", id: "m", botId: "b", revision: 2, position: "2", value: { text: "original" } };
  const older = { ...row, id: "first", position: "1" };
  const edited = { ...row, revision: 3, value: { text: "edited" } };
  assert.deepEqual(mergeRows([row], [older, edited, row, edited]), [older, edited]);
  const removal: Row<{ text: string }> = { ...row, value: undefined, revision: 4 };
  assert.deepEqual(mergeRows([older, edited], [removal]), [older]);
});

test("an ambiguous send queries its original epoch before a retry", async () => {
  const pending = { attempted: true, command: { commandId: "id", environmentId: "A", expectedDataEpoch: "old",
    type: "message.send" as const, target: "c", payload: { text: "original", workspaceRef: "ref" } } };
  const calls: string[] = [];
  const connection = { json: async (path: string, body?: object) => {
    calls.push(path);
    if (!body) throw new SyncError(404, "command_not_recorded");
    assert.deepEqual(body, pending.command);
    return { commandId: "id" };
  } } as unknown as DeviceConnection;
  await assert.rejects(() => sendQueued(connection, pending, undefined, {
    beforeRetry: async () => { throw new SyncError(409, "execution_context_changed"); },
  }),
    /execution_context_changed/);
  assert.deepEqual(calls, ["/commands/id?expectedDataEpoch=old"]);
  assert.equal((await sendQueued(connection, pending)).commandId, "id");
  assert.deepEqual(calls, ["/commands/id?expectedDataEpoch=old", "/commands/id?expectedDataEpoch=old", "/commands"]);
});

test("ordinary messages use the live conversation route after a missing receipt", async () => {
  const command = { commandId: "id", environmentId: "A", expectedDataEpoch: "epoch",
    type: "message.send" as const, target: "c", payload: { text: "original", workspaceRef: "same", executionRevision: 2 } };
  const calls: string[] = [];
  let checked = false;
  const connection = { json: async (path: string, body?: typeof command) => {
    calls.push(path);
    if (!body) throw new SyncError(404, "command_not_recorded");
    assert.deepEqual(body, command);
    return { commandId: "id" };
  } } as unknown as DeviceConnection;
  const options = { conversationMessage: true, beforeRetry: async () => { checked = true; } };
  await sendQueued(connection, { command }, undefined, options);
  assert.equal(checked, false);
  await sendQueued(connection, { command, attempted: true }, undefined, options);
  assert.equal(checked, true);
  await sendQueued(connection, { command });
  assert.deepEqual(calls, ["/commands?sendMode=online", "/commands/id?expectedDataEpoch=epoch", "/commands?sendMode=online", "/commands"]);
});

test("targeted commands keep the original payload after a missing receipt even when sent through the outbox", async () => {
  const command = commandBuilder("A", "epoch");
  const base = { text: "input", workspaceRef: "ref", executionRevision: 1 };
  for (const targeted of [
    command("message.send", "c", { ...base, questionId: "q" }),
    command("message.send", "c", { ...base, editMessageId: "m", messageVersion: "v", tailVersion: "t" }),
    command("work.answer", "w", { questionId: "q", text: "answer" }),
    command("handoff.start", "c", { ...base, handoffId: "h" }),
  ]) {
    const calls: string[] = [];
    const connection = { json: async (path: string, body?: object) => {
      calls.push(path);
      if (!body) throw new SyncError(404, "command_not_recorded");
      assert.deepEqual(body, targeted);
      return { commandId: targeted.commandId };
    } } as unknown as DeviceConnection;
    await sendQueued(connection, { command: targeted, attempted: true }, undefined, { conversationMessage: true });
    assert.deepEqual(calls, [`/commands/${targeted.commandId}?expectedDataEpoch=epoch`, "/commands"]);
  }
});

test("a conversation send refreshes a stale workspace without changing its ID or duplicating an accepted message", async () => {
  const command = { commandId: "id", environmentId: "A", expectedDataEpoch: "epoch",
    type: "message.send" as const, target: "c", payload: { text: "original", workspaceRef: "old", runId: "run", attemptEpoch: "attempt", files: ["file"] } };
  const calls: string[] = [];
  let lastPost = false;
  const connection = { json: async (path: string, body?: typeof command) => {
    calls.push(path);
    if (path.startsWith("/commands/id?")) {
      if (lastPost) return { commandId: "id", messageId: "accepted" };
      throw new SyncError(404, "command_not_recorded");
    }
    if (path === "/conversations/c") return { cursor: { dataEpoch: "epoch" }, workspaceRef: "new" };
    assert.deepEqual(body, { ...command, payload: { text: "original", workspaceRef: calls.length === 2 ? "old" : "new", files: ["file"] } });
    if (calls.length === 2) throw new SyncError(409, "execution_context_changed");
    lastPost = true;
    throw new SyncError(409, "command_conflict");
  } } as unknown as DeviceConnection;
  assert.equal((await sendQueued(connection, { command, attempted: true }, undefined, { conversationMessage: true })).messageId, "accepted");
  assert.deepEqual(calls, ["/commands/id?expectedDataEpoch=epoch", "/commands?sendMode=online", "/conversations/c",
    "/commands?sendMode=online", "/commands/id?expectedDataEpoch=epoch"]);
});

test("a queued attachment is prepared only after ruling out a prior receipt", async () => {
  const command = { commandId: "id", environmentId: "A", expectedDataEpoch: "epoch",
    type: "message.send" as const, target: "c", payload: { text: "with file", workspaceRef: "ref" } };
  let recorded = true;
  let uploads = 0;
  const connection = { json: async (path: string, body?: typeof command) => {
    if (path !== "/commands" && !recorded) throw new SyncError(404, "command_not_recorded");
    if (body) assert.deepEqual(body.payload, { ...command.payload, files: ["file"] });
    return { commandId: "id" };
  } } as unknown as DeviceConnection;
  const handlers = { prepare: async () => {
    uploads++;
    return { ...command, payload: { ...command.payload, files: ["file"] } };
  } };
  await sendQueued(connection, { command, attempted: true }, undefined, handlers);
  assert.equal(uploads, 0);
  recorded = false;
  await sendQueued(connection, { command, attempted: true }, undefined, handlers);
  assert.equal(uploads, 1);
});

test("a saturated file transfer retries only the unfinished byte range", async () => {
  const chunkSize = 1 << 20;
  const content = new Uint8Array(chunkSize + 2);
  content.fill(42);
  const file = { name: "attachment", size: content.length, checksum: await sha256(content) };
  const ranges: Array<string | undefined> = [];
  const bytes = await readSharedFile(file, async (range) => {
    ranges.push(range);
    if (ranges.length === 1) return new Response(content.slice(0, chunkSize), { status: 206 });
    if (ranges.length === 2) return Response.json({ error: "file_transfer_busy" }, { status: 429 });
    return new Response(content.slice(chunkSize), { status: 206 });
  });
  assert.deepEqual(ranges, ["bytes=0-1048575", "bytes=1048576-1048577", "bytes=1048576-1048577"]);
  assert.deepEqual(bytes, content);
});

import assert from "node:assert/strict";
import { test } from "node:test";
import { sha256, SyncError, type Detail, type DeviceConnection, type Row } from "../../../../shared/device-sync.ts";
import { historyManifestDigest, runHistoryDownload } from "./history-download.ts";

const detail: Detail = { cursor: { environmentId: "A", scope: "talk", dataEpoch: "epoch", authorizationVersion: 3, sequence: 10 },
  messages: [], before: "", workspaceRef: "", executionRevision: 1, permissions: ["view", "files"], channel: false };
const row = (id: string, position: string, text: string, revision = 10): Row =>
  ({ id, position, revision, kind: "message", botId: "bot", conversationId: "talk", value: { text } });
const sync = (entries: Map<string, unknown>) => ({
  async read<T>(name: string) { return entries.get(name) as T | undefined; },
  async write<T>(name: string, value: T) { entries.set(name, value); },
  async clear(prefix: string) { for (const key of entries.keys()) if (key.startsWith(prefix)) entries.delete(key); },
  async assertCurrent() {},
});

const retained = row("retained", "8", "cached text");
const changed = row("edited", "7", "original text");
const removed = row("deleted", "6", "deleted text");
const original = { snapshotId: "before", deviceId: "phone", sequence: 10, files: true, dataEpoch: "epoch", authorizationVersion: 3,
  firstPageToken: "first:before", manifestDigest: await historyManifestDigest([retained, changed, removed]) };
const staged = "history-download/talk/";

test("an expired history download confirms reuse from a new snapshot and publishes only its ordered rows and replay", async () => {
  const entries = new Map<string, unknown>();
  const saved = { ...detail, savedAt: 1 };
  entries.set("history/talk", saved);
  entries.set(staged + "progress", { ...original, count: 1, before: "6", pageDone: false });
  entries.set(staged + "pages/before/0", [retained, changed, removed]);
  const bytes = new TextEncoder().encode("new attachment");
  const checksum = await sha256(bytes);
  entries.set("file/file/" + checksum, new Uint8Array(bytes.length));
  const attachment = { id: "file", kind: "file", revision: 11, position: "5", conversationId: "talk", botId: "bot",
    value: { name: "file.txt", size: bytes.length, checksum } };
  const baseline = [row("new", "9", "inserted", 11), retained, row("edited", "7", "replaced", 11), attachment];
  const replayBytes = new TextEncoder().encode("attachment changed after snapshot");
  const replayAttachment = { ...attachment, revision: 12,
    value: { ...attachment.value, size: replayBytes.length, checksum: await sha256(replayBytes) } };
  const filesRead: string[] = [];
  let requestedOld = false;
  let confirmedReuse = false;
  const connection = {
    async json(path: string, body?: { release?: boolean }) {
      const [pathname, query = ""] = path.split("?");
      const params = new URLSearchParams(query);
      if (pathname.endsWith("/before")) {
        requestedOld = true;
        assert.equal(params.get("before"), "6");
        throw new SyncError(410, "snapshot_expired");
      }
      if (!pathname.endsWith("/fresh")) {
        assert.ok(requestedOld);
        assert.equal(entries.get("history/talk"), saved);
        assert.deepEqual(body, { expectedDataEpoch: "epoch", expectedAuthorizationVersion: 3, files: true });
        return { ...original, snapshotId: "fresh", sequence: 11, firstPageToken: "first:fresh", manifestDigest: await historyManifestDigest(baseline) };
      }
      if (body) {
        assert.equal(filesRead[0], checksum, "verify the baseline file before setting the completion watermark");
        return { cursor: { ...detail.cursor, sequence: 12 } };
      }
      if (params.has("after")) {
        assert.equal(params.get("after"), "11");
        return { items: [replayAttachment, row("edited", "7", "edited again", 12), { ...row("retained", "8", "", 12), value: undefined }], more: false };
      }
      assert.equal(params.get("before"), "first:fresh");
      assert.deepEqual(JSON.parse(params.get("known") ?? "[]"), [retained, changed, removed].map(({ kind, id, revision }) => ({ kind, id, revision })));
      const { value: _body, ...metadata } = retained;
      confirmedReuse = true;
      return { before: "", items: [baseline[0], { ...metadata, unchanged: true }, baseline[2], attachment] };
    },
    async file(id: string, value: typeof attachment.value, _signal: AbortSignal, source: unknown) {
      assert.equal(id, "file");
      assert.deepEqual(source, { snapshot: "fresh", conversation: "talk" });
      filesRead.push(value.checksum);
      if (value.checksum === checksum) {
        assert.deepEqual(value, attachment.value);
        return bytes;
      }
      assert.deepEqual(value, replayAttachment.value);
      return replayBytes;
    },
  } as unknown as DeviceConnection;
  const result = await runHistoryDownload(connection, sync(entries), detail, true, new AbortController().signal, () => {});
  assert.ok(confirmedReuse);
  assert.deepEqual(filesRead, [checksum, replayAttachment.value.checksum]);
  assert.deepEqual(result.files, [replayAttachment]);
  assert.deepEqual(result.messages.map(({ id, value }) => [id, value?.text]), [["edited", "edited again"], ["new", "inserted"]]);
  assert.equal(result.cursor.sequence, 12);
  assert.equal(entries.get("history/talk"), result);
  assert.deepEqual(entries.get("file/file/" + checksum), bytes);
  assert.deepEqual(entries.get("file/file/" + replayAttachment.value.checksum), replayBytes);
  assert.equal(entries.has(staged + "progress"), false);
  assert.equal(entries.has(staged + "pages/before/0"), false);
});

test("a delayed snapshot page cannot repopulate a revoked download partition", async () => {
  const entries = new Map<string, unknown>();
  const store = sync(entries);
  let current = true;
  store.assertCurrent = async () => { if (!current) throw new SyncError(403, "access_revoked"); };
  const write = store.write;
  store.write = async (name, value) => { await store.assertCurrent(); await write(name, value); };
  let requested!: () => void, finishPage!: (response: unknown) => void;
  const waiting = new Promise<void>((resolve) => { requested = resolve; });
  const page = new Promise<unknown>((resolve) => { finishPage = resolve; });
  const connection = { async json(path: string) {
    if (path.endsWith("history-snapshots")) return { ...original, files: false };
    requested();
    return page;
  } } as unknown as DeviceConnection;
  const saving = runHistoryDownload(connection, store, detail, false, new AbortController().signal, () => {});
  await waiting;
  current = false;
  entries.clear();
  finishPage({ before: "", items: [retained] });
  await assert.rejects(saving, { message: "access_revoked", status: 403 });
  assert.equal(entries.size, 0);
});

for (const [name, pageItems] of [
  ["a premature terminal page", [retained]],
  ["a different revision", [retained, { ...changed, revision: 11 }, removed]],
] as const) {
  test(`${name} leaves the last completed history in place`, async () => {
    const saved = { ...detail, savedAt: 1 };
    const entries = new Map<string, unknown>([["history/talk", saved]]);
    let finished = false;
    const connection = { async json(path: string, body?: { release?: boolean }) {
      if (path.endsWith("history-snapshots")) return original;
      if (body) { finished ||= !body.release; return {}; }
      assert.equal(new URLSearchParams(path.split("?")[1]).get("before"), original.firstPageToken);
      return { before: "", items: pageItems };
    } } as unknown as DeviceConnection;
    await assert.rejects(runHistoryDownload(connection, sync(entries), detail, true, new AbortController().signal, () => {}),
      { message: "The history download does not match the host manifest." });
    assert.equal(finished, false);
    assert.deepEqual([...entries], [["history/talk", saved]]);
  });
}

test("saved history verifies each baseline and replay text revision before publishing", async () => {
  const entries = new Map<string, unknown>();
  const saved = { ...detail, savedAt: 1 };
  entries.set("history/talk", saved);
  const encoder = new TextEncoder();
  const makeLong = async (text: string, revision: number) => ({ ...row("long", "7", "preview", revision), textReference: {
    bytes: encoder.encode(text).byteLength, checksum: await sha256(encoder.encode(text)), snapshot: "long-history",
    ...(revision > 10 ? { replay: true as const } : {}),
  } });
  const prefix = "\u754c🌍\n".repeat(4095);
  const previous = prefix + "old body";
  const updated = prefix + "new body";
  const baseline = await makeLong(previous, 10);
  const replay = await makeLong(updated, 11);
  const chunkRequests: [string | null, string | null, string | null][] = [];
  let corrupt = true;
  const connection = {
    async json(path: string, body?: { release?: boolean }) {
      const query = new URL(path, "https://host.invalid");
      const params = query.searchParams;
      if (query.pathname.endsWith("/text")) {
        chunkRequests.push([params.get("revision"), params.get("offset"), params.get("replay")]);
        assert.equal(params.get("snapshot"), "long-history");
        assert.equal(params.get("authorizationVersion"), "3");
        assert.equal(params.get("dataEpoch"), "epoch");
        assert.equal(entries.get("history/talk"), saved, "the old verified history stays available");
        if (params.get("offset") === "0") return { text: prefix, nextOffset: encoder.encode(prefix).byteLength };
        const text = params.get("replay") === "1" ? (corrupt ? "bad body" : "new body") : "old body";
        return { text, nextOffset: encoder.encode(prefix + text).byteLength };
      }
      if (query.pathname.endsWith("/history-snapshots")) return { ...original, snapshotId: "long-history", files: false,
        firstPageToken: "first:long-history", manifestDigest: await historyManifestDigest([baseline]) };
      if (body) {
        if (!body.release) {
          const stagedRows = entries.get(staged + "pages/long-history/0") as Row[];
          assert.equal(stagedRows[0].value?.text, previous, "verify the complete baseline before fixing its watermark");
          assert.equal(stagedRows[0].textReference, undefined);
        }
        return { cursor: { ...detail.cursor, sequence: 11 } };
      }
      return params.has("after") ? { items: [replay], more: false } : { items: [baseline], before: "" };
    },
  } as unknown as DeviceConnection;
  const run = () => runHistoryDownload(connection, sync(entries), detail, false, new AbortController().signal, () => {});
  await assert.rejects(run(), { message: "invalid_message_text" });
  assert.equal(entries.get("history/talk"), saved);
  assert.equal(chunkRequests.length, 4);
  corrupt = false;
  const result = await run();
  assert.deepEqual(chunkRequests.slice(4), [["11", "0", "1"], ["11", String(encoder.encode(prefix).byteLength), "1"]]);
  assert.equal(result.messages[0].value?.text, updated);
  assert.equal(result.messages[0].textReference, undefined);
  assert.equal(entries.get("history/talk"), result);
});

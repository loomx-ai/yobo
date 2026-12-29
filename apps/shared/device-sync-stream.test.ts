import assert from "node:assert/strict";
import { test } from "node:test";
import { readDeviceStream } from "./device-sync-stream.ts";

const utf8 = new TextEncoder();
const reset = () => new Error("reset_required");
const frame = (event: string, value: unknown) => utf8.encode(`event: ${event}\ndata: ${JSON.stringify(value)}\n\n`);
const part = (event: string, index: number, final: boolean, bytes: Uint8Array) => frame(event, {
  index, final, data: Buffer.from(bytes).toString("base64"),
});
const cursor = { environmentId: "env", dataEpoch: "epoch", authorizationVersion: 1, scope: "talk", sequence: 1 };
const commit = { scope: "talk", fromCursor: cursor, throughCursor: { ...cursor, sequence: 2 }, changes: [] };

async function read(frames: Uint8Array<ArrayBuffer>[], receive: (event: string, value: unknown) => Promise<void>) {
  const stream = new ReadableStream<Uint8Array<ArrayBuffer>>({
    start(controller) {
      for (const bytes of frames) controller.enqueue(bytes);
      controller.close();
    },
  });
  await readDeviceStream(stream, receive, new AbortController().signal, reset);
}

test("heartbeats keep the stream open and silence cancels a stalled read", async ({ mock }) => {
  mock.timers.enable({ apis: ["setTimeout"] });
  const { readable, writable } = new TransformStream<Uint8Array<ArrayBuffer>>();
  const writer = writable.getWriter();
  const received: string[] = [];
  let closed = false;
  const reading = readDeviceStream(readable, async (event) => { received.push(event); }, new AbortController().signal, reset)
    .then(() => { closed = true; });
  const flush = () => new Promise<void>((resolve) => setImmediate(resolve));
  for (let beat = 0; beat < 4; beat++) {
    mock.timers.tick(15_000);
    await writer.write(frame("heartbeat", {}));
    await flush();
  }
  assert.deepEqual(received, Array(4).fill("heartbeat"));
  mock.timers.tick(44_999);
  await flush();
  assert.equal(closed, false);
  mock.timers.tick(1);
  await flush();
  assert.equal(closed, true);
  await reading;
  await assert.rejects(writer.closed);
});

test("an interrupted multipart commit keeps the prior cursor and reconnect can apply the complete commit", async () => {
  const text = "🌍" + "🌊é".repeat(200000);
  const value = { ...commit, changes: [{ kind: "message", value: { text } }] };
  const bytes = Buffer.from(JSON.stringify(value));
  const firstEnd = bytes.indexOf(Buffer.from("🌍")) + 1;
  const secondEnd = firstEnd + 512 * 1024;
  const thirdEnd = secondEnd + 512 * 1024;
  const first = part("commit_part", 0, false, bytes.subarray(0, firstEnd));
  const second = part("commit_part", 1, false, bytes.subarray(firstEnd, secondEnd));
  const third = part("commit_part", 2, false, bytes.subarray(secondEnd, thirdEnd));
  const final = part("commit_part", 3, true, bytes.subarray(thirdEnd));
  let appliedCursor = cursor;
  const received: [string, unknown][] = [];
  const receive = async (event: string, value: unknown) => {
    received.push([event, value]);
    if (event === "commit") appliedCursor = (value as typeof commit).throughCursor;
  };

  await read([first, second], receive);
  assert.deepEqual(appliedCursor, cursor);
  assert.deepEqual(received, []);

  const live = { scope: "talk", liveRevision: 1, runs: [] };
  const liveBytes = utf8.encode(JSON.stringify(live));
  const delta = { scope: "talk", liveRevision: 2, runs: [{ text: "é" }] };
  const deltaBytes = utf8.encode(JSON.stringify(delta));
  await read([
    first, second.subarray(0, 8195), second.subarray(8195), third, final,
    part("live_snapshot_part", 0, false, liveBytes.subarray(0, 10)),
    part("live_snapshot_part", 1, true, liveBytes.subarray(10)),
    part("live_delta_part", 0, false, deltaBytes.subarray(0, 10)),
    part("live_delta_part", 1, true, deltaBytes.subarray(10)),
  ], receive);
  assert.deepEqual(appliedCursor, commit.throughCursor);
  assert.deepEqual(received, [["commit", value], ["live_snapshot", live], ["live_delta", delta]]);
});

test("legacy commits apply while an explicit reset abandons an unfinished event", async () => {
  const received: [string, unknown][] = [];
  await read([
    frame("commit", commit),
    part("live_snapshot_part", 0, false, utf8.encode('{"scope":')),
    frame("reset_required", {}),
  ], async (...event) => { received.push(event); });
  assert.deepEqual(received, [["commit", commit], ["reset_required", {}]]);
});

test("the decoder resets on missing parts or complete frames beyond their byte limit", async () => {
  const noApply = async () => assert.fail("unusable commit was dispatched");
  await assert.rejects(read([part("commit_part", 1, true, utf8.encode("{}"))], noApply), /reset_required/);
  await assert.rejects(read([frame("commit", { text: "🌍".repeat(1 << 18) })], noApply), /reset_required/);
  await assert.rejects(read(Array.from({ length: 9 }, (_, index) =>
    part("commit_part", index, index === 8, new Uint8Array(512 << 10))), noApply), /reset_required/);
});

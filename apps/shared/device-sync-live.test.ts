import assert from "node:assert/strict";
import { test } from "node:test";
import { applyLiveFrame, visibleLiveRuns, type LiveFrame } from "./device-sync-live.ts";

const snapshot: LiveFrame = {
  scope: "talk", liveRevision: 1,
  runs: [{ runId: "run", attemptEpoch: "one", position: { id: "reply" }, status: "running",
    text: "\u754cé", startByte: 100, fromByte: 100, throughByte: 105 }],
};
const delta: LiveFrame = {
  ...snapshot, liveRevision: 2,
  runs: [{ ...snapshot.runs[0], startByte: 103, fromByte: 105, throughByte: 109, text: "🌙" }],
};

test("live deltas trim UTF-8 windows, append only new bytes, and ignore duplicate revisions", () => {
  const initial = applyLiveFrame(undefined, "live_snapshot", snapshot);
  const updated = applyLiveFrame(initial, "live_delta", delta);
  assert.equal(updated?.runs[0].text, "é🌙");
  assert.equal(updated?.runs[0].throughByte, 109);
  assert.equal(applyLiveFrame(updated, "live_delta", delta), updated);
  assert.deepEqual(applyLiveFrame(updated, "live_snapshot", { ...snapshot, liveRevision: 3, runs: [] })?.runs, []);
});

test("live gaps and stale attempts require a fresh window before applying bytes", () => {
  assert.equal(applyLiveFrame(undefined, "live_delta", delta), undefined);
  assert.equal(applyLiveFrame(snapshot, "live_delta", { ...delta, liveRevision: 3 }), undefined);
  for (const inconsistent of [{ startByte: 101 }, { attemptEpoch: "two" }, { fromByte: 104 }, { throughByte: 108 }]) {
    assert.equal(applyLiveFrame(snapshot, "live_delta", { ...delta, runs: [{ ...delta.runs[0], ...inconsistent }] }), undefined);
  }
  assert.equal(snapshot.runs[0].text, "\u754cé");
});


test("a quiet Run outside the detail page survives commits and drops when its attempt or reply is settled", () => {
  const { runs } = snapshot;
  const row = { id: "run", kind: "run", botId: "bot", revision: 1 };
  const detail = { messages: [], runs: [{ ...row, id: "newer-run", value: { status: "completed", phase: "done" } }] };
  assert.deepEqual(visibleLiveRuns(runs, detail), runs);
  assert.deepEqual(visibleLiveRuns(runs, detail, new Set(["run"])), []);
  assert.deepEqual(visibleLiveRuns(runs, { ...detail, removedMessages: ["reply"] }), []);
  for (const value of [
    { status: "running", phase: "working", attemptEpoch: "two" },
    { status: "missed", phase: "expired", attemptEpoch: "one" },
    { status: "completed", phase: "done", attemptEpoch: "one" },
  ]) {
    assert.deepEqual(visibleLiveRuns(runs, { ...detail, runs: [{ ...row, value }] }), []);
  }
  assert.deepEqual(visibleLiveRuns(runs, { ...detail, messages: [{ ...row, id: "reply", kind: "message" }] }), []);
});

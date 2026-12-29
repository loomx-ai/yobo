import assert from "node:assert/strict";
import test from "node:test";
import { composerAction, conversationActions, streamAnchors } from "./conversation-model.ts";

for (const remote of [false, true]) {
  test((remote ? "remote" : "local") + " follows the owner's edit, progress and stop decisions", () => {
    const live = [{ id: "router", status: "running" }, { id: "worker", status: "running", worker: true }];
    const view = { progressRunId: "router", editMessageId: "m", stopVersion: "v", stopping: true,
      editBlocked: true, progress: { router: { status: "running" } } };
    const actions = (writable: boolean) => conversationActions(view, live, run => run.id, { id: "tail" }, writable, remote);
    assert.equal(actions(true).progress, live[0]);
    assert.equal(actions(true).canEdit("tail"), false);
    assert.equal(actions(true).canEdit("m"), true);
    assert.equal(actions(true).editBlocked, true);
    assert.equal(actions(true).canEdit("m", true), false);
    assert.equal(actions(false).canEdit("m"), false);
    assert.equal(actions(false).stopVersion, undefined);
    assert.equal(actions(true).stopVersion, "v");
    assert.equal(actions(true).stopping, true);
    const streams = ["saved", "late", "new"].map((id) => ({ runId: id === "late" ? "gone" : "router",
      position: { id, beforeMessageId: "next" } }));
    const positions = streamAnchors([{ id: "saved" }, { id: "next" }], streams, view);
    assert.deepEqual([...positions], [["next", [streams[2]]]]);
    assert.equal(composerAction(false, true, " ", false), "stop");
    assert.equal(composerAction(false, true, "continue", false), "send");
    assert.equal(composerAction(false, true, "", true), "send");
    assert.equal(composerAction(true, true, "", false), "receipt");
  });
}
test("only one legacy target can be stopped and an empty projection takes precedence", () => {
  const run = { status: "running" };
  for (const count of [0, 1, 2]) {
    const active = Array.from({length: count}, () => run);
    const actions = conversationActions(undefined, active, () => "r", { id: "last" }, true, true);
    assert.equal(actions.legacyStop, count === 1 ? run : undefined);
    assert.equal(actions.canEdit("last"), true);
    const modern = conversationActions({}, active, () => "r", { id: "last" }, true, true);
    assert.equal(modern.legacyStop, undefined);
    assert.equal(modern.canEdit("last"), false);
  }
});

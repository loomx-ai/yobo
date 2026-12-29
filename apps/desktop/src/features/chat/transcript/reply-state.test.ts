import chinese from "../../../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { currentBotReplies, replyState } from "./reply-state.ts";
import type { Run, Snapshot } from "../../../../../shared/schema.ts";

const run: Run = {
  id: "run", conversationId: "chat", botId: "bot", requestId: "request", digest: "",
  goal: chinese["Organize my materials"], input: "", workdir: "/workspace", engine: "codex", model: "",
  instructions: "", status: "running", phase: "router", result: "", files: [], nativeIds: [],
  created: "2026-11-03T12:00:00Z", updated: "2026-11-03T12:00:00Z",
};

function snapshot(): Snapshot {
  return {
    sequence: 1, runtimes: [], streams: {},
    state: {
      appInstalls: [], connections: [], connectionGrants: [], connectionRequests: [], connectorIntents: [], connectorReceipts: [],
      routines: [], workItems: [], deliveries: [], environmentHold: "",
      settings: { workdir: "/workspace", theme: "light", language: "zh-CN", codexPath: "", deepseekPath: "", qoderPath: "", opencodePath: "", defaultEngine: "codex" },
      bots: [], conversations: [], messages: [], runs: [run], files: [], approvals: [], tools: [],
    },
  };
}

test("a rejected model switch explains why the followup was not sent", () => {
  const data = snapshot();
  data.runProgress = { run: [{ id: "followup", kind: "model_change", status: "failed" }] };
  assert.equal(replyState(run, data).action, "Could not switch models. The additional message was not sent.");
});

test("the owner's progress takes precedence over partial local history and stale streams", () => {
  const data = snapshot();
  data.streams.run = "an older reply";
  data.conversationViews = { chat: { progressRunId: "run", progress: { run: { status: "waiting_approval" } } } };
  assert.equal(replyState(run, data).action, "Awaiting confirmation");
  assert.equal(replyState(run, data).stream, "");
  data.conversationViews.chat.progress!.run = { status: "waiting_dependency", childWorking: true };
  assert.equal(replyState(run, data).action, "Processing work");
});

test("the first-token cue reports actual execution time", () => {
  const state = replyState(run, snapshot());
  assert.equal(state.active, true);
  assert.equal(state.feedback, true);
  assert.equal(state.stream, "");
  assert.equal(state.action, "Started");
  assert.equal(replyState({ ...run, activeElapsedMs: 3150 }, snapshot()).seconds, 3);
  assert.equal(state.activity, "thinking");
});

test("streamed text replaces waiting feedback and stops when persisted", () => {
  const data = snapshot();
  data.streams.run = `${chinese["This is a reply"]}。`;
  assert.equal(replyState(run, data).stream, `${chinese["This is a reply"]}。`);
  data.state.messages.push({ id: "reply", conversationId: "chat", role: "assistant", runId: "run", text: `${chinese["This is a reply"]}。`, created: run.created });
  assert.equal(replyState(run, data).stream, "");
  assert.equal(replyState(run, data).feedback, false);
  data.state.messages[0].runId = "other-run";
  assert.equal(replyState(run, data).stream, `${chinese["This is a reply"]}。`);
});

test("work feedback uses actual tools without exposing input or output", () => {
  const data = snapshot();
  data.state.runs.push({ ...run, id: "child", parentId: "run", phase: "worker" });
  data.state.tools.push({ id: "tool", runId: "child", name: "read_file", input: "private path", output: "private content", status: "running", created: run.created });
  assert.equal(replyState(run, data).action, "Processing work");
  assert.equal(replyState(run, data, true).action, "Reading files");
  data.state.tools[0].status = "completed";
  assert.equal(replyState(run, data).action, "Processing work");
  data.state.tools[0].runId = "other-run";
  assert.equal(replyState(run, data).action, "Processing work");
});

test("approval on a child run overrides stale stream text", () => {
  const data = snapshot();
  data.streams.run = chinese["Started organizing"];
  data.state.runs.push({ ...run, id: "child", parentId: "run", phase: "worker" });
  data.state.approvals.push({ id: "approval", runId: "child", tool: "write_file", arguments: {}, digest: "", baseline: "", status: "deferred", created: run.created, expires: "" });
  const state = replyState(run, data);
  assert.equal(state.action, "Awaiting confirmation");
  assert.equal(state.stream, "");
  assert.equal(state.pending.length, 1);
});

test("worker text stays private while final summaries can stream", () => {
  const data = snapshot();
  data.streams.run = chinese["Work body"];
  assert.equal(replyState({ ...run, phase: "worker" }, data).stream, "");
  assert.equal(replyState({ ...run, phase: "summarizing" }, data).stream, chinese["Work body"]);
  assert.equal(replyState({ ...run, phase: "summarizing" }, data).activity, "replying");
  assert.equal(replyState({ ...run, phase: "introduction" }, data).stream, chinese["Work body"]);
});

test("conversation progress comes from the Router and approvals still cover its children", () => {
  const data = snapshot();
  const parent = { ...run, status: "waiting_dependency" };
  const child = { ...run, id: "child", parentId: run.id, phase: "worker" };
  data.state.runs.push(child);
  data.runProgress = { child: [
    { id: "read", kind: "read", target: "brief.md", status: "running" },
    { id: "note", kind: "note", target: "I found the revised brief.", status: "reported" },
  ] };
  assert.equal(replyState(parent, data).action, "Processing work");
  assert.equal(replyState(child, data).context, "");
  assert.equal(replyState(child, data).action, "Processing work");
  data.runProgress.child[0].status = "completed";
  assert.equal(replyState(parent, data).milestone, "");
  assert.equal(replyState(child, data).milestone, "");
  child.botId = "other";
  assert.equal(replyState(parent, data).action, "Waiting for work to finish");
  child.botId = run.botId;
  data.state.approvals.push({ id: "approval", runId: child.id, tool: "write_file", arguments: {}, digest: "", baseline: "", status: "pending", created: run.created, expires: "" });
  assert.equal(replyState(parent, data).action, "Awaiting confirmation");
  assert.equal(replyState(parent, data).milestone, "");
});

test("image feedback requires an image sent by this run or an active image viewer", () => {
  const data = snapshot();
  const withFile = { ...run, files: ["image"] };
  data.state.files.push({ id: "image", conversationId: "chat", name: "photo.png", size: 128, kind: "attachment", checksum: "", created: run.created });
  data.viewingImageRunIds = ["some-other-run"];
  assert.equal(replyState(withFile, data).activity, "thinking");
  data.viewingImageRunIds.push(run.id);
  assert.equal(replyState(withFile, data).action, "Looking at the image");
  assert.equal(replyState(withFile, data).activity, "reading");
  data.viewingImageRunIds = [];
  data.state.tools.push({ id: "image-tool", runId: run.id, name: "native.imageView", input: "", output: "", status: "running", created: run.created });
  assert.equal(replyState(run, data).action, "Looking at the image");
  assert.equal(replyState({ ...run, engine: "qoder" }, data).action, "Processing work");
  data.state.tools[0].status = "completed";
  assert.equal(replyState(run, data).activity, "thinking");
});

test("an unrelated or finished child cannot lend its tool activity to the parent", () => {
  const data = snapshot();
  const child = { ...run, id: "child", parentId: run.id, phase: "worker" };
  data.state.runs.push(child);
  data.state.tools.push({ id: "tool", runId: child.id, name: "run_command", input: "", output: "", status: "running", created: run.created });
  assert.equal(replyState(run, data).action, "Processing work");
  child.botId = "peer";
  assert.equal(replyState(run, data).activity, "thinking");
  child.botId = run.botId;
  child.conversationId = "elsewhere";
  assert.equal(replyState(run, data).activity, "thinking");
  child.conversationId = run.conversationId;
  child.status = "interrupted";
  assert.equal(replyState(run, data).activity, "thinking");
});

test("an accepted message shows reply preparation and stopping stays explicit", () => {
  const data = snapshot();
  data.streams.run = chinese["Old reply"];
  for (const [status, action] of [["queued", "Preparing reply"], ["cancelling", "Stopping"]]) {
    const state = replyState({ ...run, status }, data);
    assert.equal(state.action, action);
    assert.equal(state.stream, "");
    assert.equal(state.active, true);
  }
});

test("a dependent parent moves only for its own active worker", () => {
  const data = snapshot();
  const parent = { ...run, status: "waiting_dependency" };
  data.viewingImageRunIds = [parent.id];
  const child = { ...run, id: "child", parentId: run.id, phase: "worker", status: "queued" };
  data.state.runs.push(child);
  assert.equal(replyState(parent, data).activity, "waiting");
  child.status = "running";
  assert.equal(replyState(parent, data).activity, "working");
  child.botId = "peer";
  assert.equal(replyState(parent, data).action, "Waiting for work to finish");
  child.status = "waiting_input";
  assert.equal(replyState(parent, data).action, "Awaiting input");
  child.status = "waiting_approval";
  assert.equal(replyState(parent, data).action, "Awaiting confirmation");
});

test("approvals stay actionable only for live runs that can still accept a decision", () => {
  const data = snapshot();
  data.state.approvals.push({ id: "approval", runId: run.id, tool: "write_file", arguments: {}, digest: "", baseline: "", status: "pending", created: run.created, expires: "" });
  for (const status of ["cancelling", "completed", "cancelled", "interrupted"]) {
    const result = replyState({ ...run, status }, data);
    assert.deepEqual(result.pending, []);
    assert.equal(result.status, status);
  }
  const peer = { ...run, id: "delegate", botId: "other-bot", parentId: run.id };
  data.state.runs.push(peer);
  data.state.approvals[0].runId = peer.id;
  assert.equal(replyState(run, data).pending[0].id, "approval");
  assert.deepEqual(replyState({ ...run, status: "completed" }, data).pending, []);
  peer.status = "cancelled";
  assert.deepEqual(replyState(run, data).pending, []);
});

test("terminal runs stop the waiting animation", () => {
  const data = snapshot();
  data.streams.run = chinese["Old reply"];
  for (const status of ["completed", "failed", "cancelled", "interrupted"]) {
    const state = replyState({ ...run, status }, data);
    assert.equal(state.active, false);
    assert.equal(state.feedback, false);
    assert.equal(state.stream, "");
  }
});

test("chat and sidebar use a single work status for shell activity", () => {
  const data = snapshot();
  data.runProgress = { run: [
    { id: "first", kind: "command", target: "cd", status: "completed" },
    { id: "second", kind: "command", target: "git status", status: "running" },
  ] };
  const state = replyState(run, data);
  assert.equal(state.action, "Processing work");
  assert.equal(state.context, "");
  data.state.bots.push({ id: run.botId } as Snapshot["state"]["bots"][number]);
  assert.equal(currentBotReplies(data).get(run.botId)?.action, state.action);
});

test("a stale reply prefix does not hide a fresh milestone", () => {
  const data = snapshot();
  data.streams[run.id] = "I will check.";
  data.runProgress = { run: [{ id: "note", kind: "note", target: "Both totals match.", status: "reported" }] };
  const status = replyState(run, data);
  assert.equal(status.stream, "I will check.");
  assert.equal(status.milestone, "Both totals match.");
  assert.notEqual(status.action, "Replying");
  data.runProgress = {};
  assert.equal(replyState(run, data).action, "Replying");
});

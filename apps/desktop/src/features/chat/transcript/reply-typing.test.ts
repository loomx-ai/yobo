import chinese from "../../../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { advanceReplies, syncReplies } from "./reply-typing.ts";
import type { Message, Snapshot } from "../../../../../shared/schema.ts";

const message: Message = {
  id: "reply", conversationId: "chat", role: "assistant", runId: "run",
  text: `${chinese["Hello"]}，${chinese["This is a reply"]}。`, created: "2026-11-03T12:00:00Z",
};
function snapshot(messages: Message[] = [], streams: Record<string, string> = {}): Snapshot {
  return {
    sequence: 1, runtimes: [], streams,
    state: {
      appInstalls: [], connections: [], connectionGrants: [], connectionRequests: [], connectorIntents: [], connectorReceipts: [],
      routines: [], workItems: [], deliveries: [], environmentHold: "",
      settings: { workdir: "", theme: "light", language: "zh-CN", codexPath: "", deepseekPath: "", qoderPath: "", opencodePath: "", defaultEngine: "codex" },
      bots: [], conversations: [], messages, runs: [], files: [], approvals: [], tools: [],
    },
  };
}

test("history is immediate while new replies type, including replies without a stream", () => {
  const history = syncReplies(snapshot([message]));
  assert.equal(history["message:reply"].shown, message.text);
  const next = syncReplies(snapshot([message, { ...message, id: "new" }]), history);
  assert.equal(next["message:new"].shown, "");
  assert.equal(next["message:reply"].shown, message.text);
  assert.equal(advanceReplies(next)["message:new"].shown, chinese["You"]);
  assert.equal(advanceReplies(history), history);
});

test("returning from a sidebar preview restores both saved replies without replaying either one", () => {
  const latest = { ...message, id: "result", runId: "other-run", text: "Result" };
  const chat = { ...snapshot([message, latest]), page: { instance: "host", base: "a", conversation: "chat" } };
  const other = { ...snapshot([latest]), page: { ...chat.page, base: "b", conversation: "other" } };
  let replies = syncReplies(chat);
  for (let i = 0; i < 2; i++) {
    replies = syncReplies(other, replies, chat.page);
    replies = syncReplies(chat, replies, other.page);
    assert.equal(replies["message:reply"].shown, message.text);
    assert.equal(replies["message:result"].shown, latest.text);
    assert.equal(advanceReplies(replies), replies);
  }
});

test("loading history shows older replies immediately while live appends keep typing", () => {
  const latest = { ...message, id: "latest", text: "Latest" };
  const tail = { ...snapshot([latest]), page: { instance: "host", base: "a", conversation: "chat", before: latest.id } };
  const expanded = { ...snapshot([message, latest]), page: { ...tail.page, base: "b", before: undefined } };
  let replies = syncReplies(expanded, syncReplies(tail), tail.page);
  assert.equal(replies["message:reply"].shown, message.text);
  const live = { ...snapshot([latest, { ...message, id: "new" }]), page: { ...tail.page, base: "c" } };
  replies = syncReplies(live, replies, expanded.page);
  assert.equal(replies["message:new"].shown, "");
  assert.equal(advanceReplies(replies)["message:new"].shown, chinese["You"]);

  const older = { ...snapshot([message]), page: { ...expanded.page, base: "d", after: message.id } };
  replies = syncReplies(older, replies, live.page);
  assert.equal(replies["message:reply"].shown, message.text);
  replies = syncReplies(live, replies, older.page);
  assert.equal(replies["message:new"].shown, message.text);
});

test("stream growth and persistence keep the visible prefix instead of restarting or jumping", () => {
  let replies = advanceReplies(syncReplies(snapshot([], { run: chinese["Hello"] })));
  assert.equal(replies["stream:run"].shown, chinese["You"]);
  replies = syncReplies(snapshot([], { run: message.text }), replies);
  assert.equal(replies["stream:run"].shown, chinese["You"]);
  replies = syncReplies(snapshot([message]), replies);
  assert.equal(replies["message:reply"].shown, chinese["You"]);
  assert.equal(replies["stream:run"], undefined);
  for (let i = 0; i < 20; i++) replies = advanceReplies(replies);
  assert.equal(replies["message:reply"].shown, message.text);
});

test("replacement text starts fresh and saved messages keep independent progress", () => {
  let replies = advanceReplies(syncReplies(snapshot([], { run: chinese["Old content"] })));
  replies = syncReplies(snapshot([], { run: chinese["New content"] }), replies);
  assert.equal(replies["stream:run"].shown, "");
  replies = advanceReplies(replies);
  replies = syncReplies(snapshot([{ ...message, text: chinese["Completely different final reply"] }]), replies);
  assert.equal(replies["message:reply"].shown, "");
  replies = advanceReplies(replies);
  replies = syncReplies(snapshot([message]), replies);
  assert.equal(replies["message:reply"].shown, "");
});

test("a follow-up finishes typing in the old bubble and starts typing in the new one", () => {
  const continuation = { ...message, id: "continuation", text: `${chinese["Hello"]}！` };
  const followup = { ...message, id: "follow-up", role: "user" as const, text: chinese["Test another website"] };
  let replies = advanceReplies(syncReplies({
    ...snapshot([], { run: message.text }), streamPositions: { run: message },
  }));
  const shown = replies["message:reply"].shown;
  assert.equal(shown, chinese["You"]);
  replies = syncReplies({
    ...snapshot([message, followup], { run: continuation.text }), streamPositions: { run: continuation },
  }, replies);
  assert.equal(replies["message:reply"].shown, message.text);
  assert.equal(replies["message:continuation"].shown, "");
  replies = syncReplies(snapshot([message, followup, continuation]), advanceReplies(replies));
  assert.equal(replies["message:continuation"].shown, shown);
});

test("typing preserves emoji, combining characters and Markdown source", () => {
  const text = `👨‍👩‍👧‍👦é **${chinese["Chinese"]}**\n\`\`\`ts\nconst x = 1;\n\`\`\``;
  let replies = syncReplies(snapshot([{ ...message, text }]), {});
  replies = advanceReplies(replies);
  assert.equal(replies["message:reply"].shown, "👨‍👩‍👧‍👦");
  replies = advanceReplies(replies);
  assert.equal(replies["message:reply"].shown, "👨‍👩‍👧‍👦e\u0301");
  for (let i = 0; i < 100; i++) replies = advanceReplies(replies);
  assert.equal(replies["message:reply"].shown, text);
});

test("large buffered replies catch up within a bounded number of ticks", () => {
  let replies = syncReplies(snapshot([{ ...message, text: chinese["Repeated character"].repeat(32000) }]), {});
  for (let i = 0; i < 350; i++) replies = advanceReplies(replies);
  assert.equal(replies["message:reply"].shown.length, 32000);
});

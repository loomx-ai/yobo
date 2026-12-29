import assert from "node:assert/strict";
import test from "node:test";
import { conversationRows, exchangeAuthors, pairMessages, messageMentions } from "./bot-exchanges.ts";
import type { Bot, Message, Run } from "../../../../../shared/schema.ts";
import { trimMentionDraft } from "../composer/bot-mentions.ts";

const message = (id: string, from?: string, to?: string, kind = "request"): Message => ({
  id, conversationId: "chat", role: from ? "bot" : "user", text: id, created: "2026-11-04T07:00:00Z",
  ...(from ? { fromBotId: from, toBotId: to, exchangeKind: kind } : {}),
});

test("sender keeps sent and received entries apart; recipient collapses adjacent exchanges", () => {
  const request = message("request", "a", "b");
  const acknowledgement = message("ack", "b", "a", "reply");
  const result = message("result", "b", "a", "reply");
  const summary = message("private summary");
  const sender = conversationRows([message("user"), request, acknowledgement, result, summary], "a");
  assert.deepEqual(sender.map((r) => r.kind), ["message", "sent", "reply", "message"]);
  assert.equal(sender[2].kind !== "message" && sender[2].messages.length, 2);
  const receiver = conversationRows([request, acknowledgement, result], "b");
  assert.equal(receiver.length, 1);
  assert.equal(receiver[0].kind !== "message" && receiver[0].messages.length, 3);
  assert.equal(conversationRows([request, message("private"), result], "b").length, 3);
});

test("both transcripts preserve midnight and fifteen-minute pauses inside adjacent exchanges", () => {
  const exchanges = ["2026-11-02T23:59", "2026-11-03T00:01", "2026-11-03T00:15:59", "2026-11-03T00:30:59"]
    .map((created) => ({ ...message(created, "a", "b"), created }));
  const expected = exchanges.filter((_, index) => index !== 2).map((m) => m.id);
  assert.deepEqual(conversationRows(exchanges, "a").filter((row) => row.showTime).map((row) => row.id), expected);
  assert.deepEqual(exchangeAuthors(exchanges).filter((group) => group.showTime).map((group) => group.id), expected);
});

test("details have the same chronology from both entry sides and never include another peer", () => {
  const messages = [message("request", "a", "b"), message("other", "a", "c"), message("ack", "b", "a", "reply"), message("answer", "b", "a", "reply"), message("private")];
  const a = pairMessages(messages, "a", "b");
  const b = pairMessages(messages, "b", "a");
  assert.deepEqual(a, b);
  assert.deepEqual(a.map((m) => m.id), ["request", "ack", "answer"]);
  assert.deepEqual(exchangeAuthors(a).map((g) => [g.botId, g.messages.length]), [["a", 1], ["b", 2]]);
});

test("persisted mentions preserve same-name identities; old ambiguous text is never guessed", () => {
  const bots = [{ id: "a", name: "test" }, { id: "b", name: "test" }] as Bot[];
  const m = { ...message("user"), text: "😀 @test @test", mentions: [{ botId: "b", start: 3, end: 8 }, { botId: "a", start: 9, end: 14 }] };
  assert.deepEqual(messageMentions(m, undefined, bots).map((m) => m.botId), ["b", "a"]);
  const old = { ...m, mentions: undefined };
  assert.deepEqual(messageMentions(old, { targetBotIds: ["a", "b"] } as Run, bots), []);
  assert.equal(messageMentions({ ...old, text: "mail@test.com @test" }, { targetBotIds: ["a"] } as Run, [bots[0]])[0].start, 14);
  const trimmed = trimMentionDraft({ text: " \n😀 @test  ", mentions: [{ botId: "a", start: 5, end: 10 }] });
  assert.equal(trimmed.text, "😀 @test");
  assert.equal(trimmed.text.slice(trimmed.mentions[0].start, trimmed.mentions[0].end), "@test");
});

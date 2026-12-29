import assert from "node:assert/strict";
import test from "node:test";
import { commandBuilder, sha256, type Detail, type Message, type Row } from "../../../../../shared/device-sync.ts";
import { answerCommand, readEditableMessage, selectRemoteAnswer } from "./composer-actions.ts";

const cursor = { environmentId: "host", scope: "chat", dataEpoch: "e", authorizationVersion: 2, sequence: 9 };
const detail: Detail = { cursor, messages: [], channel: false, workspaceRef: "project", before: "", executionRevision: 7, permissions: ["send"],
  editBase: { messageId: "user", messageVersion: "v", tailVersion: "tail" } };
const message: Message = { role: "assistant", text: "", runId: "run", unread: false };
const row: Row<Message> = { kind: "message", id: "q", botId: "b", conversationId: "chat", revision: 3 };
const question = { text: "Choose", options: [], workItemId: "work" };
const card = { ...row, value: { ...message, question } };
const build = commandBuilder(cursor.environmentId, cursor.dataEpoch);

test("a selected answer is independent of the visible page but bound to the owner and question", () => {
  const target = selectRemoteAnswer(cursor, card);
  const next = { ...detail, cursor: { ...cursor, sequence: 10 } };
  const answer = answerCommand(build, next, true, target, "main");
  assert.deepEqual([answer.type, answer.target, answer.payload], ["work.answer", "work", { questionId: "q", text: "main" }]);
  const standalone = selectRemoteAnswer(cursor, { ...row, value: { ...message, question: { ...question, workItemId: undefined } } });
  const ordinary = answerCommand(build, next, true, standalone, "other");
  assert.deepEqual([ordinary.type, ordinary.target, ordinary.payload],
    ["message.send", "chat", { questionId: "q", text: "other", executionRevision: 7, workspaceRef: "project" }]);
  const rejected = (change: Partial<Detail>) => assert.throws(() => answerCommand(build, { ...detail, ...change }, true, target, "no"));
  for (const key of ["environmentId", "dataEpoch", "scope", "authorizationVersion"]) {
    rejected({ cursor: { ...cursor, [key]: "changed" } });
  }
  rejected({ permissions: ["view"] });
  rejected({ channel: true });
  rejected({ removedMessages: ["q"] });
  rejected({ messages: [row] });
  for (const change of [{ answer: "already handled" }, { workItemId: "other" }, { resolution: "expired" }]) {
    rejected({ messages: [{ ...row, value: { ...message, question: { ...question, ...change } } }] });
  }
  const automatic = selectRemoteAnswer(cursor, { ...card, value: { ...card.value, source: "event_task" } });
  const authorized = { ...detail, permissions: ["send", "approve"] };
  assert.throws(() => answerCommand(build, detail, true, automatic, "no"));
  assert.throws(() => answerCommand(build, authorized, false, automatic, "no"));
  assert.equal(answerCommand(build, authorized, true, automatic, "yes").type, "work.answer");
});

test("off-page editing requires the same authorized edit base, row revision and complete verified text", async () => {
  const user = { ...row, id: "user", value: { ...message, role: "user", text: "preview" } };
  const text = "The full original body";
  const encoded = new TextEncoder().encode(text);
  const full = { ...user, textReference: { bytes: encoded.length, checksum: await sha256(encoded) } };
  const read = (fresh: Detail, page: Pick<Detail, "cursor" | "messages">, cancelled = false) => {
    const controller = new AbortController();
    return readEditableMessage({ async json<T>(path: string) {
      if (path === "/conversations/chat") return fresh as T;
      if (path === "/conversations/chat/history?at=user") {
        if (cancelled) controller.abort();
        return page as T;
      }
      assert.match(path, /^\/conversations\/chat\/messages\/user\/text\?revision=3&dataEpoch=e&authorizationVersion=2&offset=0$/);
      return { text, nextOffset: encoded.length } as T;
    } }, cursor, user, controller.signal);
  };
  const page = { cursor, messages: [full] };
  const result = await read(detail, page);
  assert.equal(result?.text, text);
  assert.equal(result?.edit.messageVersion, "v");
  assert.equal(result?.edit.tailVersion, "tail");
  assert.equal(result?.edit.executionRevision, detail.executionRevision);
  assert.equal(await read({ ...detail, permissions: [] }, page), undefined);
  assert.equal(await read({ ...detail, editBase: { ...detail.editBase!, messageId: "new-user" } }, page), undefined);
  assert.equal(await read(detail, { ...page, messages: [{ ...full, revision: 4 }] }), undefined);
  assert.equal(await read(detail, { ...page, cursor: { ...cursor, authorizationVersion: 3 } }), undefined);
  assert.equal(await read(detail, { ...page, cursor: { ...cursor, sequence: 10 } }), undefined);
  await assert.rejects(() => read(detail, page, true), { name: "AbortError" });
});

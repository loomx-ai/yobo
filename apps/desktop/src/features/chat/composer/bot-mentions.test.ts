import chinese from "../../../../../shared/test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { createSearchMatcher } from "../../../search.ts";
import { insertMention, mentionedBotIds, mentionCandidates, mentionLabel, mentionQuery, selectApp, trimMentionDraft } from "./bot-mentions.ts";

test("mention search follows the caret and ignores email addresses and URLs", () => {
  assert.deepEqual(mentionQuery(`${chinese["Please"]} @te ${chinese["Follow-up"]}`, 5), { start: 2, end: 5, query: "te" });
  assert.deepEqual(mentionQuery("@", 1), { start: 0, end: 1, query: "" });
  assert.deepEqual(mentionQuery(`（@${chinese["Code"]}`, 4), { start: 1, end: 4, query: chinese["Code"] });
  assert.equal(mentionQuery("name@test", 9), null);
  assert.equal(mentionQuery("https://host/@test", 18), null);
  assert.equal(mentionQuery("@test\nnext", 10), null);
  assert.equal(mentionQuery("@test", 0), null);
});

test("application selection stays separate from Bot delegation through edits", () => {
  const initial = { text: "  @Gmail send release ", mentions: [] };
  const selected = selectApp(initial, 2, 8, { appId: "gmail", connectionId: "work-account" });
  assert.deepEqual(mentionedBotIds(selected), []);
  assert.deepEqual(trimMentionDraft(selected).appRefs, [{ appId: "gmail", connectionId: "work-account" }]);
  const replaced = selectApp(selected, 0, 0, { appId: "gmail", connectionId: "other-account" });
  assert.deepEqual(replaced.appRefs, [{ appId: "gmail", connectionId: "other-account" }]);
});

test("same-name Bots remain distinct selectable identities, excluding self", () => {
  const bots = [{ id: "self", name: "Yobo" }, { id: "one", name: "test" }, { id: "two", name: "test" }, { id: "three", name: "test helper" }];
  const candidates = (query: string) => mentionCandidates(bots, "self", createSearchMatcher(query, true));
  assert.deepEqual(candidates("TEST").map((b) => b.id), ["one", "two", "three"]);
  assert.equal(candidates("").length, 3);
  assert.equal(candidates("missing").length, 0);
  assert.equal(candidates("test h")[0].id, "three");
  assert.equal(mentionLabel(bots[1], bots), "test (1)");
  assert.equal(mentionLabel(bots[2], bots), "test (2)");
});

test("inline mentions keep distinct identities and offsets across edits", () => {
  let draft = insertMention({ text: `${chinese["Please"]} @te ${chinese["Help"]}`, mentions: [] }, 2, 5, { id: "one", name: "test" });
  draft = insertMention(draft, draft.text.length, draft.text.length, { id: "two", name: "test" });
  assert.deepEqual(mentionedBotIds(draft), ["one", "two"]);
  for (const m of draft.mentions) assert.equal(draft.text.slice(m.start, m.end), "@test");
  const replaced = insertMention(draft, draft.mentions[0].start, draft.mentions[0].end, { id: "two", name: "test" });
  assert.deepEqual(mentionedBotIds(replaced), ["two"]);
});

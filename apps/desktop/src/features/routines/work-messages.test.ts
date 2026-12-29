import assert from "node:assert/strict";
import test from "node:test";
import type { State } from "../../../../shared/schema.ts";
import { translateError, translator } from "../../i18n.ts";
import { formatSyncedWorkResult, localizeWorkMessages } from "./work-messages.ts";

test("routine messages localize system fields across languages and keep report Markdown intact", () => {
  const error = "Codex did not return the requested structured final answer.";
  const reason = "The last execution requires attention. " + error;
  const name = "My · report";
  const old = name + " · failed\n\n\n" + error;
  const markdown = "| Failed | Stars |\n|---|---|\n| demo | 42 |";
  const st = {
    workItems: [{ id: "w", routineName: name }], runs: [{ id: "r", status: "failed", error }],
    routines: [{ id: "schedule", name }],
    deliveries: [
      { messageId: "old", workItemId: "w", runId: "r", text: old },
      { messageId: "new", workItemId: "w", runId: "r2", routineName: name, workStatus: "completed", text: markdown },
    ],
    messages: [
      { id: "old", role: "assistant", runId: "r", text: old },
      { id: "new", role: "assistant", runId: "r2", text: markdown },
      { id: "notice", source: "routine_notice", routineId: "schedule", text: name + " · " + reason },
      { id: "ordinary", role: "assistant", text: old },
    ],
  } as unknown as State;
  for (const locale of ["zh-CN", "zh-TW", "en"] as const) {
    const [oldMessage, newMessage, notice, ordinary] = localizeWorkMessages(st, locale);
    const t = translator(locale);
    assert.equal(oldMessage.text, name + " · " + t("Failed") + "\n\n" + translateError(error, locale));
    assert.equal(newMessage.text, name + " · " + t("Completed") + "\n\n" + markdown);
    assert.equal(notice.text, name + " · " + translateError(reason, locale));
    assert.deepEqual(formatSyncedWorkResult({ role: "assistant", text: st.messages[2].text, unread: false,
      runId: "", routineNoticeName: name }, st.messages[2].text, locale), { text: notice.text, diagnostic: notice.diagnostic });
    assert.equal(ordinary.text, old);
  }
  assert.equal(st.messages[0].text, old);
  const failed = st.deliveries[1];
  failed.workStatus = "failed";
  failed.text = "";
  failed.workError = "Provider diagnostic 413-xyz";
  const localized = localizeWorkMessages(st, "zh-CN")[1];
  assert.equal(localized.diagnostic, failed.workError);
  assert.ok(!localized.text.includes("413-xyz"));
});

test("Codex session timeouts explain that the routine was never submitted", () => {
  const workError = "Codex session creation timed out before the prompt was sent: context deadline exceeded";
  const st = {
    workItems: [], routines: [], runs: [],
    messages: [{ id: "m", runId: "r", role: "assistant" }],
    deliveries: [{ messageId: "m", runId: "r", routineName: "Daily review", workStatus: "failed", workError }],
  } as unknown as State;
  for (const locale of ["en", "zh-CN", "zh-TW"] as const) {
    const [message] = localizeWorkMessages(st, locale);
    assert.match(message.text, /Codex/);
    assert.doesNotMatch(message.text, /context deadline exceeded/);
    assert.equal(message.diagnostic, undefined);
    if (locale === "en") assert.match(message.text, /request was not sent/);
  }
});

test("remote and local interrupted deliveries render the same reply and technical details", () => {
  const routineName = "GitHub monitor";
  const workError = "context canceled\nNative execution state is unknown: Codex interrupt confirmation timed out";
  const body = "Checked **2** PRs.";
  const header = routineName + " · interrupted";
  const prefix = `${header}\n\n${body}\n`;
  const text = prefix + workError;
  const fields = { routineName, workStatus: "interrupted", held: true };
  const synced = { role: "assistant", text, unread: false, runId: "run",
    workResult: { ...fields, bodyStart: header.length, bodyEnd: prefix.length, hasError: true, hasResult: true } };
  const st = { workItems: [], routines: [], runs: [], messages: [{ ...synced, id: "m" }],
    deliveries: [{ ...fields, workError, text: body, messageId: "m", runId: "run" }],
  } as unknown as State;
  for (const locale of ["zh-CN", "zh-TW", "en"] as const) {
    const [{ text: localText, diagnostic }] = localizeWorkMessages(st, locale);
    assert.deepEqual(formatSyncedWorkResult(synced, text, locale), { text: localText, diagnostic });
  }
});

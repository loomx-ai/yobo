import chinese from "./test-data/chinese.json" with { type: "json" };
import assert from "node:assert/strict";
import test from "node:test";
import { translateError } from "./errors.cjs";
import catalog from "./error-messages.json" with { type: "json" };

test("every application error has both translations and preserves ordered format arguments", () => {
  for (const { en, zh, tw } of catalog) {
    assert.ok(en.trim() && zh?.trim() && tw?.trim(), en);
    for (const translation of [zh, tw]) {
      assert.deepEqual(translation.match(/%[sdw]/g), en.match(/%[sdw]/g), en);
    }
  }
});

test("application errors default to English and render in either Chinese locale", () => {
  const message = "The Agent has changed. Reopen the model picker.";
  assert.equal(translateError(message), message);
  assert.equal(translateError(message, "zh-CN"), `Agent ${chinese["Changed simplified"]}，${chinese["Reopen model selection simplified"]}`);
  assert.equal(translateError(message, "zh-TW"), `Agent ${chinese["Changed traditional"]}，${chinese["Reopen model selection traditional"]}`);
  assert.equal(translateError(chinese["Invalid or oversized request"], "en"), "The request is invalid or too large.");
});

test("wrapped failures translate application copy while preserving diagnostics", () => {
  assert.equal(translateError("Request failed (503)", "zh-CN"), `${chinese["Request failed"]} (503)`);
  assert.equal(
    translateError("Error invoking remote method 'copy-text': Error: Clipboard content is invalid or too large.", "zh-CN"),
    `Error invoking remote method 'copy-text': Error: ${chinese["Invalid or oversized copy text"]}`,
  );
  assert.equal(translateError(`Set up the ${chinese["My"]} Agent runtime first.`, "zh-TW"), `${chinese["Set up first"]} ${chinese["My"]} Agent ${chinese["Executor"]}`);
  const diagnostic = `EACCES: /Users/${chinese["User"]}/Private file.txt\nRequest failed (500)`;
  assert.equal(translateError(diagnostic, "zh-CN"), diagnostic);
  assert.equal(translateError("A model wrote: Request failed (500)", "zh-CN"), "A model wrote: Request failed (500)");
  assert.equal(
    translateError("Files have been generated, but the summary is not ready: Bot not found.", "zh-CN"),
    `${chinese["File created"]}，${chinese["Summary not ready"]}：Bot ${chinese["Not found"]}`,
  );
  assert.equal(
    translateError(`The command failed: exit status 1\nBot not found.\n${chinese["User content"]}`, "zh-CN"),
    `${chinese["Command failed"]}：exit status 1\nBot not found.\n${chinese["User content"]}`,
  );
});

const chinese = require("../../../shared/test-data/chinese.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const { bridge } = require("../fixtures/clipboard-bridge.cjs");

test("production preload and main handler pass complete text to the native clipboard", async () => {
  const copied = [];
  const { desktop } = bridge({ writeText: (text) => copied.push(text) });
  await desktop.copyText(`${chinese["Chinese reply"]}\n\n${chinese["Keep line breaks"]} ✓`);
  assert.deepEqual(copied, [`${chinese["Chinese reply"]}\n\n${chinese["Keep line breaks"]} ✓`]);
});

test("clipboard IPC rejects foreign pages, foreign senders and invalid payloads", () => {
  const copied = [];
  const { handler, event } = bridge({ writeText: (text) => copied.push(text) });
  assert.throws(() => handler({ ...event, sender: {} }, "text"), /Untrusted caller/);
  assert.throws(() => handler({ ...event, senderFrame: { url: "https://example.com/" } }, "text"), /Untrusted page/);
  for (const value of [null, {}, 123, "x".repeat(2 * 1024 * 1024 + 1)])
    assert.throws(() => handler(event, value), /Clipboard content is invalid or too large/);
  assert.deepEqual(copied, []);
});

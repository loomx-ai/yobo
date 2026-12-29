const chinese = require("../../../shared/test-data/chinese.json");
const assert = require("node:assert/strict");
const test = require("node:test");
const { bridge } = require("../fixtures/clipboard-bridge.cjs");

test("real Electron clipboard round trip", async () => {
  const { app, clipboard } = require("electron");
  await app.whenReady();
  const previousText = clipboard.readText();
  try {
    const { desktop } = bridge(clipboard);
    const text = `Yobo ${chinese["Native clipboard check"]}\n${chinese["Second line"]} ✓`;
    await desktop.copyText(text);
    assert.equal(clipboard.readText(), text);
  } finally {
    clipboard.writeText(previousText);
    setImmediate(() => app.quit());
  }
});

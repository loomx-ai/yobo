const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const test = require("node:test");
const startUpdates = require("../../main/updates.cjs");

test("a changed host hands over before restart and rejects a stale replacement", async () => {
  const steps = [];
  const session = { pid: 100 };
  const next = { pid: 200, serverSha256: "new" };
  const options = {
    session, digest: "new", request: async (route, body) => steps.push(body.cancel ? "cancel" : route),
    background: {
      configure: async () => steps.push("configure"),
      stop: async keep => { assert.equal(keep, true); steps.push("stop"); },
      load: async () => { steps.push("load"); return next; },
    },
  };
  assert.equal(await startUpdates.refreshHost(options), next);
  assert.deepEqual(steps, ["/device-sync/handover", "configure", "stop", "load"]);
  steps.length = 0;
  assert.equal(await startUpdates.refreshHost({ ...options, session: next }), next);
  assert.deepEqual(steps, []);
  await assert.rejects(startUpdates.refreshHost({ ...options, digest: "other" }), /did not start/);
});

test("an upgrade preserves active work and prompts for a later restart", async () => {
  const session = { serverSha256: "prior" };
  const steps = [];
  const current = await startUpdates.refreshHost({
    session, digest: "new", onBusy: () => steps.push("inform"),
    request: async (route, body) => {
      if (!body.cancel) throw Object.assign(Error("Busy"), { code: "HOST_BUSY" });
      steps.push("cancel");
    },
  });
  assert.equal(current, session);
  assert.deepEqual(steps, ["cancel", "inform"]);
});

test("a packaged preview does not register or check for updates", () => {
  const updater = new EventEmitter();
  startUpdates(new EventEmitter(), updater, {}, text => text);
  assert.deepEqual(updater.eventNames(), []);
});

test("stable update checks tolerate a missing feed and defer installation until quit", async () => {
  const app = Object.assign(new EventEmitter(), { getVersion: () => "0.1.0" });
  const updater = new EventEmitter();
  let feed, notification;
  updater.setFeedURL = ({ url }) => { feed = url; };
  updater.checkForUpdates = () => updater.emit("error", Error("offline"));
  const dialog = { showMessageBox: async ({ message }) => { notification = message; } };
  startUpdates(app, updater, dialog, text => text, "example/yobo");
  assert.equal(feed, `https://update.electronjs.org/example/yobo/darwin-${process.arch}/0.1.0`);
  assert.equal(notification, undefined);
  updater.emit("update-downloaded");
  assert.match(notification, /quit/);
  app.emit("will-quit");
});

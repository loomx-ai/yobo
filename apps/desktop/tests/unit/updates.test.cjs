const assert = require("node:assert/strict");
const { createHash } = require("node:crypto");
const { EventEmitter } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { fileURLToPath } = require("node:url");
const startUpdates = require("../../main/updates.cjs");
const updateSession = require("../../main/update-session.cjs");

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
  assert.equal(startUpdates({ app: new EventEmitter(), updater }), undefined);
  assert.deepEqual(updater.eventNames(), []);
});

const release = {
  tag_name: "v0.10.0",
  assets: [{
    name: `Yobo-0.10.0-mac-${process.arch}.zip`, state: "uploaded", size: 8,
    digest: `sha256:${createHash("sha256").update("abcdefgh").digest("hex")}`,
  }],
};

async function setup(context, { metadata = release, content = "abcdefgh", restart } = {}) {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "yobo updates "));
  const app = Object.assign(new EventEmitter(), { getVersion: () => "0.9.9", getPath: () => directory });
  const updater = new EventEmitter();
  const calls = [], states = [], feeds = [];
  updater.setFeedURL = ({ url }) => {
    const feed = JSON.parse(fs.readFileSync(fileURLToPath(url), "utf8"));
    feeds.push({ version: feed.name, content: fs.readFileSync(fileURLToPath(feed.url), "utf8") });
  };
  updater.checkForUpdates = () => updater.emit("update-downloaded");
  const updates = startUpdates({
    app, updater, repository: "example/yobo", restart,
    notify: state => states.push(state),
    fetchURL: async url => {
      calls.push(url);
      if (calls.length === 1) return metadata instanceof Response ? metadata : Response.json(metadata);
      if (typeof content === "function") return content();
      return new Response(new ReadableStream({
        start(controller) {
          controller.enqueue(Buffer.from(content.slice(0, 3)));
          controller.enqueue(Buffer.from(content.slice(3)));
          controller.close();
        },
      }));
    },
  });
  context.after(() => {
    app.emit("before-quit");
    fs.rmSync(directory, { recursive: true, force: true });
  });
  await new Promise(resolve => setImmediate(resolve));
  return { calls, states, feeds, updates, updater, app, directory };
}

test("only a newer stable release with an uploaded, matching, verifiable archive is offered", async context => {
  for (const metadata of [
    new Response(null, { status: 404 }), new Response(null, { status: 503 }),
    { ...release, prerelease: true }, { ...release, draft: true },
    { ...release, assets: [{ ...release.assets[0], name: "Yobo-0.10.0-mac-other.zip" }] },
    { ...release, assets: [{ ...release.assets[0], digest: null }] },
    ...["0.9.9", "0.9.1", "0.11.0-rc.1"].map(version => ({
      tag_name: `v${version}`, assets: [{ ...release.assets[0], name: `Yobo-${version}-mac-${process.arch}.zip` }],
    })),
  ]) {
    const { calls, updates } = await setup(context, { metadata });
    assert.equal(updates.status(), undefined);
    assert.equal(calls.length, 1);
  }
});

test("confirmation pins one archive, reports byte progress and installs the local copy exactly once", async context => {
  const restarts = [];
  const { calls, states, feeds, updates, updater } = await setup(context, {
    restart: async (...args) => { restarts.push(args); return true; },
  });
  assert.equal(updates.status().phase, "available");
  await updates.download("0.9.9");
  await updates.finish("0.10.0", {});
  assert.deepEqual(calls, ["https://api.github.com/repos/example/yobo/releases/latest"]);
  assert.deepEqual(feeds, []);
  await Promise.all([updates.download("0.10.0"), updates.download("0.10.0")]);
  assert.equal(calls.length, 2);
  assert.equal(calls[1], `https://github.com/example/yobo/releases/download/v0.10.0/${release.assets[0].name}`);
  assert.deepEqual(feeds, [{ version: "0.10.0", content: "abcdefgh" }]);
  assert.deepEqual(states.filter(state => state.phase === "downloading").map(state => state.received), [0, 3, 8]);
  assert.equal(updates.status().phase, "ready");
  updater.emit("update-downloaded");
  await Promise.all([updates.finish("0.10.0", { botId: "bot" }), updates.finish("0.10.0", {})]);
  assert.deepEqual(restarts, [["0.10.0", { botId: "bot" }]]);
  assert.equal(updates.status().phase, "restarting");
});

test("short, oversized and corrupt downloads never reach the native updater", async context => {
  for (const content of ["abc", "abcdefghi", "abcdefgh".toUpperCase()]) {
    const { updates, feeds } = await setup(context, { content });
    await updates.download("0.10.0");
    assert.equal(updates.status().phase, "failed");
    assert.deepEqual(feeds, []);
  }
});

test("quitting clears the local archive before the service exits", async context => {
  const { updates, updater, app, directory } = await setup(context);
  updater.checkForUpdates = () => {};
  await updates.download("0.10.0");
  assert.equal(updates.status().phase, "installing");
  assert.equal(fs.readdirSync(directory).length, 1);
  app.emit("before-quit");
  assert.deepEqual(fs.readdirSync(directory), []);
});

test("download and native verification failures allow retries, active work postpones the restart", async context => {
  context.mock.timers.enable({ apis: ["setTimeout"] });
  let offline = true, busy = true;
  const { updates, updater } = await setup(context, {
    content: () => offline ? new Response(null, { status: 503 }) : new Response("abcdefgh"),
    restart: async () => !busy,
  });
  await updates.download("0.10.0");
  assert.equal(updates.status().phase, "failed");
  offline = false;
  updater.checkForUpdates = () => updater.emit("error", Error("Invalid signature"));
  await updates.download("0.10.0");
  assert.equal(updates.status().phase, "failed");
  updater.checkForUpdates = () => updater.emit("update-downloaded");
  await updates.download("0.10.0");
  await updates.finish("0.10.0", {});
  assert.equal(updates.status().phase, "waiting");
  busy = false;
  context.mock.timers.tick(5000);
  assert.equal(updates.status().phase, "ready");
  await updates.finish("0.10.0", {});
  assert.equal(updates.status().phase, "restarting");
});

test("only the installed version recovers the encrypted local draft once", async context => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-update-session-"));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  const storage = { encryptString: text => Buffer.from(text), decryptStringAsync: async data => ({ result: data.toString() }) };
  const snapshot = { botId: "bot", address: "local/chat", draft: "keep this draft" };
  updateSession.save(storage, directory, "0.10.0", snapshot);
  assert.ok(!fs.readFileSync(path.join(directory, "update-session.json"), "utf8").includes(snapshot.draft));
  assert.equal(await updateSession.resume({ getVersion: () => "0.9.9" }, storage, directory), undefined);
  const app = { getVersion: () => "0.10.0" };
  assert.deepEqual(await updateSession.resume(app, storage, directory), { version: "0.10.0", ...snapshot });
  assert.equal(await updateSession.resume(app, storage, directory), undefined);
});

const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { install, blocked, readChoice, writeChoice } = require("../../main/telemetry.cjs");

test("statistics preserve explicit opt-out and fail closed on missing or damaged choices", context => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-stats-"));
  context.after(() => fs.rmSync(root, { recursive: true }));
  const dir = path.join(root, "telemetry");
  assert.equal(readChoice(dir), "new");
  for (const choice of ["on", "pending", "off"]) {
    writeChoice(dir, choice);
    assert.equal(readChoice(dir), choice);
  }
  writeChoice(dir, "bad");
  assert.equal(readChoice(dir), "invalid");
  fs.unlinkSync(path.join(dir, "choice"));
  assert.equal(readChoice(dir), "invalid");
  assert.ok(blocked({ DO_NOT_TRACK: "1" }));
  assert.ok(blocked({ YOBO_TELEMETRY_DISABLED: "TRUE" }));
  assert.ok(!blocked({ DO_NOT_TRACK: "0" }));
});

test("ordinary builds cannot enable statistics and DNT retains the explicit choice", async context => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-stats-"));
  const dir = path.join(root, "telemetry");
  const previous = process.env.DO_NOT_TRACK;
  context.after(() => {
    if (previous === undefined) delete process.env.DO_NOT_TRACK;
    else process.env.DO_NOT_TRACK = previous;
    fs.rmSync(root, { recursive: true });
  });
  const local = { url: "http://127.0.0.1:1", statistics: { dir, version: "1.2.3", secret: "test" } };
  const calls = [];
  context.mock.method(global, "fetch", async (_, options) => {
    calls.push(JSON.parse(options.body).op);
    return { ok: true };
  });
  const event = { sender: { mainFrame: {} } };
  event.senderFrame = event.sender.mainFrame;
  function bridge(stable, isPackaged) {
    let invoke;
    const app = { isPackaged, getVersion: () => "1.2.3" };
    const ipcMain = { handle: (_, handler) => { invoke = op => handler(event, op); } };
    const stats = install({ app, ipcMain, validate() {}, stable, session: () => local, host: () => "child", locale: () => "en" });
    context.after(() => stats.pause());
    return invoke;
  }
  for (const invoke of [bridge(false, true), bridge(true, false)]) {
    assert.deepEqual(await invoke("status"), { enabled: false, unavailable: true });
    await invoke("on");
    await invoke("ready");
    assert.equal(readChoice(dir), "new");
  }
  process.env.DO_NOT_TRACK = "1";
  const invoke = bridge(true, true);
  assert.deepEqual(await invoke("ready"), { enabled: false, blocked: true });
  assert.equal(readChoice(dir), "new");
  writeChoice(dir, "on");
  assert.deepEqual(await invoke("status"), { enabled: true, blocked: true });
  await invoke("off");
  assert.equal(readChoice(dir), "off");
  await invoke("on");
  assert.equal(readChoice(dir), "off");
  assert.deepEqual(calls, ["suspend", "off"]);
});

test("stable statistics start on ready for new profiles and revoke before clearing", async context => {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-stats-"));
  context.after(() => fs.rmSync(root, { recursive: true }));
  const dir = path.join(root, "telemetry");
  const local = { url: "http://127.0.0.1:1", statistics: { dir, version: "1.2.3", secret: "test" } };
  const calls = [];
  context.mock.method(global, "fetch", async (_, options) => {
    const body = JSON.parse(options.body);
    calls.push(body);
    if (body.op === "off") assert.equal(readChoice(dir), "pending");
    return { ok: true };
  });
  let invoke;
  const app = { isPackaged: true, getVersion: () => "1.2.3" };
  const ipcMain = { handle: (_, handler) => { invoke = handler; } };
  const event = { sender: { mainFrame: {} } };
  event.senderFrame = event.sender.mainFrame;
  const stats = install({ app, ipcMain, validate() {}, stable: true, session: () => local, host: () => "child", locale: () => "en" });
  context.after(() => stats.pause());
  if (blocked(process.env)) {
    assert.ok((await invoke(event, "ready")).blocked);
    assert.deepEqual(calls.map(call => call.op), ["suspend"]);
    return;
  }
  assert.deepEqual(await invoke(event, "status"), { enabled: false, invalid: false });
  assert.equal(readChoice(dir), "new");
  assert.equal(calls.length, 0);
  assert.deepEqual(await invoke(event, "ready"), { enabled: true, invalid: false });
  assert.equal(readChoice(dir), "on");
  assert.equal(calls[0].op, "renew");
  assert.equal(calls[0].source, "default");
  await invoke(event, "action", "usage/raw-prompt");
  assert.ok(!JSON.stringify(calls).includes("raw-prompt"));
  await invoke(event, "off");
  assert.equal(readChoice(dir), "off");
  assert.equal((await invoke(event, "ready")).enabled, false);
  assert.equal(calls.at(-1).op, "off");
  writeChoice(dir, "pending");
  assert.equal((await invoke(event, "ready")).enabled, false);
  assert.equal(readChoice(dir), "off");
  writeChoice(dir, "bad");
  assert.deepEqual(await invoke(event, "ready"), { enabled: false, invalid: true });
  assert.equal(readChoice(dir), "invalid");
  assert.equal(calls.filter(call => call.op === "renew").length, 1);
});

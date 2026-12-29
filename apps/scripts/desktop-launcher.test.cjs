const assert = require("node:assert/strict");
const { execFileSync } = require("node:child_process");
const fs = require("node:fs/promises");
const os = require("node:os");
const path = require("node:path");
const test = require("node:test");
const { desktopLauncher } = require("./desktop-launcher.cjs");

test("development launches Electron as a desktop app and keeps environment values off argv", t => {
  const script = require.resolve("./desktop-launcher.cjs");
  const cached = require.cache[script];
  t.after(() => { require.cache[script] = cached; });
  delete require.cache[script];
  const spawn = t.mock.method(require("node:child_process"), "spawn", () => ({}));
  const { launchDesktop } = require(script);
  const root = path.resolve(__dirname, "..");
  const bundle = path.resolve("Yobo Dev.app");
  const executable = process.platform === "darwin" ? path.join(bundle, "Contents/MacOS/Electron")
    : path.resolve("Electron Dev", process.platform === "win32" ? "electron.exe" : "electron");
  const env = { YOBO_DEV: "1", TEST_VALUE: "environment only", ELECTRON_RUN_AS_NODE: "1" };
  launchDesktop(executable, env);
  assert.equal(spawn.mock.callCount(), 1);
  const [command, args, options] = spawn.mock.calls[0].arguments;
  assert.deepEqual(options.env, { YOBO_DEV: "1", TEST_VALUE: "environment only" });
  assert.equal(env.ELECTRON_RUN_AS_NODE, "1");
  assert.equal(options.cwd, root);
  if (process.platform === "darwin") {
    assert.equal(command, "/usr/bin/swift");
    assert.deepEqual(args, [path.join(__dirname, "open-desktop.swift"), bundle, root]);
  } else {
    assert.equal(command, executable);
    assert.deepEqual(args, ["."]);
    assert.equal(options.windowsHide, true);
  }
});

test("Linux and Windows use Electron without creating a macOS bundle", {
  skip: process.platform === "darwin",
}, async t => {
  const modulePath = require.resolve("electron");
  const cached = require.cache[modulePath];
  const executable = path.resolve("Electron Dev", process.platform === "win32" ? "electron.exe" : "electron");
  require.cache[modulePath] = { exports: executable };
  t.after(() => {
    if (cached) require.cache[modulePath] = cached;
    else delete require.cache[modulePath];
  });
  assert.equal(await desktopLauncher(), executable);
});

test("macOS development uses a distinct signed launcher and reuses it across starts", {
  skip: process.platform !== "darwin",
}, async t => {
  const directory = await fs.mkdtemp(path.join(os.tmpdir(), "yobo-launcher-test-"));
  t.after(() => fs.rm(directory, { recursive: true, force: true }));
  const original = require("electron");
  const uuid = file => execFileSync("otool", ["-l", file], { encoding: "utf8" }).match(/uuid (\S+)/)[1];
  const before = uuid(original);
  const executable = await desktopLauncher(directory);
  const bundle = path.resolve(executable, "../../..");
  const info = key => execFileSync("plutil", ["-extract", key, "raw", "-o", "-", path.join(bundle, "Contents/Info.plist")], { encoding: "utf8" }).trim();
  assert.equal(info("CFBundleIdentifier"), "ai.loomx.yobo.dev");
  assert.equal(info("CFBundleDisplayName"), "Yobo Dev");
  assert.ok(info("NSLocalNetworkUsageDescription"));
  assert.equal(info("NSBonjourServices.0"), "_yobo._tcp");
  assert.equal(path.basename(executable), "Electron");
  assert.notEqual(uuid(executable), before);
  assert.equal(uuid(original), before);
  execFileSync("codesign", ["--verify", "--deep", "--strict", bundle]);
  const first = await fs.stat(executable);
  assert.equal(await desktopLauncher(directory), executable);
  assert.equal((await fs.stat(executable)).ino, first.ino);
});

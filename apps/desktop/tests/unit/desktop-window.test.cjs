const assert = require("node:assert/strict");
const { EventEmitter } = require("node:events");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const { PassThrough } = require("node:stream");
const test = require("node:test");
const vm = require("node:vm");

async function desktop(platform = "darwin", startup, notifications) {
  const app = new EventEmitter();
  const powerMonitor = new EventEmitter();
  const handlers = new Map();
  const sent = [];
  let tick;
  let ready, window, menu, quits = 0, stops = 0;
  const navigations = [];
  Object.assign(app, {
    getLocale: () => startup?.locale,
    setName() {}, getPath: () => path.join(os.tmpdir(), "yobo window test"),
    isPackaged: !!startup?.resourcesPath,
    requestSingleInstanceLock: () => true,
    whenReady: () => ({ then: (callback) => { ready = callback; } }),
    quit: () => { quits++; }, focus() {},
    exit: (code) => app.emit("exited", code),
  });
  class BrowserWindow extends EventEmitter {
    constructor(options) {
      super();
      window = this;
      this.options = options;
      this.visible = true;
      this.focused = true;
      this.webContents = {
        mainFrame: { url: "http://127.0.0.1:45731/" },
        setWindowOpenHandler() {}, on() {}, isDestroyed: () => false,
        send: (name) => sent.push(name),
        session: { setPermissionRequestHandler() {} },
      };
    }
    isDestroyed() { return false; }
    isVisible() { return this.visible; }
    isFocused() { return this.focused; }
    isMinimized() { return !!this.minimized; }
    restore() { this.minimized = false; }
    hide() { this.visible = false; this.focused = false; }
    show() { this.visible = true; }
    focus() { this.focused = true; }
    async loadURL(url) {
      navigations.push(url);
      this.webContents.mainFrame.url = url;
    }
    close() {
      let prevented = false;
      this.emit("close", { preventDefault() { prevented = true; } });
      if (!prevented) app.emit("window-all-closed");
      return prevented;
    }
  }
  const electron = {
    app, BrowserWindow, powerMonitor,
    autoUpdater: startup?.autoUpdater,
    Notification: notifications?.Notification,
    safeStorage: startup?.safeStorage,
    ipcMain: { handle: (name, handler) => handlers.set(name, handler) },
    nativeImage: { createFromPath: () => ({ isEmpty: () => true }) },
    Menu: { buildFromTemplate: (template) => template, setApplicationMenu: (value) => { menu = value; } },
    dialog: { showErrorBox: (_title, message) => assert.fail(message) },
  };
  const context = {
    require: (name) => {
      if (name === "electron") return electron;
      if (name === "../package.json") return startup?.manifest ?? {};
      if (startup?.updates && name === path.join(context.__dirname, "main/updates.cjs")) return startup.updates;
      if (name === path.join(context.__dirname, "background-host.cjs")) {
        return ({ supported }) => startup?.background ?? {
          supported, enabled: async () => false, reachable: async () => undefined,
        };
      }
      if (startup?.spawn && name === "node:child_process") return { spawn: startup.spawn };
      if (name === "node:fs" && (startup?.readFile || startup?.stat)) {
        return { ...fs, promises: { readFile: startup.readFile ?? fs.promises.readFile, stat: startup.stat ?? fs.promises.stat } };
      }
      if (name.startsWith(path.join(context.__dirname, "main") + path.sep)) {
        const module = { exports: {} };
        vm.runInNewContext(fs.readFileSync(name, "utf8"), { ...context, __dirname: path.dirname(name), module }, { filename: name });
        return module.exports;
      }
      return require(name);
    },
    process: { platform, env: startup?.env ?? {}, resourcesPath: startup?.resourcesPath },
    __dirname: path.resolve(__dirname, "../.."),
    setTimeout, clearTimeout, URL, AbortSignal, Buffer,
    setInterval: (callback) => { tick = callback; return { unref() {} }; },
    fetch: notifications?.fetch,
    stop: () => { stops++; },
  };
  vm.runInNewContext(fs.readFileSync(path.join(context.__dirname, "main.cjs"), "utf8") + `
    ${startup?.spawn || startup?.background ? "" : 'startService = async () => { service = {}; return { url: "http://127.0.0.1:45731", token: "fixture" }; };'}
    stopService = async () => stop();
  `, context);
  await ready();
  return {
    app, window, get menu() { return menu; }, sent, navigations, powerMonitor, tick: () => tick(), quits: () => quits, stops: () => stops,
    invoke: (name, ...args) => handlers.get(name)({ sender: window.webContents, senderFrame: window.webContents.mainFrame }, ...args),
  };
}

function serviceChild() {
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  child.credential = new Promise(resolve => child.stdin.once("data", resolve));
  queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45731","token":"fixture"}\n'));
  return child;
}

for (const platform of ["linux", "win32", "darwin"]) {
  test(`${platform} launches the local service from the repository and packaged resources`, async () => {
    const root = path.resolve(__dirname, "../../..");
    const profile = path.join(os.tmpdir(), "yobo window test");
    const executable = platform === "win32" ? "yobo-server.exe" : "yobo-server";
    for (const resourcesPath of [undefined, path.join(profile, "app resources")]) {
      const env = platform === "win32" ? { Path: "C:\\Program Files\\Node;D:\\Tools" } : { PATH: "/custom/bin" };
      const { window } = await desktop(platform, {
        resourcesPath, env, readFile: async () => { throw Error("No saved key"); },
        spawn(binary, args, options) {
          assert.equal(binary, path.join(resourcesPath ?? path.join(root, "../dist"), executable));
          assert.deepEqual([...args], ["--legacy-data-dir", profile, "--static", path.join(resourcesPath ?? root, "dist"), "--desktop-stdin"]);
          assert.equal(options.windowsHide, true);
          assert.equal(options.env.YOBO_SYSTEM_LANGUAGE, "en");
          if (platform === "win32") {
            assert.equal(options.env.Path, env.Path);
            assert.equal(Object.hasOwn(options.env, "PATH"), false);
          } else {
            const entries = options.env.PATH.split(path.delimiter);
            assert.equal(entries[0], env.PATH);
            assert.ok(entries.includes(path.join(profile, ".local/bin")));
            assert.equal(entries.includes("/opt/homebrew/bin"), platform === "darwin");
            assert.equal(entries.includes("/snap/bin"), platform === "linux");
          }
          return serviceChild();
        },
      });
      assert.ok(window);
    }
  });
}

test("the renderer cannot start independent agent login processes through IPC", async () => {
  const { invoke } = await desktop("win32");
  for (const route of ["login-codex", "login-qoder"]) {
    assert.throws(() => invoke(route), /is not a function/);
  }
});

test("Linux starts without unlocking the keyring when no credential exists", async () => {
  const child = serviceChild();
  let checks = 0;
  await desktop("linux", {
    safeStorage: {
      getSelectedStorageBackend() { checks++; return "gnome_libsecret"; },
      isEncryptionAvailable: () => true,
    },
    readFile: async () => { throw Error("No saved key"); },
    spawn: () => child,
  });
  assert.equal((await child.credential).toString(), '""\n');
  assert.equal(checks, 0);
});

test("Linux never restores or persists credentials without a secure OS backend", async () => {
  for (const backend of ["basic_text", "unknown", undefined, "locked"]) {
    const child = serviceChild();
    let decryptions = 0;
    const { invoke } = await desktop("linux", {
      safeStorage: {
        isEncryptionAvailable: () => backend !== "locked",
        getSelectedStorageBackend: backend && (() => backend === "locked" ? "gnome_libsecret" : backend),
        decryptStringAsync: async () => { decryptions++; return { result: "fixture" }; },
      },
      readFile: async () => Buffer.from("ciphertext"),
      spawn: () => child,
    });
    assert.equal((await child.credential).toString(), '""\n');
    assert.equal(decryptions, 0);
    await assert.rejects(invoke("save-key", "fixture"), /Secure storage is unavailable/);
  }
});

test("secure storage persists only ciphertext and restores through stdin on Linux and Windows", async (t) => {
  for (const platform of ["linux", "win32"]) {
    const directory = fs.mkdtempSync(path.join(os.tmpdir(), "yobo keys-"));
    t.after(() => fs.rmSync(directory, { recursive: true, force: true }));
    const env = { YOBO_DATA_DIR: directory };
    const safeStorage = {
      isEncryptionAvailable: () => true,
      getSelectedStorageBackend: () => platform === "linux" ? "gnome_libsecret" : assert.fail("Linux-only API"),
      encryptString: key => { assert.equal(key, "fixture-key"); return Buffer.from("ciphertext"); },
      decryptStringAsync: async bytes => { assert.equal(bytes.toString(), "ciphertext"); return { result: "fixture-key" }; },
    };
    const { invoke } = await desktop(platform, { env, safeStorage });
    await assert.rejects(invoke("save-key", "é".repeat(257)), /Invalid credential format/);
    await invoke("save-key", "fixture-key");
    assert.deepEqual(fs.readdirSync(directory), ["deepseek.enc"]);
    const file = path.join(directory, "deepseek.enc");
    assert.equal(fs.readFileSync(file, "utf8"), "ciphertext");
    if (process.platform !== "win32") assert.equal(fs.statSync(file).mode & 0o777, 0o600);
    const child = serviceChild();
    await desktop(platform, { env, safeStorage, spawn(binary, args, options) {
      assert.doesNotMatch(JSON.stringify([binary, args, options.env]), /fixture-key/);
      return child;
    } });
    assert.equal((await child.credential).toString(), '"fixture-key"\n');
  }
});

test("desktop opens while the saved DeepSeek credential is restored directly to the service", async () => {
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  const encrypted = Buffer.from("encrypted-fixture");
  let unlock;
  const key = new Promise((resolve) => { unlock = resolve; });
  const chunks = [];
  child.stdin.on("data", (chunk) => chunks.push(chunk));
  const delivered = new Promise((resolve) => child.stdin.once("data", resolve));
  const { window } = await desktop("darwin", {
    readFile: async (file) => {
      assert.equal(path.basename(file), "deepseek.enc");
      return encrypted;
    },
    safeStorage: { decryptStringAsync: (value) => { assert.equal(value, encrypted); return key; } },
    spawn: (_binary, args, { env, stdio }) => {
      assert.ok(args.includes("--desktop-stdin"));
      assert.equal(env.DEEPSEEK_API_KEY, undefined);
      assert.equal(stdio[0], "pipe");
      queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45731","token":"fixture"}\n'));
      return child;
    },
  });
  assert.ok(window);
  assert.equal(child.stdin.writableEnded, false);
  unlock({ result: "fixture-key" });
  await delivered;
  assert.equal(Buffer.concat(chunks).toString(), '"fixture-key"\n');
  assert.equal(child.stdin.writableEnded, false);
});

test("desktop reports the signal when the local service is killed during startup", async () => {
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  await assert.rejects(desktop("darwin", {
    spawn: () => {
      queueMicrotask(() => child.emit("exit", null, "SIGKILL"));
      return child;
    },
  }), /Local service failed to start \(SIGKILL\)/);
});

for (const platform of ["darwin", "win32", "linux"]) {
  test(`${platform} localizes every native menu role at launch and on workspace language changes`, async () => {
    const mac = platform === "darwin";
    const shell = await desktop(platform, { locale: "zh-Hans" });
    const groups = [
      ["Yobo", ["about", "About Yobo"], ["quit", mac ? "Quit Yobo" : "Quit"]],
      ["Edit", ["undo", "Undo"], ["redo", "Redo"], ["cut", "Cut"], ["copy", "Copy"], ["paste", "Paste"], ["selectAll", "Select All"]],
      ["Window", ["minimize", "Minimize"], ...(mac ? [["zoom", "Zoom"]] : []), ["close", mac ? "Close Window" : "Close"]],
    ];
    function check(locale) {
      const catalog = locale === "en" ? null : require(`../../../shared/locales/${locale}.json`);
      const text = key => catalog ? catalog[key] : key;
      assert.equal(shell.menu.length, groups.length);
      for (const [index, [title, ...actions]] of groups.entries()) {
        const group = shell.menu[index];
        assert.equal(group.label, text(title));
        const items = group.submenu.filter(item => item.type !== "separator");
        assert.equal(items.length, actions.length);
        for (const [i, [role, key]] of actions.entries()) {
          assert.equal(items[i].role, role);
          assert.ok(items[i].label, `Missing menu label for ${role}`);
          assert.equal(items[i].label, text(key));
        }
      }
    }
    check("zh-CN");
    for (const locale of ["en", "zh-TW", "zh-CN"]) {
      await shell.invoke("yobo-menu-locale", locale);
      check(locale);
    }
    const menu = shell.menu;
    assert.throws(() => shell.invoke("yobo-menu-locale", "../untrusted"), /Invalid/);
    shell.window.webContents.mainFrame.url = "https://example.org/";
    assert.throws(() => shell.invoke("yobo-menu-locale", "en"), /Untrusted page/);
    assert.equal(shell.menu, menu);
  });
}

test("Cmd+W closes the macOS interface while keeping the app and backend running", async () => {
  const { app, window, menu, quits, stops } = await desktop();
  assert.equal(window.options.titleBarStyle, "hiddenInset");
  assert.deepEqual({ ...window.options.trafficLightPosition }, { x: 19, y: 17 });
  const close = menu.flatMap((item) => item.submenu || []).find((item) => item.role === "close");
  assert.equal(close.accelerator, "CmdOrCtrl+W");
  for (const reopen of ["activate", "second-instance"]) {
    assert.equal(window.close(), true);
    assert.equal(window.visible, false);
    assert.equal(quits(), 0);
    assert.equal(stops(), 0);
    app.emit(reopen);
    assert.equal(window.visible, true);
    assert.equal(window.focused, true);
  }
});

test("system resume reaches a hidden workspace and skips destroyed web contents", async () => {
  const { powerMonitor, window, sent } = await desktop();
  window.close();
  powerMonitor.emit("resume");
  assert.deepEqual(sent, ["system-resume"]);
  assert.equal(window.visible, false);
  window.webContents.isDestroyed = () => true;
  powerMonitor.emit("resume");
  assert.deepEqual(sent, ["system-resume"]);
});

test("an open desktop rejoins the relaunched background host exactly once", async () => {
  const first = { url: "http://127.0.0.1:45601", token: "first", pid: 300 };
  const second = { url: "http://127.0.0.1:45602", token: "second", pid: 301 };
  let current = first;
  let probes = 0;
  const { app, invoke, navigations, powerMonitor, tick } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => true,
      load: async () => first,
      reachable: async (known) => {
        probes++;
        return current?.pid !== known?.pid ? current : undefined;
      },
    },
  });
  const flush = () => new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(navigations, [first.url + "/#token=first"]);
  current = undefined;
  tick();
  await flush();
  assert.equal(navigations.length, 1);
  current = second;
  powerMonitor.emit("resume");
  app.emit("activate");
  tick();
  await flush();
  assert.deepEqual(navigations, [first.url + "/#token=first", second.url + "/#token=second"]);
  assert.equal(probes, 2);
  assert.equal((await invoke("yobo-background-status")).enabled, true);
  tick();
  await flush();
  assert.equal(navigations.length, 2);
});

test("duplicate background switches share the existing host handover boundary", async () => {
  let enabled = true;
  let stopCount = 0;
  let readCount = 0;
  let releasePreparation;
  const preparing = new Promise((resolve) => { releasePreparation = resolve; });
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  const { invoke, navigations, tick } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => enabled,
      load: async () => ({ url: "http://127.0.0.1:45601", token: "first", pid: 300 }),
      reachable: async () => { readCount++; },
      stop: async () => { enabled = false; stopCount++; },
    },
    spawn: () => {
      queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45603","token":"desktop"}\n'));
      return child;
    },
  }, {
    fetch: (url) => {
      assert.equal(url, "http://127.0.0.1:45601/v1/device-sync/handover");
      readCount++;
      return preparing.then(() => Response.json({ ok: true }));
    },
  });
  const first = invoke("yobo-background-switch", false);
  const duplicate = invoke("yobo-background-switch", false);
  tick();
  await new Promise((resolve) => setImmediate(resolve));
  const readsBeforeRelease = readCount;
  releasePreparation();
  await Promise.all([first, duplicate]);
  assert.equal(readsBeforeRelease, 1);
  assert.equal(stopCount, 1);
  assert.deepEqual(navigations, ["http://127.0.0.1:45601/#token=first", "http://127.0.0.1:45603/#token=desktop"]);
});

test("a slow background check does not discard an explicit host switch", async () => {
  const first = { url: "http://127.0.0.1:45601", token: "first", pid: 300 };
  const restarted = { url: "http://127.0.0.1:45602", token: "second", pid: 301 };
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  let enabled = true;
  let releaseProbe;
  const probe = new Promise((resolve) => { releaseProbe = resolve; });
  const { invoke, navigations, tick } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => enabled,
      load: async () => first,
      reachable: () => probe,
      stop: async () => { enabled = false; },
    },
    spawn: () => {
      queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45603","token":"desktop"}\n'));
      return child;
    },
  }, {
    fetch: async (url) => {
      assert.equal(url, first.url + "/v1/device-sync/handover");
      return Response.json({ ok: true });
    },
  });
  tick();
  try {
    await invoke("yobo-background-switch", false);
    assert.equal(enabled, false);
  } finally {
    releaseProbe(restarted);
  }
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(navigations, [first.url + "/#token=first", "http://127.0.0.1:45603/#token=desktop"]);
});

test("a lost handover response releases the original host for writes", async () => {
  const first = { url: "http://127.0.0.1:45601", token: "first", pid: 300 };
  const handovers = [];
  const { invoke, navigations } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => true,
      load: async () => first,
      stop: async () => assert.fail("the original host must remain running"),
    },
  }, {
    fetch: async (url, options) => {
      assert.equal(url, first.url + "/v1/device-sync/handover");
      assert.equal(options.headers.Authorization, "Bearer first");
      const body = JSON.parse(options.body);
      handovers.push(body.cancel ?? false);
      if (!body.cancel) throw Error("response lost");
      return Response.json({ ok: true });
    },
  });
  await assert.rejects(invoke("yobo-background-switch", false), /response lost/);
  assert.deepEqual(handovers, [false, true]);
  assert.deepEqual(navigations, [first.url + "/#token=first"]);
});

test("a busy host explains why the switch must wait", async () => {
  const first = { url: "http://127.0.0.1:45601", token: "first", pid: 300 };
  const reason = "Finish active work before switching host services.";
  const { invoke, navigations } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => true,
      load: async () => first,
      stop: async () => assert.fail("the busy host must remain running"),
    },
  }, {
    fetch: async (_url, options) => JSON.parse(options.body).cancel
      ? Response.json({ ok: true }) : Response.json({ error: reason }, { status: 409 }),
  });
  await assert.rejects(invoke("yobo-background-switch", false), { message: reason });
  assert.deepEqual(navigations, [first.url + "/#token=first"]);
});

test("only official macOS updates can restart through the close-to-hide handler", async context => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), "yobo-update-quit-"));
  context.after(() => fs.rmSync(directory, { force: true, recursive: true }));
  let attempts = 0, installs = 0;
  const startup = {
    resourcesPath: directory,
    env: { YOBO_DATA_DIR: directory },
    manifest: { yoboUpdates: "example/yobo" },
    updates: ({ restart }) => ({ finish: restart }),
    autoUpdater: { quitAndInstall() { installs++; assert.equal(window.close(), false); } },
  };
  const { window, invoke, quits } = await desktop("darwin", startup, {
    fetch: async url => {
      assert.ok(url.endsWith("/v1/device-sync/handover"));
      if (++attempts === 1) return Response.json({ error: "Finish active work before switching host services." }, { status: 409 });
      return Response.json({ ok: true });
    },
  });
  assert.ok(window.options.webPreferences.additionalArguments.includes("--yobo-updates"));
  const session = { botId: "bot", address: "host/conversation", draft: "" };
  assert.equal(await invoke("yobo-update-finish", "0.10.0", session), false);
  assert.equal(installs, 0);
  assert.equal(window.close(), true);
  assert.equal(await invoke("yobo-update-finish", "0.10.0", session), true);
  assert.equal(installs, 1);
  assert.equal(quits(), 0);
  for (const platform of ["linux", "win32", "darwin"]) {
    const preview = await desktop(platform, platform === "darwin" ? { ...startup, manifest: {} } : startup);
    assert.equal(preview.window.options.webPreferences.additionalArguments.length, 0);
    assert.equal(await preview.invoke("yobo-update-finish", "0.10.0", session), undefined);
  }
});

test("explicit quit closes the desktop while the background host stays online", async () => {
  const { app, window, stops } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => true,
      load: async () => ({ url: "http://127.0.0.1:45601", token: "first", pid: 300 }),
      stop: async () => assert.fail("quitting the desktop must leave the background host running"),
    },
  });
  assert.equal(window.close(), true);
  app.emit("before-quit", { preventDefault() { assert.fail("the desktop can quit immediately"); } });
  assert.equal(window.close(), false);
  assert.equal(stops(), 0);
});

test("explicit quit still stops the backend and allows the hidden window to close", async () => {
  const { app, window, stops } = await desktop();
  window.close();
  const exited = new Promise((resolve) => app.once("exited", resolve));
  let prevented = false;
  app.emit("before-quit", { preventDefault() { prevented = true; } });
  assert.equal(prevented, true);
  assert.equal(await exited, 0);
  assert.equal(stops(), 1);
  assert.equal(window.close(), false);
});

test("Linux and Windows use native window controls, restore on relaunch and quit on close", async () => {
  for (const platform of ["linux", "win32"]) {
    const { app, window, quits, invoke } = await desktop(platform);
    assert.equal(window.options.titleBarStyle, undefined);
    assert.equal(window.options.trafficLightPosition, undefined);
    assert.equal(window.options.autoHideMenuBar, true);
    assert.equal(window.options.webPreferences.sandbox, true);
    assert.equal(window.options.webPreferences.contextIsolation, true);
    assert.equal(window.options.webPreferences.nodeIntegration, false);
    assert.equal(await invoke("mac-app-access"), null);
    assert.equal((await invoke("yobo-background-status")).supported, false);
    window.minimized = true;
    app.emit("second-instance");
    assert.equal(window.isMinimized(), false);
    assert.equal(window.close(), false);
    assert.equal(quits(), 1);
  }
});

test("desktop keeps one native submission per claim and opens the original message only on click", async () => {
  const botId = "a".repeat(32);
  const messageId = "b".repeat(32);
  const commands = [];
  const notices = [];
  let next, nativeResult = "show", focusDuringClaim = false;
  let host;
  class Notification extends EventEmitter {
    constructor(options) {
      super();
      this.options = options;
    }
    static isSupported() { return true; }
    show() {
      notices.push(this);
      this.emit(nativeResult);
    }
  }
  host = await desktop("darwin", undefined, {
    Notification,
    fetch: async (url, options) => {
      assert.equal(url, "http://127.0.0.1:45731/v1/assistant");
      assert.equal(options.headers.Authorization, "Bearer fixture");
      const command = JSON.parse(options.body);
      commands.push(command);
      if (command.action !== "claim_system" || !next) return Response.json({});
      const reminderId = next;
      next = undefined;
      if (focusDuringClaim) host.window.focus();
      return Response.json({ claimed: true, reminderId, botId, messageId });
    },
  });
  const tick = async () => {
    host.tick();
    await new Promise((resolve) => setImmediate(resolve));
  };
  next = "timely";
  await tick();
  assert.deepEqual(commands, []);
  host.window.focused = false;
  await tick();
  assert.equal(host.window.focused, false);
  assert.equal(notices.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(notices[0].options)), {
    id: botId + ":" + messageId,
    groupId: "yobo-assistant",
    title: "Yobo",
    body: "You have a time-sensitive reminder.",
  });
  assert.deepEqual(commands.at(-1), { action: "system_result", reminderId: "timely", outcome: "requested" });
  await tick();
  assert.equal(notices.length, 1);
  assert.equal(host.sent.length, 0);
  notices[0].emit("click");
  assert.equal(host.window.focused, true);
  assert.equal(host.sent[0], "assistant-notification-click");
  assert.equal(JSON.stringify(host.invoke("take-assistant-notification-click")), JSON.stringify({ botId, messageId }));
  assert.equal(host.invoke("take-assistant-notification-click"), undefined);

  host.window.close();
  assert.equal(host.window.visible, false);
  next = "denied";
  nativeResult = "failed";
  await tick();
  assert.deepEqual(commands.at(-1), { action: "system_result", reminderId: "denied", outcome: "failed" });
  assert.equal(host.sent.length, 1);

  next = "returned";
  host.window.show();
  host.window.focused = false;
  focusDuringClaim = true;
  await tick();
  assert.deepEqual(commands.at(-1), { action: "system_result", reminderId: "returned", outcome: "skipped" });
  assert.equal(notices.length, 2);
});

test("macOS reattaches clicks to delivered notifications from the same assistant after restart", async () => {
  const botId = "a".repeat(32);
  const messageId = "b".repeat(32);
  const notification = Object.assign(new EventEmitter(), { id: botId + ":" + messageId, groupId: "yobo-assistant" });
  const other = Object.assign(new EventEmitter(), { id: "c".repeat(32) + ":" + messageId, groupId: "yobo-assistant" });
  const host = await desktop("darwin", undefined, {
    Notification: { getHistory: async () => [notification, other] },
    fetch: async (_url, options) => {
      assert.equal(options.method, "GET");
      return Response.json({ settings: { botId, enabled: true, systemNotifications: true } });
    },
  });
  await new Promise((resolve) => setImmediate(resolve));
  host.window.hide();
  other.emit("click");
  assert.equal(host.window.visible, false);
  assert.deepEqual(host.sent, []);
  notification.emit("click");
  assert.equal(host.window.visible, true);
  assert.deepEqual(host.sent, ["assistant-notification-click"]);
  assert.equal(JSON.stringify(host.invoke("take-assistant-notification-click")), JSON.stringify({ botId, messageId }));
});

test("clearing LAN notifications closes only that environment and drops its queued and late clicks", async () => {
  const notices = [];
  const removed = [];
  const office = "a".repeat(32);
  const studio = "b".repeat(32);
  const address = (environment, item) => ({ environment, conversation: "c".repeat(32), item: item.repeat(32) });
  const history = ["yobo-lan:" + office, "yobo-lan:" + studio, "yobo-assistant", "yobo-lan"]
    .map((groupId, i) => ({ groupId, id: i === 3 ? `${office}:legacy` : String(i), close() { removed.push(this.id); } }));
  class Notification extends EventEmitter {
    static isSupported() { return true; }
    static async getHistory() { return history; }
    constructor(options) { super(); this.options = options; notices.push(this); }
    show() {}
    close() { this.closed = true; }
  }
  const host = await desktop("darwin", undefined, { Notification });
  host.window.hide();
  const shown = host.invoke("show-device-notification", address(office, "d"));
  const pending = host.invoke("show-device-notification", address(office, "e"));
  const other = host.invoke("show-device-notification", address(studio, "f"));
  notices[0].emit("show");
  notices[2].emit("show");
  assert.equal(await shown, true);
  assert.equal(await other, true);
  notices[0].emit("click");
  assert.deepEqual(host.sent, ["device-notification-click"]);
  await host.invoke("clear-device-notifications", office);
  assert.equal(await pending, false);
  assert.equal(notices[0].closed, true);
  assert.equal(notices[2].closed, undefined);
  assert.deepEqual(removed, ["0", `${office}:legacy`]);
  assert.equal(host.invoke("take-device-notification-click"), undefined);

  host.window.hide();
  const newNotice = host.invoke("show-device-notification", address(office, "e"));
  notices[3].emit("show");
  assert.equal(await newNotice, true);
  assert.notEqual(notices[1].options.id, notices[3].options.id);
  notices[1].emit("show");
  notices[1].emit("click");
  assert.equal(notices[1].closed, true);
  assert.equal(notices[3].closed, undefined);
  assert.equal(host.window.isVisible(), false);
  assert.deepEqual(host.sent, ["device-notification-click"]);
  assert.equal(host.invoke("take-device-notification-click"), undefined);
  notices[2].emit("click");
  assert.deepEqual(JSON.parse(JSON.stringify(host.invoke("take-device-notification-click"))), address(studio, "f"));
  assert.equal(host.invoke("take-device-notification-click"), undefined);
});

test("background check failure releases the original host before changing services", async () => {
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  const events = [];
  const reportPlan = { environmentId: "host", harnesses: [], directories: [] };
  const { invoke, navigations, stops } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => false,
      configure: async () => assert.fail("the persistent LaunchAgent must remain unconfigured"),
      stop: async () => assert.fail("the persistent LaunchAgent must remain untouched"),
      check: async (_binary, _args, _environment, plan) => {
        assert.deepEqual(plan, reportPlan);
        events.push("checked");
        throw Error("launchd unavailable");
      },
    },
    spawn: () => {
      queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45603","token":"desktop"}\n'));
      return child;
    },
  }, {
    fetch: async (url, options) => {
      assert.equal(url, "http://127.0.0.1:45603/v1/device-sync/handover");
      const body = JSON.parse(options.body);
      if (body.cancel) {
        events.push("cancelled");
        return Response.json({ ok: true });
      }
      assert.deepEqual(body, { checkBackground: true });
      events.push("prepared");
      return Response.json({ ok: true, backgroundPlan: reportPlan });
    },
  });
  await assert.rejects(invoke("yobo-background-switch", true), /Could not check Harness availability in the background/);
  assert.deepEqual(events, ["prepared", "checked", "cancelled"]);
  assert.equal(stops(), 0);
  assert.deepEqual(navigations, ["http://127.0.0.1:45603/#token=desktop"]);
});

test("quitting during the background check waits for the switch before closing the desktop", async () => {
  const child = Object.assign(new EventEmitter(), { stdin: new PassThrough(), stdout: new PassThrough(), stderr: new PassThrough() });
  let enable = false;
  let release;
  let signalCheck;
  const checking = new Promise((resolve) => { signalCheck = resolve; });
  const pendingCheck = new Promise((resolve) => { release = resolve; });
  const next = { url: "http://127.0.0.1:45602", token: "background", pid: 301 };
  const { app, invoke, navigations, stops } = await desktop("darwin", {
    background: {
      supported: true,
      enabled: async () => enable,
      configure: async () => { enable = true; },
      check: () => { signalCheck(); return pendingCheck; },
      stop: async () => assert.fail("quitting the desktop must leave the background host running"),
      load: async () => next,
    },
    spawn: () => {
      queueMicrotask(() => child.stdout.write('{"url":"http://127.0.0.1:45603","token":"desktop"}\n'));
      return child;
    },
  }, { fetch: async () => Response.json({ ok: true, backgroundPlan: { environmentId: "host" } }) });
  const switching = invoke("yobo-background-switch", true);
  const exited = new Promise((resolve) => app.once("exited", resolve));
  await checking;
  let prevented = 0;
  const quit = { preventDefault() { prevented++; } };
  app.emit("before-quit", quit);
  app.emit("before-quit", quit);
  assert.equal(prevented, 2);
  assert.equal(stops(), 0);
  release();
  await switching;
  assert.equal(await exited, 0);
  assert.equal(stops(), 1);
  assert.equal(enable, true);
  assert.equal(navigations.at(-1), next.url + "/#token=background");
});

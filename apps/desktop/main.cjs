const {
  app,
  BrowserWindow,
  ipcMain,
  dialog,
  shell,
  safeStorage,
  Menu,
  nativeImage,
  Notification,
  powerMonitor,
  clipboard,
  systemPreferences,
} = require("electron");
const { spawn } = require("node:child_process");
const { randomUUID } = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");
const { translateError } = require(path.join(__dirname, "../shared/errors.cjs"));
function nativeLocale() {
  const language = app.getLocale?.() || "en";
  const locale = !language.toLowerCase().startsWith("zh") ? "en" : /hant|tw|hk|mo/i.test(language) ? "zh-TW" : "zh-CN";
  return locale;
}
function nativeError(message) { return translateError(message, nativeLocale()); }
function nativeText(message) {
  const locale = nativeLocale();
  return locale === "en" ? message : require(path.join(__dirname, `../shared/locales/${locale}.json`))[message] || message;
}
let service,
  window,
  session,
  quitting = false;
const dev = process.env.YOBO_DEV === "1";
app.setName("Yobo");
const root = path.resolve(__dirname, "..");
const profileDir = app.getPath("userData");
const credentialDir = process.env.YOBO_DATA_DIR || profileDir;
const background = require(path.join(__dirname, "background-host.cjs"))({
  home: app.getPath("home"), profile: profileDir, supported: process.platform === "darwin" && !dev, packaged: app.isPackaged,
});
let hostTransition;
let hostSwitch;
let updates;
let restartingForUpdate = false;
let backgroundProbe = false;
let { startService, stopService, serviceFiles, childEnvironment, request } = require(path.join(__dirname, "main/service.cjs"))({
  app, background, dev, dialog, nativeError, nativeLocale, profileDir, root, savedKey,
  getSession: () => session, onStart: child => { service = child; }, getChild: () => service,
  expectedExit: () => quitting || hostTransition === "switch",
});
ipcMain.handle("yobo-background-status", async (event) => {
  validate(event);
  const enabled = await background.enabled();
  return { supported: background.supported, enabled, check: enabled ? await background.lastCheck?.() : undefined };
});
ipcMain.handle("yobo-background-switch", async (event, enabled) => {
  validate(event);
  if (!background.supported || typeof enabled !== "boolean" || hostTransition || quitting) return;
  hostTransition = "switch";
  await statistics.pause();
  hostSwitch = switchBackgroundHost(enabled);
  try {
    await hostSwitch;
  } finally {
    hostSwitch = undefined;
    hostTransition = undefined;
    if (!quitting) void statistics.resume();
  }
});
function backgroundEnvironment() {
  return {
    PATH: childEnvironment().PATH, YOBO_SYSTEM_LANGUAGE: nativeLocale(), YOBO_DATA_DIR: process.env.YOBO_DATA_DIR,
    YOBO_SYNC_LISTEN: process.env.YOBO_SYNC_LISTEN, YOBO_SYNC_CERT: process.env.YOBO_SYNC_CERT,
    YOBO_SYNC_KEY: process.env.YOBO_SYNC_KEY, YOBO_SYNC_URL: process.env.YOBO_SYNC_URL,
  };
}
async function switchBackgroundHost(enabled) {
  if (enabled === await background.enabled()) return;
  const { binary, args } = serviceFiles();
  const environment = backgroundEnvironment();
  try {
    const prepared = await request("/device-sync/handover", enabled ? { checkBackground: true } : {});
    if (enabled) {
      try {
        if (!prepared.backgroundPlan?.environmentId) throw Error("Missing background host check plan");
        await background.check(binary, args, environment, prepared.backgroundPlan);
      } catch {
        throw Error(nativeText("Could not check Harness availability in the background."));
      }
    }
  } catch (error) {
    await request("/device-sync/handover", { cancel: true }).catch(() => {});
    throw error;
  }
  try {
    if (enabled) {
      await background.configure(binary, args, environment);
      await stopService();
      service = undefined;
    } else {
      await background.stop();
    }
    session = await startService();
    await loadWorkspace();
    await statistics.resume();
    statistics.note("host", "switched");
    statistics.note("settings", "background_changed");
  } catch (error) {
    if (enabled) await background.stop().catch(() => {});
    try {
      await request("/device-sync/handover", { cancel: true });
    } catch {
      session = await startService();
      await loadWorkspace();
    }
    throw error;
  }
}
async function reconnectBackgroundHost() {
  if (!background.supported || service || quitting || hostTransition || backgroundProbe || !window || window.isDestroyed()) return;
  backgroundProbe = true;
  const previous = session;
  try {
    const next = await background.reachable(previous);
    if (!next || quitting || hostTransition || service || session !== previous || window.isDestroyed()) return;
    hostTransition = "reconnect";
    await statistics.pause();
    session = next;
    try {
      await loadWorkspace();
      await statistics.resume();
      statistics.note("host", "reconnected");
    } catch {
      session = previous;
      void statistics.resume();
    } finally {
      hostTransition = undefined;
    }
  } finally {
    backgroundProbe = false;
  }
}
function loadWorkspace() {
  const origin = dev ? "http://127.0.0.1:5173" : session.url;
  return window.loadURL(origin + "/#token=" + session.token);
}
function validate(event) {
  if (event.sender !== window?.webContents) throw Error("Untrusted caller.");
  const url = new URL(event.senderFrame.url);
  if (url.origin !== (dev ? "http://127.0.0.1:5173" : session.url))
    throw Error("Untrusted page.");
}
const statistics = require(path.join(__dirname, "main/telemetry.cjs")).install({
  app, ipcMain, validate, session: () => session, host: () => service ? "child" : "background",
  locale: nativeLocale, stable: !dev && app.isPackaged && require(path.join(__dirname, "../package.json")).yoboStatistics === "stable",
});
ipcMain.handle("yobo-update-status", event => {
  validate(event);
  return updates?.status();
});
ipcMain.handle("yobo-update-download", (event, version) => {
  validate(event);
  if (!quitting) void updates?.download(version);
});
ipcMain.handle("yobo-update-finish", (event, version, context) => {
  validate(event);
  if (!quitting) return updates?.finish(version, context);
});
ipcMain.handle("yobo-update-resume", event => {
  validate(event);
  if (updates) return require(path.join(__dirname, "main/update-session.cjs")).resume(app, safeStorage, credentialDir);
});
async function restartForUpdate(version, context) {
  if (hostTransition || quitting) return false;
  hostTransition = "update";
  try {
    if (service) await request("/device-sync/handover", {});
    if (quitting) return false;
    require(path.join(__dirname, "main/update-session.cjs")).save(safeStorage, credentialDir, version, context);
    restartingForUpdate = true;
    require("electron").autoUpdater.quitAndInstall();
    return true;
  } catch (error) {
    restartingForUpdate = false;
    if (error.code === "HOST_BUSY") return false;
    if (service) await request("/device-sync/handover", { cancel: true }).catch(() => {});
    throw error;
  } finally {
    if (!restartingForUpdate) hostTransition = undefined;
  }
}
const { restoreAssistantNotifications, deliverAssistantNotification } = require(path.join(__dirname, "main/notifications.cjs"))({
  note: statistics.note,
  app, ipcMain, Notification, nativeText, request, validate, getWindow: () => window, isQuitting: () => quitting,
});
ipcMain.handle("choose-directory", async (event) => {
  validate(event);
  const result = await dialog.showOpenDialog(window, {
    properties: ["openDirectory", "createDirectory"],
  });
  return result.canceled ? null : result.filePaths[0];
});
ipcMain.handle("copy-text", (event, text) => {
  validate(event);
  if (typeof text !== "string" || text.length > 2 * 1024 * 1024)
    throw Error("Clipboard content is invalid or too large.");
  clipboard.writeText(text);
});
ipcMain.handle("open-file", async (event, id) => {
  validate(event);
  if (!/^[a-f0-9]{32}$/.test(id)) throw Error("Invalid file.");
  const file = await request("/files/" + id + "/location");
  const result = await shell.openPath(file.path);
  if (result) throw Error(result);
});
function secureStorageAvailable() {
  if (process.platform === "linux" &&
      !["gnome_libsecret", "kwallet", "kwallet5", "kwallet6"].includes(safeStorage.getSelectedStorageBackend?.())) return false;
  return safeStorage.isEncryptionAvailable();
}
ipcMain.handle("save-key", async (event, key) => {
  validate(event);
  if (typeof key !== "string" || Buffer.byteLength(key) > 512) throw Error("Invalid credential format.");
  if (!secureStorageAvailable())
    throw Error("Secure storage is unavailable. Credentials will only last for this session.");
  const encrypted = safeStorage.encryptString(key);
  fs.mkdirSync(credentialDir, { recursive: true, mode: 0o700 });
  const dest = path.join(credentialDir, "deepseek.enc");
  const temp = `${dest}.${randomUUID()}.tmp`;
  try {
    fs.writeFileSync(temp, encrypted, { flag: "wx", mode: 0o600 });
    fs.renameSync(temp, dest);
  } finally {
    fs.rmSync(temp, { force: true });
  }
});
async function savedKey() {
  const dest = path.join(credentialDir, "deepseek.enc");
  try {
    const encrypted = await fs.promises.readFile(dest);
    if (process.platform === "linux" && !secureStorageAvailable()) return "";
    const { result } = await safeStorage.decryptStringAsync(encrypted);
    return result;
  } catch {
    return "";
  }
}
ipcMain.handle("loomx-sign-in", async (event, action) => {
  validate(event);
  if (action === "start") {
    const response = await fetch(session.url + "/v1/account/login", {
      method: "POST", headers: { Authorization: "Bearer " + session.token },
    });
    if (!response.ok) return { error: (await response.json().catch(() => null))?.error || "Could not start LoomX sign-in." };
  } else if (action !== "reopen" && action !== "copy") {
    throw Error("Invalid sign-in action.");
  }
  const result = await request("/account/authorization");
  const url = new URL(result.authorizationUrl);
  if (url.origin !== "https://accounts.loomx.ai" || url.pathname !== "/auth" || url.username || url.password)
    return { error: "Invalid sign-in destination." };
  if (action === "copy") clipboard.writeText(url.href);
  else {
    try {
      await shell.openExternal(url.href);
    } catch {
      return { error: "Could not open your browser. Reopen or copy the sign-in link." };
    }
  }
  return {};
});
ipcMain.handle("loomx-sign-in-return", async (event) => {
  validate(event);
  if (!(await request("/account")).userId || window?.isDestroyed()) return;
  if (process.platform === "darwin") app.focus({ steal: true });
  if (window.isMinimized()) window.restore();
  window.show();
  window.focus();
});
ipcMain.handle("connector-authorize", async (event, id) => {
  validate(event);
  if (typeof id !== "string" || !/^[a-f0-9]{32}$/.test(id)) throw Error("Invalid connection attempt.");
  const result = await request(`/connector-links/${id}/authorization`);
  const url = new URL(result.authorizationUrl);
  if (url.protocol !== "https:" || url.username || url.password || url.port || url.hash ||
      !/^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$/i.test(url.hostname) || /\.(?:localhost|local)$/i.test(url.hostname))
    throw Error("Invalid authorization destination.");
  await shell.openExternal(url.href);
});
const macPrivacy = {
  screen: "Privacy_ScreenCapture",
  accessibility: "Privacy_Accessibility",
};
ipcMain.handle("mac-app-access", (event) => {
  validate(event);
  if (process.platform !== "darwin") return null;
  return {
    screen: systemPreferences.getMediaAccessStatus("screen"),
    accessibility: systemPreferences.isTrustedAccessibilityClient(false) ? "granted" : "not-determined",
  };
});
ipcMain.handle("mac-app-settings", (event, permission) => {
  validate(event);
  if (process.platform !== "darwin" || !Object.hasOwn(macPrivacy, permission)) throw Error("This setting is not available.");
  return shell.openExternal("x-apple.systempreferences:com.apple.preference.security?" + macPrivacy[permission]);
});
async function windowsLoginNode(script, env) {
  const file = path.win32.normalize(script);
  const modules = file.toLowerCase().lastIndexOf("\\node_modules\\");
  const directories = [path.win32.dirname(file)];
  if (modules >= 0) directories.unshift(file.slice(0, modules + 1));
  for (const directory of directories) {
    const node = path.win32.join(directory, "node.exe");
    const info = await fs.promises.stat(node).catch(() => undefined);
    if (info?.isFile()) return node;
  }
  const programFiles = process.env.ProgramFiles;
  if (programFiles && path.win32.isAbsolute(programFiles)) {
    const key = Object.keys(env).find(key => key.toLowerCase() === "path") || "Path";
    env[key] = [env[key], path.win32.join(programFiles, "nodejs")].filter(Boolean).join(path.win32.delimiter);
  }
  return "node.exe";
}
async function loginAgent(event, engine, name) {
  validate(event);
  const state = await request("/state");
  const runtime = state.runtimes.find((r) => r.engine === engine);
  if (!runtime?.path) return { error: `Set up the ${name} runtime first.` };
  const windows = process.platform === "win32";
  const script = windows && path.win32.isAbsolute(runtime.path) && /\.[cm]?js$/i.test(runtime.path);
  if (windows && !script && !/\.exe$/i.test(runtime.path))
    return { error: `Set up the ${name} runtime first.` };
  const env = childEnvironment();
  const command = script ? await windowsLoginNode(runtime.path, env) : runtime.path;
  statistics.note("login_started", engine);
  return new Promise((resolve) => {
    const child = spawn(command, script ? [runtime.path, "login"] : ["login"], {
      env,
      shell: false,
      windowsHide: true,
      stdio: "ignore",
    });
    const timeout = setTimeout(() => {
      child.kill();
      resolve({ error: "Sign-in timed out. Please try again." });
    }, 180000);
    child.once("error", (error) => {
      clearTimeout(timeout);
      resolve({ error: error.message });
    });
    child.once("exit", (code) => {
      clearTimeout(timeout);
      resolve(code === 0 ? {} : { error: `${name} sign-in did not complete. Please try again.` });
    });
  }).then(result => {
    statistics.note(result.error ? "login_failed" : "login_ok", engine);
    return result;
  });
}
ipcMain.handle("login-codex", (event) => loginAgent(event, "codex", "Codex"));
ipcMain.handle("login-qoder", (event) => loginAgent(event, "qoder", "Qoder"));
if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  const showWorkspace = () => {
    if (quitting || !window || window.isDestroyed()) return;
    if (window.isMinimized()) window.restore();
    window.show();
    window.focus();
    void reconnectBackgroundHost();
  };
  app.on("second-instance", showWorkspace);
  app.on("activate", showWorkspace);
  app.whenReady().then(async () => {
    powerMonitor.on("suspend", statistics.pause);
    powerMonitor.on("resume", () => {
      void statistics.resume();
      if (!quitting && window && !window.isDestroyed() && !window.webContents.isDestroyed()) {
        window.webContents.send("system-resume");
        void reconnectBackgroundHost();
      }
    });
    try {
      const iconPath = app.isPackaged
        ? path.join(process.resourcesPath, "yobo-app-icon.png")
        : path.join(root, "../assets/brand/yobo-app-icon.png");
      const icon = nativeImage.createFromPath(iconPath);
      if (app.dock && !icon.isEmpty()) app.dock.setIcon(icon);
      session = await startService();
      if (app.isPackaged && !service) {
        const { binary, args } = serviceFiles();
        const digest = require("node:crypto").createHash("sha256").update(await fs.promises.readFile(binary)).digest("hex");
        session = await require(path.join(__dirname, "main/updates.cjs")).refreshHost({
          session, digest, request, background, binary, args, environment: backgroundEnvironment(),
          onBusy: () => dialog.showMessageBox({
            type: "info", message: nativeText("Yobo is still using the previous background host. Finish active work and reopen Yobo to complete the update."),
          }),
        });
      }
      const repository = !dev && app.isPackaged && process.platform === "darwin" && require("../package.json").yoboUpdates;
      window = require(path.join(__dirname, "main/window.cjs"))({
        BrowserWindow, Menu, shell, icon, dev, nativeText, getSession: () => session, isQuitting: () => quitting || restartingForUpdate,
        updatesEnabled: !!repository,
      });
      if (repository) {
        updates = require(path.join(__dirname, "main/updates.cjs"))({
          app, updater: require("electron").autoUpdater, repository,
          note: statistics.note, restart: restartForUpdate,
          notify: state => {
            if (restartingForUpdate && state?.phase === "failed") {
              restartingForUpdate = false;
              hostTransition = undefined;
              if (window.isDestroyed()) app.quit();
              else if (service) void request("/device-sync/handover", { cancel: true }).catch(() => {});
            }
            if (!quitting && !window.isDestroyed() && !window.webContents.isDestroyed())
              window.webContents.send("yobo-update-changed", state);
          },
        });
      }
      await loadWorkspace();
      void restoreAssistantNotifications().catch(() => {});
      setInterval(async () => {
        await reconnectBackgroundHost();
        void deliverAssistantNotification();
      }, 5000).unref();
    } catch (e) {
      dialog.showErrorBox(nativeError("Could not start Yobo"), nativeError(e.message));
      app.quit();
    }
  });
}
app.on("window-all-closed", () => { if (!restartingForUpdate) app.quit(); });
app.on("before-quit", (event) => {
  if (hostSwitch) event.preventDefault();
  if (quitting) return;
  quitting = true;
  const release = statistics.pause();
  if (hostSwitch) {
    hostSwitch.catch(() => {}).then(() => service && stopService()).finally(() => app.exit(0));
    return;
  }
  if (!service) {
    if (release) {
      event.preventDefault();
      Promise.race([release, new Promise(resolve => setTimeout(resolve, 200))]).finally(() => app.exit(0));
    }
    return;
  }
  event.preventDefault();
  stopService().finally(() => app.exit(0));
});

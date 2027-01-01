const assert = require("node:assert/strict");
const { spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const electron = require("electron");

if (!process.versions.electron) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), "Yobo smoke "));
  const profile = path.join(home, "profile");
  const data = path.join(home, "data");
  const ready = path.join(home, "workspace-ready");
  const env = { ...process.env, HOME: home, USERPROFILE: home, YOBO_DATA_DIR: data };
  for (const key of Object.keys(env)) {
    if ((key.startsWith("YOBO_") && key !== "YOBO_DATA_DIR") ||
        ["ELECTRON_RUN_AS_NODE", "DEEPSEEK_API_KEY"].includes(key)) delete env[key];
  }
  try {
    for (const phase of ["start", "reopen"]) {
      const child = spawnSync(electron, [`--user-data-dir=${profile}`, __filename], {
        cwd: path.resolve(__dirname, ".."), env, encoding: "utf8", timeout: 60000, killSignal: "SIGKILL",
      });
      if (child.error) throw child.error;
      assert.equal(child.status, 0, child.stderr);
      assert.ok(fs.existsSync(ready), `Workspace failed to render on ${phase}. ${child.stderr}`);
      fs.unlinkSync(ready);
      assert.ok(fs.statSync(path.join(data, "yobo.sqlite")).size > 0);
      console.log(`${process.platform} desktop ${phase} passed`);
    }
  } finally {
    fs.rmSync(home, { force: true, recursive: true, maxRetries: 5, retryDelay: 200 });
  }
} else {
  const { app, dialog } = electron;
  app.setPath("home", path.dirname(process.env.YOBO_DATA_DIR));
  app.disableHardwareAcceleration();
  const fail = (error) => {
    console.error(error);
    app.exit(1);
  };
  dialog.showErrorBox = (title, detail) => fail(`${title} ${detail}`);
  app.once("browser-window-created", (_event, window) => {
    window.webContents.once("did-finish-load", async () => {
      try {
        const result = await window.webContents.executeJavaScript(`(async () => {
          const token = sessionStorage.getItem("yobo-token");
          const denied = await fetch("/v1/state", { credentials: "omit" });
          const response = await fetch("/v1/state", { credentials: "omit", headers: { Authorization: "Bearer " + token } });
          const state = await response.json();
          const host = await window.desktop.backgroundHostStatus();
          while (!document.querySelector("#root button")) await new Promise(resolve => setTimeout(resolve, 50));
          return {
            platform: window.desktop.platform, isolated: typeof window.require === "undefined",
            authenticated: !!token && !location.hash && denied.status === 401 && response.ok && Array.isArray(state.runtimes),
            background: host.supported
          };
        })()`);
        assert.deepEqual(result, {
          platform: process.platform, isolated: true, authenticated: true, background: process.platform === "darwin",
        });
        for (const locale of ["zh-CN", "zh-TW", "en"]) {
          await window.webContents.executeJavaScript(`window.desktop.setMenuLocale(${JSON.stringify(locale)})`);
          const labels = locale === "en" ? {} : require(`../shared/locales/${locale}.json`);
          const [application, edit, actions] = electron.Menu.getApplicationMenu().items;
          for (const [group, role, key] of [[application, "about", "About Yobo"], [edit, "undo", "Undo"], [actions, "minimize", "Minimize"]]) {
            assert.equal(group.submenu.items.find(item => item.role === role)?.label, labels[key] ?? key);
          }
        }
        fs.writeFileSync(path.join(app.getPath("home"), "workspace-ready"), "", { flag: "wx" });
        if (process.platform === "darwin") app.quit();
        else window.close();
      } catch (error) {
        fail(error);
      }
    });
  });
  require("../desktop/main.cjs");
}

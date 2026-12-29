const path = require("node:path");
const fs = require("node:fs");
const readline = require("node:readline");
const { spawn } = require("node:child_process");
const serverName = process.platform === "win32" ? "yobo-server.exe" : "yobo-server";

module.exports = function localService({ app, background, dev, dialog, nativeError, nativeLocale, profileDir,
  root, savedKey, getSession, onStart, getChild, expectedExit }) {
  function childEnvironment() {
    const env = { ...process.env };
    if (process.platform === "win32") return env;
    const home = app.getPath("home");
    let nvm = [];
    try {
      nvm = fs
        .readdirSync(path.join(home, ".nvm/versions/node"))
        .map((x) => path.join(home, ".nvm/versions/node", x, "bin"));
    } catch {}
    env.PATH = [
      env.PATH,
      path.join(home, ".local/bin"),
      process.platform === "darwin" && "/opt/homebrew/bin",
      "/usr/local/bin",
      "/usr/bin",
      "/bin",
      process.platform === "linux" && "/snap/bin",
      ...nvm,
    ]
      .filter(Boolean)
      .join(path.delimiter);
    return env;
  }
  function serviceFiles() {
    const binary = app.isPackaged
      ? path.join(process.resourcesPath, serverName)
      : path.join(root, "..", "dist", serverName);
    const staticDir = app.isPackaged
      ? path.join(process.resourcesPath, "dist")
      : path.join(root, "dist");
    return { binary, args: ["--legacy-data-dir", profileDir, "--static", staticDir] };
  }
  async function startService() {
    if (await background.enabled()) return background.load();
    const { binary, args } = serviceFiles();
    args.push("--desktop-stdin");
    if (dev)
      args.push("--port", "45731", "--dev-origin", "http://127.0.0.1:5173");
    const child = spawn(binary, args, {
      env: { ...childEnvironment(), YOBO_SYSTEM_LANGUAGE: nativeLocale() },
      windowsHide: true,
      stdio: ["pipe", "pipe", "pipe"],
    });
    onStart(child);
    child.stdin.on("error", () => {}); // Startup errors are handled on the child process below.
    void savedKey().then((key) => {
      if (!child.stdin.destroyed && !child.stdin.writableEnded) child.stdin.write(JSON.stringify(key) + "\n");
    });
    child.stderr.on("data", (b) => process.stderr.write(b));
    return new Promise((resolve, reject) => {
      let started = false;
      const lines = readline.createInterface({ input: child.stdout });
      const timeout = setTimeout(() => reject(Error("Local service startup timed out.")), 15000);
      child.once("error", (error) => {
        clearTimeout(timeout);
        reject(error);
      });
      child.once("exit", (code, signal) => {
        clearTimeout(timeout);
        if (!started) reject(Error(`Local service failed to start (${signal || `exit code ${code}`}).`));
        else if (!expectedExit()) {
          dialog.showErrorBox(
            nativeError("Yobo local service stopped"),
            nativeError("Reopen the app. Your history and files are safe."),
          );
          app.quit();
        }
      });
      lines.once("line", (line) => {
        clearTimeout(timeout);
        try {
          const next = JSON.parse(line);
          started = true;
          resolve(next);
        } catch {
          reject(Error("Invalid service startup response."));
        }
      });
    });
  }
  function stopService() {
    const child = getChild();
    if (!child?.pid || child.exitCode !== null || child.signalCode !== null) return Promise.resolve();
    return new Promise((resolve) => {
      // HTTP draining, turn interruption and process cleanup can take
      // 3 + 2 + 1.5 seconds before the final database commit.
      const timer = setTimeout(() => child.kill("SIGKILL"), 10000);
      child.once("exit", () => { clearTimeout(timer); resolve(); });
      child.stdin.end();
    });
  }
  const request = async (route, body) => {
    const session = getSession();
    const r = await fetch(session.url + "/v1" + route, {
      method: body === undefined ? "GET" : "POST",
      headers: {
        Authorization: "Bearer " + session.token,
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(5000),
    });
    if (!r.ok) {
      if (route === "/device-sync/handover" && r.status === 409) {
        const info = await r.json().catch(() => null);
        if (info?.error === "Finish active work before switching host services.") {
          throw Object.assign(Error(nativeError(info.error)), { code: "HOST_BUSY" });
        }
      }
      throw Error("Local service request failed.");
    }
    return r.json();
  };

  return { startService, stopService, serviceFiles, childEnvironment, request };
};

module.exports.serverName = serverName;

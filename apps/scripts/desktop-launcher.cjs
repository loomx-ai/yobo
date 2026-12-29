const { execFileSync, spawn } = require("node:child_process");
const { createHash } = require("node:crypto");
const fs = require("node:fs/promises");
const path = require("node:path");

const name = "Yobo Dev";
const { build } = require("../package.json");
const id = build.appId + ".dev";

function updateInfo(bundle, fields) {
  const file = path.join(bundle, "Contents", "Info.plist");
  const info = JSON.parse(execFileSync("/usr/bin/plutil", ["-convert", "json", "-o", "-", file]));
  execFileSync("/usr/bin/plutil", ["-convert", "xml1", "-o", file, "-"], {
    input: JSON.stringify({ ...info, ...fields }),
  });
}

async function desktopLauncher(directory = path.resolve(__dirname, "../../dist/desktop-launcher")) {
  const electron = require("electron");
  if (process.platform !== "darwin") return electron;
  const { sealLaunchers } = require("./mac-launcher-identity.cjs");

  // Keep the executable named Electron so app.isPackaged stays false. Give
  // local development its own stable identity, independent of app rebuilds.
  const source = path.resolve(electron, "../../..");
  const app = path.join(directory, name + ".app");
  const executable = path.join(app, "Contents/MacOS/Electron");
  const fingerprint = createHash("sha256")
    .update(await fs.readFile(electron))
    .update(JSON.stringify([require("electron/package.json").version, id, build.mac.extendInfo]))
    .update(await fs.readFile(__filename))
    .update(await fs.readFile(require.resolve("./mac-launcher-identity.cjs")))
    .digest("hex");
  const marker = path.join(directory, "fingerprint");
  if (await fs.readFile(marker, "utf8").catch(() => "") === fingerprint) {
    try {
      await fs.access(executable, fs.constants.X_OK);
      execFileSync("/usr/bin/codesign", ["--verify", app]);
      return executable;
    } catch {
      // Recreate a missing or incomplete cached bundle.
    }
  }
  await fs.mkdir(directory, { recursive: true });
  const temp = await fs.mkdtemp(path.join(directory, "build-"));
  try {
    const staged = path.join(temp, name + ".app");
    execFileSync("/usr/bin/ditto", [source, staged]);
    updateInfo(staged, {
      CFBundleIdentifier: id, CFBundleDisplayName: name, CFBundleName: name,
      ...build.mac.extendInfo,
    });
    const frameworks = path.join(staged, "Contents/Frameworks");
    for (const helper of await fs.readdir(frameworks)) {
      if (!helper.startsWith("Electron Helper") || !helper.endsWith(".app")) continue;
      const role = helper.match(/\((\w+)\)/)?.[1];
      updateInfo(path.join(frameworks, helper), { CFBundleIdentifier: id + ".helper" + (role ? "." + role : "") });
    }
    await sealLaunchers(staged, "Electron", id, "development");
    execFileSync("/usr/bin/codesign", ["--verify", "--deep", "--strict", staged]);
    await fs.rm(app, { recursive: true, force: true });
    await fs.rename(staged, app);
    await fs.writeFile(marker, fingerprint);
  } finally {
    await fs.rm(temp, { recursive: true, force: true });
  }
  return executable;
}

function launchDesktop(executable, env = process.env) {
  const root = path.resolve(__dirname, "..");
  const options = { cwd: root, stdio: "inherit", env: { ...env } };
  delete options.env.ELECTRON_RUN_AS_NODE;
  if (process.platform !== "darwin") return spawn(executable, ["."], { ...options, windowsHide: true });
  return spawn("/usr/bin/swift", [
    path.join(__dirname, "open-desktop.swift"), path.resolve(executable, "../../.."), root,
  ], options);
}

module.exports = { desktopLauncher, launchDesktop };

if (require.main === module) {
  desktopLauncher().then(executable => {
    const desktop = launchDesktop(executable);
    for (const signal of ["SIGINT", "SIGTERM"]) process.once(signal, () => desktop.kill(signal));
    desktop.once("exit", code => { process.exitCode = code ?? 1; });
  });
}

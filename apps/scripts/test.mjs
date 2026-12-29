import { mkdtempSync, readdirSync, rmSync } from "node:fs";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { basename, join } from "node:path";
import { fileURLToPath } from "node:url";
import { spawnSync } from "node:child_process";

const root = fileURLToPath(new URL("..", import.meta.url));
const mode = process.argv[2];
if (!["unit", "desktop"].includes(mode)) {
  throw Error("Usage: node scripts/test.mjs unit | desktop [test-name ...]");
}

function discover(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const path = join(directory, entry.name);
    return entry.isDirectory() ? discover(path) : /\.test\.(ts|cjs)$/.test(entry.name) ? [path] : [];
  }).sort();
}

function desktopTests(names) {
  const folder = join(root, "desktop/tests/electron");
  const available = discover(folder);
  if (names.length) {
    return names.map((name) => {
      const file = join(folder, `${name}.test.cjs`);
      if (!available.includes(file)) throw Error(`Unknown desktop test: ${name}`);
      return file;
    });
  }
  if (process.platform !== "win32") return available;
  const unixFixtures = new Set(["lan-device-group.test.cjs", "routines.test.cjs"]);
  return available.filter((file) => {
    if (!unixFixtures.has(basename(file))) return true;
    console.log(`Skipping ${basename(file)} on Windows because its fixtures require /bin/sh and python3`);
    return false;
  });
}

const files = mode === "desktop"
  ? desktopTests(process.argv.slice(3))
  : [...discover(join(root, "desktop/src")), ...discover(join(root, "desktop/tests/unit")), ...discover(join(root, "shared")), ...discover(join(root, "scripts"))];
if (!files.length) throw Error(`No ${mode} tests found`);

function run(command, args, env = process.env) {
  const child = spawnSync(command, args, { cwd: root, env, stdio: "inherit" });
  if (child.error) throw child.error;
  if (child.status !== 0) process.exitCode = child.status || 1;
}

if (mode === "unit") {
  run(process.execPath, ["--test", ...files]);
} else {
  const require = createRequire(import.meta.url);
  const electron = require("electron");
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  // Each regression owns Electron's application lifecycle.
  for (const file of files) {
    console.log(`Running ${basename(file)}`);
    const profile = mkdtempSync(join(tmpdir(), "yobo-electron-"));
    try {
      run(electron, [`--user-data-dir=${profile}`, file], env);
    } finally {
      rmSync(profile, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 });
    }
  }
}

import { spawn } from "node:child_process";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";
import { desktopLauncher, launchDesktop } from "./desktop-launcher.cjs";
const require = createRequire(import.meta.url);
const executable = await desktopLauncher();
let desktop, stopping = false;
const stop = (code = 0) => {
  if (stopping) return;
  stopping = true;
  process.exitCode = code;
  ui.kill("SIGTERM");
  desktop?.kill("SIGTERM");
};
const ui = spawn(process.execPath, [join(dirname(require.resolve("vite/package.json")), "bin/vite.js")], {
  cwd: new URL("..", import.meta.url),
  stdio: "inherit",
});
ui.once("error", (error) => { console.error(error.message); stop(1); });
ui.once("exit", (code) => stop(code ?? 1));
process.once("SIGINT", () => stop());
process.once("SIGTERM", () => stop());
let ready = false;
for (let i = 0; i < 100; i++) {
  if (stopping) break;
  try {
    const r = await fetch("http://127.0.0.1:5173", { signal: AbortSignal.timeout(1000) });
    if (r.ok) { ready = true; break; }
  } catch {}
  await new Promise((resolve) => setTimeout(resolve, 100));
}
if (!ready || stopping) {
  if (!stopping) { console.error("Frontend development server startup timed out."); stop(1); }
} else {
  desktop = launchDesktop(executable, { ...process.env, YOBO_DEV: "1" });
  desktop.once("error", (error) => { console.error(error.message); stop(1); });
  desktop.once("exit", (code) => stop(code ?? 1));
}

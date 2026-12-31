import { execFileSync } from "node:child_process";
import { copyFileSync, cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";

const apps = resolve(import.meta.dirname, "..");
const root = resolve(apps, "..");
const output = join(root, "dist/licenses");
rmSync(output, { recursive: true, force: true });
mkdirSync(output, { recursive: true });
for (const file of ["LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md"]) {
  copyFileSync(join(root, file), join(output, file));
}
cpSync(join(root, "licenses"), join(output, "licenses"), { recursive: true });
const holiday = "server/internal/routines/holidays";
mkdirSync(join(output, holiday), { recursive: true });
copyFileSync(join(root, holiday, "LICENSE"), join(output, holiday, "LICENSE"));

function collect(name, directory) {
  const notices = readdirSync(directory).filter(file =>
    /^(licen[cs]e|copying|notice|copyright)([.-]|$)/i.test(file) && statSync(join(directory, file)).isFile());
  if (!notices.length) throw Error(`No license text found for ${name}`);
  const target = join(output, name);
  mkdirSync(target, { recursive: true });
  // Write fresh files so ShipIt can update metadata without inheriting read-only module cache modes.
  for (const file of notices) writeFileSync(join(target, file), readFileSync(join(directory, file)), { mode: 0o644 });
}

const lock = JSON.parse(readFileSync(join(apps, "package-lock.json"), "utf8"));
for (const [name, metadata] of Object.entries(lock.packages)) {
  if (!name.startsWith("node_modules/") || metadata.dev || metadata.link) continue;
  const location = join(apps, name);
  if (metadata.optional && !existsSync(location)) continue;
  collect(`npm/${name.replaceAll("node_modules/", "")}@${metadata.version}`, location);
}
const electron = join(apps, "node_modules/electron/dist");
collect("electron", electron);
copyFileSync(join(electron, "LICENSES.chromium.html"), join(output, "electron/LICENSES.chromium.html"));
const go = args => execFileSync("go", args, { cwd: join(root, "server"), encoding: "utf8" }).trim();
collect("go/toolchain", go(["env", "GOROOT"]));
const modules = go(["list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}@{{.Version}}\t{{.Dir}}{{end}}{{end}}", "./cmd/yobo"]);
for (const line of new Set(modules.split(/\r?\n/).filter(Boolean))) {
  const [name, directory] = line.split("\t");
  collect(`go/${name}`, directory);
}

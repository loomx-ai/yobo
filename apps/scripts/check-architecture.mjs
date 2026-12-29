import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const root = fileURLToPath(new URL("../../", import.meta.url));
const src = join(root, "apps/desktop/src");
const failures = [];
for (const file of readdirSync(src, { recursive: true })) {
  if (!/\.tsx?$/.test(file) || file.endsWith(".test.ts")) continue;
  const layer = file.split(sep)[0];
  const path = join(src, file);
  const imports = ts.preProcessFile(readFileSync(path, "utf8"), true, true).importedFiles;
  for (const { fileName } of imports) {
    if (!fileName.startsWith(".")) continue;
    const target = relative(src, resolve(dirname(path), fileName)).split(sep)[0];
    if (["features", "components", "platform"].includes(layer) && target === "app" ||
        ["platform", "components"].includes(layer) && target === "features" ||
        layer === "platform" && target === "components") failures.push(file + " -> " + fileName);
  }
}

const prefix = "yobo/server/internal/";
const packages = execFileSync("go", ["list", "-f", '{{.ImportPath}} {{join .Imports " "}}', "./internal/..."],
  { cwd: join(root, "server"), encoding: "utf8" });
const rules = new Set(["assistant", "bots", "chat", "connectors", "dingtalk", "engine", "eventsource", "eventactions", "routines", "settings", "work", "workspace"]);
for (const line of packages.trim().split("\n")) {
  const [name, ...imports] = line.split(" ").filter(p => p.startsWith(prefix)).map(p => p.slice(prefix.length));
  for (const dep of imports) {
    const layer = dep.split("/")[0];
    const domain = rules.has(name.split("/")[0]);
    if (domain && dep === "state" ||
        (domain || name === "state") && ["app", "devicesync", "httpapi"].includes(layer) ||
        ["devicesync/client", "devicesync/group"].includes(name) && dep !== "devicesync/internal/protocol" && ["app", "devicesync", "httpapi"].includes(layer) ||
        ["app/migration", "app/eventtasks", "app/execution"].includes(name) && ["devicesync", "httpapi"].includes(layer) ||
        ["app/migration", "app/eventtasks"].includes(name) && dep === "app/execution") failures.push(name + " -> " + dep);
  }
}
if (failures.length) throw Error("Unexpected dependencies:\n" + failures.join("\n"));

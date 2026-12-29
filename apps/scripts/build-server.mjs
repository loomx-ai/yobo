import { execFileSync } from "node:child_process";
import { mkdirSync } from "node:fs";
import { join, resolve } from "node:path";

const root = resolve(import.meta.dirname, "../..");
const server = join(root, "server");
const extension = execFileSync("go", ["env", "GOEXE"], { cwd: server, encoding: "utf8" }).trim();
const output = join(root, "dist", "yobo-server" + extension);
mkdirSync(join(root, "dist"), { recursive: true });
execFileSync("go", ["build", "-trimpath", "-buildvcs=false", "-o", output, "./cmd/yobo"], {
  cwd: server, stdio: "inherit",
});

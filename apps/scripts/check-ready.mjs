import { accessSync, constants, readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { dirname, join } from "node:path";

const require = createRequire(import.meta.url);
try {
  for (const name of ["typescript", "vite", "@types/node"]) {
    require.resolve(`${name}/package.json`);
  }
  if (process.argv.includes("--desktop")) {
    const electronDir = dirname(require.resolve("electron/package.json"));
    const executable = readFileSync(join(electronDir, "path.txt"), "utf8").trim();
    accessSync(join(electronDir, "dist", executable), constants.X_OK);
  }
} catch {
  console.error("Run npm --prefix apps ci --include=dev and npm --prefix apps exec --no -- install-electron from the repository root.");
  process.exit(1);
}

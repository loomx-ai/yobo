import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "../..");
const excluded = new Set([".git", ".codegraph", ".scratch", ".yobo", "node_modules", "dist", "release", "coverage", "test-results", "__pycache__"]);
function* sources(directory) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    if (excluded.has(entry.name)) continue;
    const path = `${directory}/${entry.name}`;
    if (entry.isDirectory()) yield* sources(path);
    else if (entry.isFile()) yield path;
  }
}
const paths = existsSync(resolve(root, ".git"))
  ? execFileSync("git", ["ls-files", "--cached", "--others", "--exclude-standard", "-z"], { cwd: root, encoding: "utf8" }).split("\0")
  : Array.from(sources(root), path => path.slice(root.length + 1));
const source = /(?:^|\/)(?:Makefile|Dockerfile)$|\.(?:go|[cm]?[jt]sx?|py|sh|css|html|swift|ya?ml)$/;

for (const path of paths) {
  if (!source.test(path)) continue;
  let content;
  try {
    content = readFileSync(resolve(root, path), "utf8");
  } catch (error) {
    if (error.code === "ENOENT") continue;
    throw error;
  }
  const index = content.split("\n").findIndex((line) => /\p{Script=Han}/u.test(line));
  if (index < 0) continue;
  console.error(`${path}:${index + 1}: use English in source and move localized copy or test data into a resource file.`);
  process.exitCode = 1;
}

// Publish only display metadata. The desktop and website use the same sources.
import { createHash } from "node:crypto";
import { readFileSync, readdirSync, writeFileSync } from "node:fs";
import { agents } from "../desktop/src/agents.ts";
import { agentBrand } from "../desktop/src/components/agent-brand.ts";

const profiles = new URL("../../server/internal/engine/agents/", import.meta.url);
const logos = new URL("../desktop/src/components/agent-logos/", import.meta.url);
const output = new URL("../shared/agent-catalog.json", import.meta.url);
const files = readdirSync(logos);
const rows = agents.map(({ engine, name }) => ({ id: engine, name }));
for (const file of readdirSync(profiles).filter(file => file.endsWith(".json")).sort()) {
  const { id, name } = JSON.parse(readFileSync(new URL(file, profiles), "utf8"));
  rows.push({ id, name });
}

const ids = new Set();
const catalog = rows.map(({ id, name }) => {
  if (ids.has(id) || !/^[a-z0-9-]+$/.test(id) || !name?.trim()) throw Error("Invalid or duplicate agent: " + id);
  ids.add(id);
  const { brand, mono } = agentBrand(id);
  const matches = files.filter(file => file === brand + "-icon.svg" || file === brand + "-icon.png");
  if (matches.length !== 1) throw Error("Expected one brand icon for " + id);
  const icon = matches[0];
  const sha256 = createHash("sha256").update(readFileSync(new URL(icon, logos))).digest("hex");
  return JSON.stringify({ id, name, icon, mono, sha256 });
});

const contents = "[\n  " + catalog.join(",\n  ") + "\n]\n";
if (process.argv.includes("--check")) {
  if (readFileSync(output, "utf8") !== contents) throw Error("Agent catalog is stale. Run make contracts.");
} else {
  writeFileSync(output, contents);
}

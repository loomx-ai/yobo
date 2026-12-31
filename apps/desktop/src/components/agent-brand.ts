const aliases = new Map([["opencode2", "opencode"], ["qoder-cn", "qoder"]]);
const invertInDark = new Set([
  "auggie", "cline", "copilot", "cursor", "droid", "goose", "grok", "hermes",
  "kilo", "kimi", "mimo", "opencode", "pi", "qoder",
]);

export function agentBrand(engine: string) {
  const brand = aliases.get(engine) ?? engine;
  return { brand, mono: invertInDark.has(brand) };
}

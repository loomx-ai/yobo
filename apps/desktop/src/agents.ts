import searchAliases from "../../shared/locales/search-aliases.json" with { type: "json" };

type Profile = { id: string; name: string; binary: string; aliases?: string[]; setup: string };
const profiles = import.meta.env
  ? import.meta.glob<Profile>("../../../server/internal/engine/agents/*.json", { eager: true, import: "default" })
  : {};

export const agents = [
  { engine: "codex", name: "Codex", pathKey: "codexPath", searchTerms: "openai", defaultModel: "Use Codex defaults" },
  { engine: "deepseek", name: "DeepSeek Harness", pathKey: "deepseekPath", searchTerms: searchAliases.deepseek, defaultModel: "Use Harness defaults" },
  { engine: "qoder", name: "Qoder", pathKey: "qoderPath", searchTerms: "qodercli", defaultModel: "Use Qoder defaults" },
  { engine: "antigravity", name: "Antigravity", pathKey: "antigravityPath", searchTerms: "agy google", defaultModel: "Use Antigravity defaults" },
  { engine: "opencode", name: "OpenCode", pathKey: "opencodePath", searchTerms: "opencode", defaultModel: "Use OpenCode defaults" },
  ...Object.values(profiles).map((profile) => ({
    engine: profile.id, name: profile.name, pathKey: undefined, setup: profile.setup,
    searchTerms: [profile.binary, ...profile.aliases ?? []].join(" "), defaultModel: "Default model" as const,
  })),
] as const;

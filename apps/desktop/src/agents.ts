import searchAliases from "../../shared/locales/search-aliases.json" with { type: "json" };

export const agents = [
  { engine: "codex", name: "Codex", pathKey: "codexPath", searchTerms: "openai", defaultModel: "Use Codex defaults" },
  { engine: "deepseek", name: "DeepSeek Harness", pathKey: "deepseekPath", searchTerms: searchAliases.deepseek, defaultModel: "Use Harness defaults" },
  { engine: "qoder", name: "Qoder", pathKey: "qoderPath", searchTerms: "qodercli", defaultModel: "Use Qoder defaults" },
  { engine: "antigravity", name: "Antigravity", pathKey: "antigravityPath", searchTerms: "agy google", defaultModel: "Use Antigravity defaults" },
  { engine: "opencode", name: "OpenCode", pathKey: "opencodePath", searchTerms: "opencode", defaultModel: "Use OpenCode defaults" },
] as const;

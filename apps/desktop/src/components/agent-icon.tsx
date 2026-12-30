import { Bot } from "lucide-react";
import antigravity from "./agent-logos/antigravity-icon.svg?url";
import claude from "./agent-logos/claude-icon.svg?url";
import codebuddy from "./agent-logos/codebuddy-icon.svg?url";
import codex from "./agent-logos/codex-icon.png?url";
import copilot from "./agent-logos/copilot-icon.svg?url";
import cursor from "./agent-logos/cursor-icon.svg?url";
import deepseek from "./agent-logos/deepseek-icon.svg?url";
import gemini from "./agent-logos/gemini-icon.svg?url";
import grok from "./agent-logos/grok-icon.svg?url";
import kimi from "./agent-logos/kimi-icon.svg?url";
import mimo from "./agent-logos/mimo-icon.svg?url";
import minimax from "./agent-logos/minimax-icon.svg?url";
import opencode from "./agent-logos/opencode-icon.svg?url";
import qoder from "./agent-logos/qoder-icon.svg?url";
import qwen from "./agent-logos/qwen-icon.svg?url";

const logos = new Map(Object.entries({
  antigravity, claude, codebuddy, codex, copilot, cursor, deepseek, gemini,
  grok, kimi, mimo, minimax, opencode, qoder, qwen,
}));
const invertInDark = new Set(["copilot", "cursor", "grok", "kimi", "mimo", "opencode", "qoder"]);

export function AgentIcon({ engine, size = 16 }: { engine: string; size?: number }) {
  const src = logos.get(engine);
  if (!src) return <Bot className="agent-icon" size={size} aria-hidden="true" />;
  const className = invertInDark.has(engine) ? "agent-icon agent-icon-mono" : "agent-icon";
  return <img className={className} src={src} width={size} height={size} alt="" />;
}

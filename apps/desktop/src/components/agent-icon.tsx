import { Bot } from "lucide-react";
import { agentBrand } from "./agent-brand";
import antigravity from "./agent-logos/antigravity-icon.svg?url";
import auggie from "./agent-logos/auggie-icon.svg?url";
import claude from "./agent-logos/claude-icon.svg?url";
import cline from "./agent-logos/cline-icon.svg?url";
import codebuddy from "./agent-logos/codebuddy-icon.svg?url";
import codex from "./agent-logos/codex-icon.png?url";
import copilot from "./agent-logos/copilot-icon.svg?url";
import cursor from "./agent-logos/cursor-icon.svg?url";
import deepseek from "./agent-logos/deepseek-icon.svg?url";
import devin from "./agent-logos/devin-icon.svg?url";
import droid from "./agent-logos/droid-icon.svg?url";
import gemini from "./agent-logos/gemini-icon.svg?url";
import goose from "./agent-logos/goose-icon.svg?url";
import grok from "./agent-logos/grok-icon.svg?url";
import hermes from "./agent-logos/hermes-icon.svg?url";
import kilo from "./agent-logos/kilo-icon.svg?url";
import kimi from "./agent-logos/kimi-icon.svg?url";
import kiro from "./agent-logos/kiro-icon.svg?url";
import mimo from "./agent-logos/mimo-icon.svg?url";
import minimax from "./agent-logos/minimax-icon.svg?url";
import muse from "./agent-logos/muse-icon.svg?url";
import omp from "./agent-logos/omp-icon.svg?url";
import opencode from "./agent-logos/opencode-icon.svg?url";
import pi from "./agent-logos/pi-icon.svg?url";
import qoder from "./agent-logos/qoder-icon.svg?url";
import qwen from "./agent-logos/qwen-icon.svg?url";
import zcode from "./agent-logos/zcode-icon.png?url";

const logos = new Map(Object.entries({
  antigravity, auggie, claude, cline, codebuddy, codex, copilot, cursor,
  deepseek, devin, droid, gemini, goose, grok, hermes, kilo,
  kimi, kiro, mimo, minimax, muse, omp, opencode, pi,
  qoder, qwen, zcode,
}));

export function AgentIcon({ engine, size = 16 }: { engine: string; size?: number }) {
  const { brand, mono } = agentBrand(engine);
  const src = logos.get(brand);
  if (!src) return <Bot className="agent-icon" size={size} aria-hidden="true" />;
  const className = mono ? "agent-icon agent-icon-mono" : "agent-icon";
  return <img className={className} src={src} width={size} height={size} alt="" />;
}

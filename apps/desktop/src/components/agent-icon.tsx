import { Bot, CodeXml, Compass, Terminal } from "lucide-react";
import codex from "./codex-icon.svg?url";
import antigravity from "./antigravity-icon.svg?url";

export function AgentIcon({ engine, size = 16 }: { engine: string; size?: number }) {
  if (engine === "codex" || engine === "antigravity") {
    return <img className="agent-icon" src={engine === "codex" ? codex : antigravity} width={size} height={size} alt="" />;
  }
  const Icon = engine === "qoder" ? CodeXml : engine === "opencode" ? Terminal : engine === "deepseek" ? Compass : Bot;
  return <Icon className="agent-icon" size={size} aria-hidden="true" />;
}

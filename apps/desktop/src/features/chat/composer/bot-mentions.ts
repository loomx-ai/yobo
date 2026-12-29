type NamedBot = { id: string; name: string };
import type { AppRef } from "../../../../../shared/schema";
import { agents } from "../../../agents.ts";

type BotMention = { botId: string; start: number; end: number };
export type MentionDraft = { text: string; mentions: BotMention[]; appRefs?: AppRef[] };

export function insertMention(draft: MentionDraft, start: number, end: number, bot: NamedBot): MentionDraft {
  const label = `@${bot.name}`;
  const inserted = label + " ";
  const shift = inserted.length - (end - start);
  const mentions = draft.mentions.filter((m) => m.end <= start || m.start >= end)
    .map((m) => m.start >= end ? { ...m, start: m.start + shift, end: m.end + shift } : m);
  mentions.push({ botId: bot.id, start, end: start + label.length });
  return { ...draft, text: draft.text.slice(0, start) + inserted + draft.text.slice(end), mentions: mentions.sort((a, b) => a.start - b.start) };
}

export function mentionedBotIds(draft: MentionDraft): string[] {
  return [...new Set(draft.mentions.map((m) => m.botId))];
}

export function engineLabel(engine: string, t: (name: (typeof agents)[number]["name"] | "DeepSeek") => string): string {
  if (engine === "deepseek") return t("DeepSeek");
  const agent = agents.find((agent) => agent.engine === engine);
  return agent ? t(agent.name) : engine;
}

export function mentionQuery(text: string, caret: number) {
  const start = text.lastIndexOf("@", caret - 1);
  if (start < 0 || caret <= start) return null;
  if (start > 0 && !/[\s([（【，,:：;；]/u.test(text[start - 1])) return null;
  const query = text.slice(start + 1, caret);
  if (query.length > 60 || /[@\r\n]/u.test(query)) return null;
  return { start, end: caret, query };
}

export function mentionCandidates<T extends NamedBot>(bots: T[], self: string, matches: (name: string) => boolean): T[] {
  return bots.filter((bot) => bot.id !== self && matches(bot.name));
}

export function mentionLabel(bot: NamedBot, bots: NamedBot[]): string {
  const same = bots.filter((candidate) => candidate.name === bot.name);
  return same.length > 1 ? `${bot.name} (${same.findIndex((candidate) => candidate.id === bot.id) + 1})` : bot.name;
}


export function trimMentionDraft(draft: MentionDraft): MentionDraft {
  const text = draft.text.trim();
  const offset = draft.text.length - draft.text.trimStart().length;
  return { ...draft, text, mentions: draft.mentions.map((m) => ({ ...m, start: m.start - offset, end: m.end - offset })) };
}

export function selectApp(draft: MentionDraft, start: number, end: number, ref: AppRef): MentionDraft {
  return { text: draft.text.slice(0, start) + draft.text.slice(end), mentions: draft.mentions.filter((m) => m.end <= start || m.start >= end).map((m) => m.start >= end ? { ...m, start: m.start - (end - start), end: m.end - (end - start) } : m), appRefs: [...(draft.appRefs || []).filter((r) => r.appId !== ref.appId), ref] };
}

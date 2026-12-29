import type { Bot, BotMention, Message, Run } from "../../../../../shared/schema.ts";
import { startsTimeGroup } from "./message-time.ts";

export type ConversationRow =
  | { kind: "message"; id: string; message: Message; showTime: boolean }
  | { kind: "sent" | "exchange" | "reply"; id: string; messages: Message[]; showTime: boolean };

// Collapse only adjacent communication records. A private message is always a
// boundary, so an exchange cannot move across a user's conversation history.
export function conversationRows(messages: Message[], self: string): ConversationRow[] {
  const rows: ConversationRow[] = [];
  for (const [index, message] of messages.entries()) {
    const showTime = startsTimeGroup(message.created, messages[index - 1]?.created);
    if (!message.exchangeKind || message.historical) {
      rows.push({ kind: "message", id: message.id, message, showTime });
      continue;
    }
    const kind = message.exchangeKind === "request" && message.fromBotId === self ? "sent"
      : message.exchangeKind === "reply" && message.toBotId === self ? "reply" : "exchange";
    const last = rows.at(-1);
    if (last?.kind === kind && !showTime) last.messages.push(message);
    else rows.push({ kind, id: message.id, messages: [message], showTime });
  }
  return rows;
}

export function pairMessages(messages: Message[], self: string, peer: string) {
  return messages.filter((m) => m.exchangeKind &&
    ((m.fromBotId === self && m.toBotId === peer) || (m.fromBotId === peer && m.toBotId === self)));
}

export function exchangeAuthors(messages: Message[]) {
  const groups: { id: string; botId: string; messages: Message[]; showTime: boolean }[] = [];
  for (const [index, message] of messages.entries()) {
    const author = message.fromBotId!;
    const previous = groups.at(-1);
    const showTime = startsTimeGroup(message.created, messages[index - 1]?.created);
    if (previous?.botId === author && !showTime) previous.messages.push(message);
    else groups.push({ id: message.id, botId: author, messages: [message], showTime });
  }
  return groups;
}

// Old messages have only a Run's destinations. Link unambiguous historical
// names, never guess which of two identically named Bots a text span denotes.
export function messageMentions(message: Message, run: Run | undefined, bots: Bot[]): BotMention[] {
  if (message.mentions) return message.mentions;
  const targets = run?.targetBotIds || (run?.targetBotId ? [run.targetBotId] : []);
  const candidates = bots.filter((b) => targets.includes(b.id) && bots.filter((other) => other.name === b.name).length === 1)
    .sort((a, b) => b.name.length - a.name.length);
  const found: BotMention[] = [];
  for (let i = 0; i < message.text.length; i++) {
    if (message.text[i] !== "@" || (i > 0 && !/[\s([（【，,:：;；]/u.test(message.text[i - 1]))) continue;
    const bot = candidates.find((b) => message.text.startsWith(b.name, i + 1) &&
      (!message.text[i + 1 + b.name.length] || /[\s,，.。!！?？:：;；)）\]】、]/u.test(message.text[i + 1 + b.name.length])));
    if (!bot) continue;
    const end = i + bot.name.length + 1;
    found.push({ botId: bot.id, start: i, end });
    i = end - 1;
  }
  return found;
}

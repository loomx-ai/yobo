import { createContext, useContext, useEffect, useMemo, useSyncExternalStore, type RefObject } from "react";
import { api } from "../../../../../shared/api";
import type { MarkMessagesReadInput, Message, State } from "../../../../../shared/schema";

export const TranscriptVisible = createContext(true);
const noSubscription = () => () => {};
const focused = () => document.visibilityState === "visible" && document.hasFocus() && !document.querySelector("dialog[open]");
function subscribeFocus(notify: () => void) {
  window.addEventListener("focus", notify);
  window.addEventListener("blur", notify);
  document.addEventListener("visibilitychange", notify);
  document.addEventListener("close", notify, true);
  const dialogs = new MutationObserver(notify);
  dialogs.observe(document.body, { subtree: true, attributes: true, attributeFilter: ["open"] });
  return () => {
    window.removeEventListener("focus", notify);
    window.removeEventListener("blur", notify);
    document.removeEventListener("visibilitychange", notify);
    document.removeEventListener("close", notify, true);
    dialogs.disconnect();
  };
}

export function useUnreadBots(state?: State, unread?: string[]) {
  return useMemo(() => {
    const bots = new Map(state?.conversations.map((c) => [c.id, c.botId]));
    const byBot = new Set<string>();
    for (const id of unread ?? []) {
      const botId = bots.get(id);
      if (botId) byBot.add(botId);
    }
    for (const message of state?.messages ?? []) {
      const botId = bots.get(message.conversationId);
      if (botId && message.unread) byBot.add(botId);
    }
    return byBot;
  }, [state?.conversations, state?.messages, unread]);
}

// Only mounted message bodies can be acknowledged. The surrounding transcript
// can have prefetched history, collapsed exchanges or a hidden sibling view.
export function useVisibleReads(root: RefObject<HTMLElement | null>, key: string | undefined,
  unread: string[], markRead: (messageIds: string[]) => Promise<unknown>) {
  const enabled = useContext(TranscriptVisible) && !!key && unread.length > 0;
  const hasFocus = useSyncExternalStore(enabled ? subscribeFocus : noSubscription, focused);
  const pending = JSON.stringify(unread);
  useEffect(() => {
    const viewport = root.current;
    if (!enabled || !viewport || !hasFocus) return;
    const remaining = new Set<string>(JSON.parse(pending));
    let disposed = false;
    const observer = new IntersectionObserver((entries) => {
      if (disposed || !focused() || !viewport.isConnected || !viewport.clientHeight) return;
      const ids: string[] = [];
      for (const { target, isIntersecting, intersectionRect } of entries) {
        const id = (target as HTMLElement).dataset.readMessage;
        if (!id || !isIntersecting || !intersectionRect.height || !intersectionRect.width ||
            !viewport.contains(target) || !remaining.delete(id)) continue;
        observer.unobserve(target);
        ids.push(id);
      }
      for (let i = 0; i < ids.length; i += 500) void markRead(ids.slice(i, i + 500)).catch(() => {});
    }, { root: viewport });
    for (const element of viewport.querySelectorAll<HTMLElement>("[data-read-message]")) {
      if (remaining.has(element.dataset.readMessage!)) observer.observe(element);
    }
    return () => { disposed = true; observer.disconnect(); };
  }, [enabled, hasFocus, key, pending, root, markRead]);
}

export function useLocalReadCommand(conversation: string | undefined, refresh: () => Promise<unknown>) {
  return useMemo(() => (messageIds: string[]) =>
    api(`/conversations/${conversation}/read`, { messageIds } satisfies MarkMessagesReadInput).then(refresh), [conversation, refresh]);
}

export function useLocalVisibleReads(root: RefObject<HTMLElement | null>, conversation: string | undefined,
  messages: Message[], refresh: () => Promise<unknown>, page = "") {
  const markRead = useLocalReadCommand(conversation, refresh);
  useVisibleReads(root, conversation && conversation + "/" + page, messages.filter((m) => m.unread).map((m) => m.id), markRead);
}

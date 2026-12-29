import { useEffect, useState } from "react";
import type { Snapshot } from "../../../../../shared/schema.ts";

type TypedReply = { text: string; shown: string };
type Replies = Record<string, TypedReply>;
const segmenter = new Intl.Segmenter(undefined, { granularity: "grapheme" });

export function streamTypingKey(snapshot: Snapshot, runId: string) {
  const id = snapshot.streamPositions?.[runId]?.id;
  return id ? `message:${id}` : `stream:${runId}`;
}

export function syncReplies(snapshot: Snapshot, previous?: Replies, previousPage?: Snapshot["page"]): Replies {
  const replies: Replies = {};
  for (const [id, text] of Object.entries(snapshot.streams)) {
    const key = streamTypingKey(snapshot, id);
    const trimmed = text.trim();
    const shown = previous?.[key]?.shown || "";
    replies[key] = { text: trimmed, shown: trimmed.startsWith(shown) ? shown : "" };
  }
  // Only a view that stayed at the same conversation's tail can receive new replies.
  // Switching Bots replaces the previous conversation with just its sidebar preview.
  const { page } = snapshot;
  const following = page?.instance === previousPage?.instance && page?.conversation === previousPage?.conversation
    && !page?.after && !previousPage?.after;
  const conversationsWithLaterInput = new Set<string>();
  const conversationsWithKnownReply = new Set<string>();
  const messages = snapshot.state.messages;
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i];
    if (page && message.conversationId !== page.conversation) continue;
    if (message.role === "user") conversationsWithLaterInput.add(message.conversationId);
    if (message.role !== "assistant") continue;
    const key = `message:${message.id}`;
    // Loading older history can expand a window that still includes the tail.
    const older = !previous?.[key] && conversationsWithKnownReply.has(message.conversationId);
    if (previous?.[key]) conversationsWithKnownReply.add(message.conversationId);
    if (!previous || !following || older || conversationsWithLaterInput.has(message.conversationId)) {
      replies[key] = { text: message.text, shown: message.text };
      continue;
    }
    // Carry the visible stream into the saved reply, even if the server cleared it.
    const shown = previous[key]?.shown
      ?? previous[`stream:${message.runId}`]?.shown
      ?? "";
    replies[key] = {
      text: message.text,
      shown: message.text.startsWith(shown) ? shown : "",
    };
  }
  return replies;
}

export function advanceReplies(replies: Replies): Replies {
  let next = replies;
  for (const [key, reply] of Object.entries(replies)) {
    if (reply.shown === reply.text) continue;
    const remaining = Array.from(segmenter.segment(reply.text.slice(reply.shown.length)), (part) => part.segment);
    const chunk = remaining.slice(0, Math.ceil(remaining.length / 40)).join("");
    if (next === replies) next = { ...replies };
    next[key] = { ...reply, shown: reply.shown + chunk };
  }
  return next;
}

export function useReplyTyping(snapshot?: Snapshot) {
  const [state, setState] = useState<{ snapshot?: Snapshot; replies: Replies }>({ replies: {} });
  const [reducedMotion, setReducedMotion] = useState(() => matchMedia("(prefers-reduced-motion: reduce)").matches);
  useEffect(() => {
    const query = matchMedia("(prefers-reduced-motion: reduce)");
    const change = () => setReducedMotion(query.matches);
    query.addEventListener("change", change);
    return () => query.removeEventListener("change", change);
  }, []);

  let replies = state.replies;
  if (snapshot && snapshot !== state.snapshot) {
    replies = syncReplies(snapshot, state.snapshot ? state.replies : undefined, state.snapshot?.page);
    setState({ snapshot, replies });
  }
  const typing = !reducedMotion && Object.values(replies).some((reply) => reply.shown !== reply.text);
  useEffect(() => {
    if (!typing) return;
    const timer = setInterval(() => {
      setState((current) => ({ ...current, replies: advanceReplies(current.replies) }));
    }, 30);
    return () => clearInterval(timer);
  }, [typing]);

  return (key: string, fallback: string) => reducedMotion ? fallback : replies[key]?.shown ?? fallback;
}

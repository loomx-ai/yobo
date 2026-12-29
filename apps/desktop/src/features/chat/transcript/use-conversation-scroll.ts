import { useCallback, useLayoutEffect, useRef, type RefObject } from "react";

type ReadingPosition = { top: number; anchor?: { id: string; offset: number } };
const positions = new Map<string, ReadingPosition>();

function readingPosition(element: HTMLElement, top: number): ReadingPosition {
  const viewport = element.getBoundingClientRect();
  const messages = element.querySelectorAll<HTMLElement>(".message[id]");
  let start = 0;
  let end = messages.length;
  while (start < end) {
    const middle = Math.floor((start + end) / 2);
    if (messages[middle].getBoundingClientRect().bottom <= viewport.top) start = middle + 1;
    else end = middle;
  }
  const message = messages[start];
  const offset = message?.getBoundingClientRect().top;
  return offset !== undefined && offset < viewport.bottom
    ? { top, anchor: { id: message.id, offset: offset - viewport.top } }
    : { top };
}

export function useConversationScroll(transcript: RefObject<HTMLElement | null>, key: string | undefined, enabled: boolean, pageStart?: string) {
  const jump = useRef<() => void>(undefined);
  const hold = useRef<() => void>(undefined);
  const align = useRef<() => void>(undefined);
  useLayoutEffect(() => {
    const element = transcript.current;
    if (!element || !enabled) return;
    let position = key ? positions.get(key) : undefined;
    let following = !position;
    let height = 0;
    let viewport = 0;
    let lastTop = element.scrollTop;

    const remember = (next?: ReadingPosition) => {
      position = next;
      if (key) {
        if (next) positions.set(key, next);
        else positions.delete(key);
      }
    };
    const adjust = () => {
      viewport = element.clientHeight;
      height = element.scrollHeight;
      if (!viewport) return;
      if (following) {
        element.scrollTo({ top: height, behavior: "instant" });
        remember();
      } else if (position) {
        const { anchor } = position;
        const message = anchor && element.querySelector(`#${CSS.escape(anchor.id)}`);
        const top = message && anchor
          ? element.scrollTop + message.getBoundingClientRect().top - element.getBoundingClientRect().top - anchor.offset
          : position.top;
        element.scrollTo({ top, behavior: "instant" });
      }
      lastTop = element.scrollTop;
    };
    const onScroll = () => {
      if (!viewport || element.clientHeight !== viewport) return;
      const top = element.scrollTop;
      if (top === lastTop) return;
      // Ignore pending layout adjustments, but keep an upward scroll made
      // while expanding a message before ResizeObserver has run.
      const currentHeight = element.scrollHeight;
      if (currentHeight !== height && !(following && currentHeight > height && top < lastTop)) return;
      lastTop = top;
      const distance = currentHeight - viewport - top;
      following = distance < 120;
      remember(distance <= 1 ? undefined : readingPosition(element, top));
    };
    jump.current = () => { following = true; adjust(); };
    hold.current = () => {
      following = false;
      remember(readingPosition(element, element.scrollTop));
    };
    align.current = adjust;
    adjust();
    const observer = new ResizeObserver(adjust);
    observer.observe(element);
    if (element.firstElementChild) observer.observe(element.firstElementChild);
    element.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      if (element.isConnected) onScroll();
      observer.disconnect();
      element.removeEventListener("scroll", onScroll);
      jump.current = hold.current = align.current = undefined;
    };
  }, [transcript, key, enabled]);

  // A sliding window can replace 100 rows with 100 of equal height.
  // ResizeObserver alone would not notice that the anchor moved.
  useLayoutEffect(() => { align.current?.(); }, [pageStart]);

  const keepPosition = useCallback(() => hold.current?.(), []);
  const showLatest = useCallback(() => {
    if (key) positions.delete(key);
    jump.current?.();
  }, [key]);
  return { showLatest, keepPosition };
}

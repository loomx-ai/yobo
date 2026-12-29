import { useEffect, useId, useImperativeHandle, useLayoutEffect, useRef, useState } from "react";
import type { ReactNode, RefObject } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { Bot, AppRef, Connection } from "../../../../../shared/schema";
import { AppIcon } from "../../connectors/app-icon";
import { connectorName, connectorAppIds } from "../../connectors/connector-copy";
import { engineLabel, insertMention, mentionCandidates, mentionLabel, mentionQuery, selectApp } from "./bot-mentions";
import type { MentionDraft } from "./bot-mentions";
import { useSearchMatcher, useT } from "../../../i18n";
import { findWebLinks } from "../markup/web-links";

export type MentionInputHandle = {
  focus: () => void;
  setSelectionRange: (start: number, end: number) => void;
  insertBot: (bot: Bot) => void;
};

function readDraft(root: Node): MentionDraft {
  const draft: MentionDraft = { text: "", mentions: [] };
  const nodes = Array.from(root.childNodes).filter((node) => node.nodeType !== Node.TEXT_NODE || node.textContent);
  // Chromium leaves a lone BR in an empty editor after native deletion.
  if (nodes.length === 1 && nodes[0].nodeName === "BR") return draft;
  const visit = (node: Node) => {
    if (node instanceof HTMLElement && node.dataset.editorTail) return;
    if (node.nodeType === Node.TEXT_NODE) { draft.text += node.textContent || ""; return; }
    if (node instanceof HTMLElement && node.dataset.botId) {
      const start = draft.text.length;
      draft.text += node.dataset.mentionText || "";
      draft.mentions.push({ botId: node.dataset.botId, start, end: draft.text.length });
      return;
    }
    if (node.nodeName === "BR") { draft.text += "\n"; return; }
    if (node.nodeName === "DIV" && draft.text && !draft.text.endsWith("\n")) draft.text += "\n";
    node.childNodes.forEach(visit);
  };
  nodes.forEach(visit);
  return draft;
}

function selectionOffsets(root: HTMLElement) {
  const selection = window.getSelection();
  if (!selection?.rangeCount) return null;
  const range = selection.getRangeAt(0);
  if (!root.contains(range.startContainer) || !root.contains(range.endContainer)) return null;
  const prefix = range.cloneRange();
  prefix.selectNodeContents(root);
  prefix.setEnd(range.startContainer, range.startOffset);
  const start = readDraft(prefix.cloneContents()).text.length;
  prefix.setEnd(range.endContainer, range.endOffset);
  return { start, end: readDraft(prefix.cloneContents()).text.length };
}

function draftRange(root: HTMLElement, start: number, end: number) {
  const point = (offset: number): [Node, number] => {
    let remaining = offset;
    const walk = (parent: Node): [Node, number] | null => {
      for (let i = 0; i < parent.childNodes.length; i++) {
        const node = parent.childNodes[i];
        if (node.nodeType === Node.TEXT_NODE) {
          const size = node.textContent?.length || 0;
          if (remaining <= size) return [node, remaining];
          remaining -= size;
        } else if (node instanceof HTMLElement && node.dataset.botId) {
          const size = node.dataset.mentionText?.length || 0;
          if (remaining <= size) return [parent, i + (remaining > 0 ? 1 : 0)];
          remaining -= size;
        } else if (node.nodeName === "BR") {
          if (remaining <= 1) return [parent, i + remaining];
          remaining--;
        } else {
          const found = walk(node);
          if (found) return found;
        }
      }
      return null;
    };
    return walk(root) || [root, root.childNodes.length];
  };
  const range = document.createRange();
  range.setStart(...point(start));
  range.setEnd(...point(end));
  return range;
}

function setSelection(root: HTMLElement, start: number, end: number) {
  const range = draftRange(root, start, end);
  window.getSelection()?.removeAllRanges();
  window.getSelection()?.addRange(range);
}

export function MentionInput({ inputRef, draft, onChange, onSend, onPasteImages, bots, connections = [], showAppSuggestions = true, self, label, placeholder, avatar, color, plain, disabled, id: editorId }: {
  inputRef: RefObject<MentionInputHandle | null>;
  draft: MentionDraft;
  onChange: (draft: MentionDraft) => void;
  onSend: () => void;
  onPasteImages?: (files: File[]) => void;
  bots: Bot[];
  connections?: Connection[];
  showAppSuggestions?: boolean;
  self: string;
  label: string;
  placeholder: string;
  avatar: (bot: Bot, size: number) => ReactNode;
  color: (bot: Bot) => string;
  plain?: boolean;
  disabled?: boolean;
  id?: string;
}) {
  const t = useT();
  const id = useId();
  const editor = useRef<HTMLDivElement>(null);
  const linkRanges = useRef<Range[]>([]);
  const list = useRef<HTMLDivElement>(null);
  const pendingSelection = useRef<{ start: number; end: number } | null>(null);
  const savedSelection = useRef({ start: draft.text.length, end: draft.text.length });
  const [caret, setCaret] = useState<number | null>(null);
  const [active, setActive] = useState(0);
  const [composing, setComposing] = useState(false);
  const composingRef = useRef(false);
  const mention = caret === null ? null : mentionQuery(draft.text, caret);
  const queryInToken = mention && draft.mentions.some((m) => mention.start >= m.start && mention.start < m.end);
  const query = queryInToken ? null : mention;
  const appCandidates: (Bot & { appRef: AppRef })[] = (showAppSuggestions ? connectorAppIds : []).flatMap((appId) => {
    const name = connectorName(t, appId);
    const accounts = connections.filter((c) => c.appId === appId && c.status === "active");
    const refs: { appRef: AppRef; name: string }[] = accounts.length ? accounts.map((c) => ({ appRef: { appId, connectionId: c.id }, name: `${name} · ${c.alias}` })) : [{ appRef: { appId }, name }];
    return refs.map((r) => ({ ...r, id: `app:${appId}:${r.appRef.connectionId || ""}`, role: "", instructions: "", engine: "", model: "", color: "" }));
  });
  const matches = useSearchMatcher(query?.query ?? "");
  const candidates: (Bot & { appRef?: AppRef })[] = query
    ? [...mentionCandidates(bots, self, matches), ...appCandidates.filter((a) => matches(a.name))]
    : [];
  const open = !plain && !disabled && !!query && !composing;
  const index = Math.min(active, Math.max(0, candidates.length - 1));

  const updateSelection = () => {
    if (!editor.current) return;
    const next = selectionOffsets(editor.current);
    if (!next) return;
    if (next.start !== savedSelection.current.start || next.end !== savedSelection.current.end) setActive(0);
    savedSelection.current = next;
    setCaret(next.start === next.end ? next.start : null);
  };
  const choose = (bot: Bot & { appRef?: AppRef }) => {
    const range = query ? { start: query.start, end: query.end } : savedSelection.current;
    if (bot.appRef) { const next = selectApp(draft, range.start, range.end, bot.appRef); pendingSelection.current = { start: range.start, end: range.start }; setCaret(null); onChange(next); return; }
    const next = insertMention(draft, range.start, range.end, bot);
    const at = range.start + bot.name.length + 2;
    pendingSelection.current = { start: at, end: at };
    setCaret(null);
    onChange(next);
  };
  useImperativeHandle(inputRef, () => ({
    focus: () => editor.current?.focus(),
    setSelectionRange: (start, end) => {
      if (editor.current) setSelection(editor.current, start, end);
      savedSelection.current = { start, end };
    },
    insertBot: choose,
  }));

  useLayoutEffect(() => {
    const el = editor.current;
    if (!el || composingRef.current) return;
    const current = { ...readDraft(el), ...(draft.appRefs ? { appRefs: draft.appRefs } : {}) };
    if (JSON.stringify(current) !== JSON.stringify(draft)) {
      const restore = pendingSelection.current || (document.activeElement === el ? selectionOffsets(el) : null);
      const fragment = document.createDocumentFragment();
      let offset = 0;
      for (const m of draft.mentions) {
        fragment.append(document.createTextNode(draft.text.slice(offset, m.start)));
        const token = document.createElement("span");
        token.className = "inline-bot-mention";
        token.contentEditable = "false";
        token.dataset.botId = m.botId;
        token.dataset.mentionText = draft.text.slice(m.start, m.end);
        const bot = bots.find((b) => b.id === m.botId);
        token.title = bot ? `${mentionLabel(bot, bots)} · ${engineLabel(bot.engine, t)}` : t("Bot unavailable");
        if (bot) {
          token.style.color = color(bot);
          // Only application-rendered SVG is inserted; message and Bot names use text nodes.
          token.innerHTML = renderToStaticMarkup(<>{avatar(bot, 16)}</>);
        }
        token.append(document.createTextNode(bot ? mentionLabel(bot, bots) : token.dataset.mentionText));
        fragment.append(token);
        offset = m.end;
      }
      fragment.append(document.createTextNode(draft.text.slice(offset)));
      el.replaceChildren(fragment);
      if (restore) {
        el.focus();
        setSelection(el, restore.start, restore.end);
        savedSelection.current = restore;
      }
    }
    // A trailing newline needs a visual line for Chromium to keep the caret after it.
    const tail = el.querySelector("[data-editor-tail]");
    if (draft.text.endsWith("\n") && !tail) {
      const br = document.createElement("br");
      br.dataset.editorTail = "true";
      el.append(br);
    } else if (!draft.text.endsWith("\n")) tail?.remove();
    // Paint ranges without rewriting the editable DOM: native undo, selection and IME survive.
    if (CSS.highlights) {
      const ranges = findWebLinks(draft.text)
        .filter((link) => !draft.mentions.some((m) => link.start < m.end && link.end > m.start))
        .map((link) => draftRange(el, link.start, link.end));
      const highlight = CSS.highlights.get("draft-web-links") || new Highlight();
      linkRanges.current.forEach((range) => highlight.delete(range));
      ranges.forEach((range) => highlight.add(range));
      linkRanges.current = ranges;
      CSS.highlights.set("draft-web-links", highlight);
    }
    pendingSelection.current = null;
  }, [draft, bots, avatar, color, t]);

  useEffect(() => () => {
    const highlight = CSS.highlights?.get("draft-web-links");
    linkRanges.current.forEach((range) => highlight?.delete(range));
  }, []);

  useEffect(() => {
    if (open) list.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [open, index]);

  const sync = () => {
    if (!editor.current || composingRef.current) return;
    onChange({ ...readDraft(editor.current), ...(draft.appRefs ? { appRefs: draft.appRefs } : {}) });
    updateSelection();
  };
  const insertText = (text: string) => {
    const el = editor.current;
    const selection = window.getSelection();
    if (!el || !selection?.rangeCount || !el.contains(selection.anchorNode)) return;
    const range = selection.getRangeAt(0);
    if (!readDraft(el).text) range.selectNodeContents(el);
    range.deleteContents();
    const node = document.createTextNode(text);
    range.insertNode(node);
    range.setStartAfter(node);
    range.collapse(true);
    selection.removeAllRanges();
    selection.addRange(range);
    sync();
  };
  return <>
    <div
      ref={editor}
      id={editorId}
      className="mention-editor"
      contentEditable={!disabled}
      suppressContentEditableWarning
      role="textbox"
      aria-disabled={disabled}
      aria-multiline="true"
      aria-label={label}
      data-placeholder={placeholder}
      data-empty={!draft.text && !composing}
      aria-autocomplete={plain ? undefined : "list"}
      aria-expanded={plain ? undefined : open}
      aria-controls={open ? id : undefined}
      aria-activedescendant={open && candidates.length ? `${id}-${index}` : undefined}
      onInput={sync}
      onSelect={updateSelection}
      onFocus={updateSelection}
      onBlur={() => setCaret(null)}
      onCompositionStart={() => { composingRef.current = true; setComposing(true); }}
      onCompositionEnd={() => { composingRef.current = false; setComposing(false); sync(); }}
      onPaste={(e) => {
        e.preventDefault();
        const images = Array.from(e.clipboardData.files).filter((file) => file.type.startsWith("image/"));
        if (images.length && onPasteImages) onPasteImages(images);
        const text = e.clipboardData.getData("text/plain");
        if (text) insertText(text);
      }}
      onDrop={(e) => e.preventDefault()}
      onKeyDown={(e) => {
        if (e.nativeEvent.isComposing || composingRef.current || e.keyCode === 229) return;
        if (e.key === "Backspace" && !e.altKey && !e.ctrlKey && !e.metaKey && draft.mentions.length) {
          const el = e.currentTarget;
          const selection = selectionOffsets(el);
          if (selection && selection.start === selection.end) {
            const at = selection.start;
            const token = draft.mentions.find((m) => m.end === at ||
              (m.end + 1 === at && draft.text[m.end] === " "));
            // Include the separator inserted with the mention. Let Chromium
            // perform the deletion so undo restores the Bot identity as well.
            if (token) setSelection(el, token.start, at);
          }
        }
        if (open && e.key === "Escape") { e.preventDefault(); setCaret(null); return; }
        if (open && candidates.length && !e.shiftKey) {
          if (e.key === "ArrowDown" || e.key === "ArrowUp") {
            e.preventDefault();
            setActive((index + (e.key === "ArrowDown" ? 1 : -1) + candidates.length) % candidates.length);
            return;
          }
          if (e.key === "Enter" || e.key === "Tab") { e.preventDefault(); choose(candidates[index]); return; }
        }
        if (e.key === "Tab" && !e.shiftKey && !e.altKey && !e.ctrlKey && !e.metaKey) {
          e.preventDefault();
          // Use the browser's editing command so Tab participates in native undo.
          document.execCommand("insertText", false, "\t");
          return;
        }
        if (e.key === "Enter") {
          e.preventDefault();
          if (e.shiftKey) insertText("\n");
          else { setCaret(null); onSend(); }
        }
      }}
    />
    {open && <div className="bot-mention-menu" id={id} role="listbox" aria-label={t("Apps")} ref={list}>
      {candidates.length ? candidates.map((bot, i) => (
        <button key={bot.id} id={`${id}-${i}`} type="button" role="option" aria-selected={i === index} tabIndex={-1}
          onMouseDown={(e) => e.preventDefault()} onMouseEnter={() => setActive(i)} onClick={() => choose(bot)}
          title={bot.appRef ? t("Selected for this message only; access still requires permission.") : `${mentionLabel(bot, bots)} · ${engineLabel(bot.engine, t)}${bot.role ? ` · ${bot.role}` : ""}`}
        >
          {bot.appRef ? <AppIcon app={bot.appRef.appId} size={16} /> : avatar(bot, 16)}<span>{bot.appRef ? bot.name : mentionLabel(bot, bots)}</span><small>{t(bot.appRef ? "Apps" : "Bot")}</small>
        </button>
      )) : <p>{t("No matching Bots")}</p>}
    </div>}
  </>;
}

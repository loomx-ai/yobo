import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ReactNode } from "react";
import { createPortal } from "react-dom";
import Markdown from "react-markdown";
import type { Components } from "react-markdown";
import type { Element, Root, RootContent } from "hast";
import type { Plugin } from "unified";
import { ArrowUpRight, Globe } from "lucide-react";
import { CopyButton } from "../../../components/copy-button";
import { useT } from "../../../i18n";
import { messageMarkdownPlugins, webURL } from "./web-links";
import { loadLinkPreview } from "./link-preview";
import type { LinkPreview } from "../../../../../shared/schema";

declare module "hast" {
  interface ElementData { chatTableSource?: string }
}

// Keep one Markdown document so references and footnotes work across cards.
const rehypeChatTables: Plugin<[], Root> = () => (tree, file) => {
  const blocks: RootContent[] = [];
  let prose: Element | undefined;
  for (const node of tree.children) {
    if (node.type === "element" && node.tagName === "table") {
      const { start, end } = node.position ?? {};
      if (start?.offset !== undefined && end?.offset !== undefined) {
        node.data = { ...node.data, chatTableSource: String(file.value).slice(start.offset, end.offset) };
      }
      blocks.push(node);
      prose = undefined;
    } else {
      if (!prose) {
        if (node.type === "text" && !node.value.trim()) continue;
        prose = { type: "element", tagName: "div", properties: { className: ["message-body", "chat-prose"] }, children: [] };
        blocks.push(prose);
      }
      if (node.type !== "doctype") prose.children.push(node);
    }
  }
  tree.children = blocks;
};

export function WebMarkdown({ children, preview = true, showImages = true, onTableCopyError }: {
  children: string;
  preview?: boolean;
  showImages?: boolean;
  onTableCopyError?: () => void;
}) {
  const t = useT();
  const prefix = `yobo-note-${useId()}-`;
  // Stable component identities keep an open preview mounted while a reply streams.
  const components = useMemo<Components>(() => ({
    a: ({ node, children, href, ...props }) => {
      const isReference = node?.properties.dataFootnoteRef === true;
      const isBacklink = node?.properties.dataFootnoteBackref !== undefined;
      if ((isReference || isBacklink) && href?.startsWith(`#${prefix}`))
        return <a {...props} href={href} aria-describedby={isReference ? prefix + "label" : undefined}>{children}</a>;
      const url = href && webURL(href);
      if (!url) return <span>{children}</span>;
      return <WebLink href={url} preview={preview}>{children}</WebLink>;
    },
    h2: ({ node: _node, id, ...props }) => <h2 {...props} id={id === "footnote-label" ? prefix + "label" : id} />,
    table: ({ node, ...props }) => {
      const source = node?.data?.chatTableSource;
      if (typeof source !== "string" || !onTableCopyError) return <div className="message-table-scroll"><table {...props} /></div>;
      return <ChatTable source={source} onCopyError={onTableCopyError} {...props} />;
    },
    // Opening a local file should not fetch the images embedded in it.
    ...(!showImages && { img: ({ alt }) => alt ? <span>{alt}</span> : null }),
  }), [prefix, preview, showImages, onTableCopyError]);
  return <Markdown remarkPlugins={messageMarkdownPlugins} rehypePlugins={onTableCopyError ? [rehypeChatTables] : undefined} components={components} remarkRehypeOptions={{
    clobberPrefix: prefix,
    footnoteLabel: t("Footnotes"),
    footnoteBackLabel: (index, repeat) => t("Back to reference {number}", { number: repeat > 1 ? `${index + 1}-${repeat}` : index + 1 }),
  }}>{children}</Markdown>;
}

function ChatTable({ source, onCopyError, ...props }: React.ComponentPropsWithoutRef<"table"> & { source: string; onCopyError: () => void }) {
  const t = useT();
  const tableRef = useRef<HTMLTableElement>(null);
  useLayoutEffect(() => {
    const table = tableRef.current;
    const header = table?.tHead;
    const card = table?.closest<HTMLElement>(".chat-table-card");
    if (!table || !header || !card) return;

    // Measure the range only on resize; the browser tracks the scroll position.
    const measure = () => {
      const { top, height } = table.getBoundingClientRect();
      const start = top - card.getBoundingClientRect().top;
      const travel = Math.max(0, height - header.getBoundingClientRect().height);
      card.style.setProperty("--table-header-start", `${start}px`);
      card.style.setProperty("--table-header-travel", `${travel}px`);
    };
    const resize = new ResizeObserver(measure);
    resize.observe(card);
    resize.observe(table);
    resize.observe(header);
    measure();
    return () => resize.disconnect();
  }, []);
  return <div className="chat-table-card">
    <div className="chat-table-actions"><CopyButton compact className="icon-button" text={source} label={t("Copy contents")} onError={onCopyError} /></div>
    <div className="message-table-scroll" tabIndex={0}><table {...props} ref={tableRef} /></div>
  </div>;
}

function WebsiteIcon({ href, iconUrl }: { href: string; iconUrl?: string }) {
  const [failed, setFailed] = useState<Set<string>>(() => new Set());
  const [loaded, setLoaded] = useState<string | null>(null);
  const declared = iconUrl && webURL(iconUrl);
  const sources = [...new Set([declared, `${new URL(href).origin}/favicon.ico`])]
    .filter((url): url is string => !!url && url.startsWith("https://"));
  const source = sources.find((url) => !failed.has(url));
  // Prefer the page's declared icon (including its CDN); the root favicon is a fallback.
  // Opacity leaves visibility inherited from the hover card. A loaded favicon replaces
  // the globe so transparent areas in the site's logo don't show a second icon.
  return <span className="website-icon">
    <Globe size={15} aria-hidden="true" style={{ opacity: source && loaded === source ? 0 : 1 }} />
    {source && <img key={source} src={source} alt="" loading="lazy" referrerPolicy="no-referrer" style={{ opacity: loaded === source ? 1 : 0 }} onLoad={() => setLoaded(source)} onError={() => setFailed((previous) => new Set([...previous, source]))} />}
  </span>;
}

function LinkCard({ href }: { href: string }) {
  const [details, setDetails] = useState<{ href: string; page: LinkPreview } | null>(null);
  useEffect(() => {
    let current = true;
    void loadLinkPreview(href).then((page) => { if (current) setDetails({ href, page }); });
    return () => { current = false; };
  }, [href]);
  const page = details?.href === href ? details.page : null;
  return <a className="message-link-card" href={href} target="_blank" rel="noopener noreferrer">
    <span className="message-link-card-header"><WebsiteIcon key={href} href={href} iconUrl={page?.iconUrl} /><span>{new URL(href).host}</span><ArrowUpRight size={14} aria-hidden="true" /></span>
    {page?.title && <strong className="message-link-title">{page.title}</strong>}
    {page?.description && <span className="message-link-description">{page.description}</span>}
  </a>;
}

let activePreview: { id: string; close: () => void } | null = null;

function usePreviewToggle() {
  const id = useId();
  const popup = useRef<HTMLDivElement>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [open, setOpen] = useState(false);
  const cancelClose = useCallback(() => { if (timer.current) clearTimeout(timer.current); }, []);
  const close = useCallback(() => { cancelClose(); setOpen(false); if (activePreview?.id === id) activePreview = null; }, [cancelClose, id]);
  const show = useCallback(() => {
    if (activePreview?.id !== id) activePreview?.close();
    activePreview = { id, close };
    cancelClose(); setOpen(true);
  }, [cancelClose, close, id]);
  const hide = useCallback(() => { cancelClose(); timer.current = setTimeout(close, 120); }, [cancelClose, close]);
  useEffect(() => () => { cancelClose(); if (activePreview?.id === id) activePreview = null; }, [cancelClose, id]);
  const onKeyDown = (event: React.KeyboardEvent) => { if (event.key === "Escape") { activePreview?.close(); close(); event.stopPropagation(); } };
  return { open, show, hide, close, onKeyDown, popup };
}

function PreviewPopup({ anchor, toggle, children }: {
  anchor: HTMLElement; toggle: ReturnType<typeof usePreviewToggle>; children: ReactNode;
}) {
  const popup = toggle.popup;
  const [position, setPosition] = useState<{ left: number; edge: number; above: boolean } | null>(null);
  useLayoutEffect(() => {
    const element = popup.current;
    if (!element) return;
    const link = anchor.getBoundingClientRect();
    const aboveSpace = Math.max(0, link.top - 12);
    const belowSpace = Math.max(0, window.innerHeight - link.bottom - 12);
    // Choose a side using the full card height, including two title and three description lines.
    const above = aboveSpace >= Math.min(152, belowSpace);
    element.style.maxHeight = `${Math.min(400, above ? aboveSpace : belowSpace)}px`;
    const left = Math.max(12, Math.min(link.left, window.innerWidth - element.getBoundingClientRect().width - 12));
    const edge = above ? window.innerHeight - link.top : link.bottom;
    setPosition({ left, edge, above });

    const onScroll = (event: Event) => { if (!popup.current?.contains(event.target as Node)) toggle.close(); };
    window.addEventListener("scroll", onScroll, true);
    window.addEventListener("resize", toggle.close);
    return () => { window.removeEventListener("scroll", onScroll, true); window.removeEventListener("resize", toggle.close); };
  }, [anchor, popup, toggle.close]);
  const style = { left: position?.left ?? 0, ...(position?.above ? { bottom: position.edge } : { top: position?.edge ?? 0 }) };
  return createPortal(<div ref={popup} className="web-link-preview" data-above={position?.above || undefined} style={{ ...style, visibility: position ? "visible" : "hidden" }} onPointerEnter={toggle.show} onPointerLeave={toggle.hide} onFocus={toggle.show} onBlur={toggle.hide} onKeyDown={toggle.onKeyDown}>
    {children}
  </div>, document.body);
}

export function WebLink({ href, preview, children }: { href: string; preview: boolean; children: ReactNode }) {
  return preview ? <HoverWebLink href={href}>{children}</HoverWebLink>
    : <a href={href} target="_blank" rel="noopener noreferrer">{children}</a>;
}

function HoverWebLink({ href, children }: { href: string; children: ReactNode }) {
  const anchor = useRef<HTMLAnchorElement>(null);
  const toggle = usePreviewToggle();
  return <>
    <a ref={anchor} href={href} target="_blank" rel="noopener noreferrer" onPointerEnter={toggle.show} onPointerLeave={toggle.hide} onFocus={toggle.show} onBlur={toggle.hide} onKeyDown={toggle.onKeyDown}>{children}</a>
    {toggle.open && anchor.current && <PreviewPopup anchor={anchor.current} toggle={toggle}>
      <LinkCard href={href} />
    </PreviewPopup>}
  </>;
}

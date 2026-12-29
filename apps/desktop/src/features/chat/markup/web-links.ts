import { LinkifyIt } from "linkify-it";
import { unified } from "unified";
import remarkParse from "remark-parse";
import type { Root, RootContent, Link } from "mdast";
import { remarkMessageGfm } from "./markdown-gfm.ts";

const bareDomainSuffixes = new Set([
  "com", "org", "net", "edu", "gov", "info", "io", "co", "dev", "cloud", "tech", "online", "site", "xyz",
  "cn", "hk", "tw", "jp", "kr", "sg", "uk", "de", "fr", "eu", "au", "ca",
]);
const linkify = new LinkifyIt({ fuzzyLink: true, fuzzyEmail: false }).tlds([...bareDomainSuffixes]);

function parseWebURL(value: string): URL | null {
  try {
    const url = new URL(value.startsWith("//") ? `https:${value}` : value);
    return ["https:", "http:"].includes(url.protocol) && !url.username && !url.password ? url : null;
  } catch { return null; }
}

export function webURL(value: string): string | null {
  return parseWebURL(value)?.href ?? null;
}

export function findWebLinks(text: string) {
  return (linkify.match(text) || []).flatMap((match) => {
    if (text[match.lastIndex] === "@") return [];
    const bare = match.schema === "";
    if (bare && (text[match.index - 1] === "\\" || text[match.lastIndex] === "\\")) return [];
    // Chinese prose often touches an ASCII hostname without a space.
    const prefix = bare ? match.raw.match(/^\p{Script=Han}+(?=[a-z0-9-]+\.)/iu)?.[0].length || 0 : 0;
    const raw = match.raw.slice(prefix);
    const url = parseWebURL(bare ? `https://${raw}` : match.url);
    if (!url) return [];
    // linkify-it also matches encoded suffixes outside its configured list.
    if (bare && !bareDomainSuffixes.has(url.hostname.replace(/\.$/, "").split(".").at(-1) ?? "")) return [];
    return [{ start: match.index + prefix, end: match.lastIndex, text: raw, href: url.href }];
  });
}

// Transform text nodes only: existing Markdown links, images and code stay intact.
function remarkWebLinks() {
  return (tree: Root) => {
    const visit = (parent: Root | RootContent) => {
      if (!("children" in parent) || parent.type === "link" || parent.type === "linkReference") return;
      const children: RootContent[] = [];
      for (const child of parent.children) {
        if (child.type !== "text") { visit(child); children.push(child); continue; }
        let offset = 0;
        for (const match of findWebLinks(child.value)) {
          if (match.start > offset) children.push({ type: "text", value: child.value.slice(offset, match.start) });
          children.push({ type: "link", url: match.href, children: [{ type: "text", value: match.text }] } satisfies Link);
          offset = match.end;
        }
        if (offset < child.value.length) children.push({ type: "text", value: child.value.slice(offset) });
      }
      // The replacements preserve the parent's phrasing/block content categories.
      parent.children = children as typeof parent.children;
    };
    visit(tree);
  };
}

export const messageMarkdownPlugins = [remarkMessageGfm, remarkWebLinks];
const parser = unified().use(remarkParse).use(messageMarkdownPlugins);

export function hasMessageTable(text: string) {
  return text.includes("|") && parser.parse(text).children.some((node) => node.type === "table");
}

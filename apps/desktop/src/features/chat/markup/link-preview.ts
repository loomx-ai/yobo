import { api } from "../../../../../shared/api";
import type { LinkPreview } from "../../../../../shared/schema";

const previews = new Map<string, { expires: number; result: Promise<LinkPreview> }>();

export function loadLinkPreview(href: string): Promise<LinkPreview> {
  const url = new URL(href);
  url.hash = "";
  const key = url.href;
  const cached = previews.get(key);
  if (cached && cached.expires > Date.now()) return cached.result;
  if (previews.size >= 256) previews.delete(previews.keys().next().value!);
  const entry = { expires: Date.now() + 10 * 60_000, result: Promise.resolve<LinkPreview>({ url: key }) };
  entry.result = api<LinkPreview>("/link-preview", { url: key }).then((data) => {
    if (!data.title && !data.description && !data.iconUrl) entry.expires = Date.now() + 60_000;
    return data;
  }).catch(() => {
    entry.expires = Date.now() + 60_000;
    return { url: key };
  });
  previews.set(key, entry);
  return entry.result;
}

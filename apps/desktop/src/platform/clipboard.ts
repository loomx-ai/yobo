import { getDesktop } from "./desktop.ts";

export async function copyText(text: string) {
  const desktop = getDesktop();
  if (desktop?.copyText) await desktop.copyText(text);
  else await navigator.clipboard.writeText(text);
}

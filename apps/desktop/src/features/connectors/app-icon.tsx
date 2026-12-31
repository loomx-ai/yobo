import { useState } from "react";
import { FileText, Monitor, Plug } from "lucide-react";
import atlas from "./icon-atlas.json";
import artwork from "./connector-artwork.webp";

function httpsIcon(value?: string) {
  if (!value) return;
  try {
    const url = new URL(value);
    if (url.protocol === "https:" && !url.username && !url.password) return url.href;
  } catch {}
}

function Artwork({ app, iconUrl, size }: { app: string; iconUrl?: string; size: number }) {
  const [localFailed, setLocalFailed] = useState(false);
  const [remoteFailed, setRemoteFailed] = useState(false);
  if (app === "this-mac") return <Monitor size={size} />;
  if (app === "yobo-writing") return <FileText size={size} />;
  const id = app === "126" || app === "163" ? "netease_mail" : app === "dingtalk-personal" ? "dingtalk_bot" : app;
  const cell = (atlas.cells as Record<string, number[]>)[id];
  if (Array.isArray(cell) && !localFailed) {
    const tile = (x: number, y: number, className?: string) =>
      <svg width={size} height={size} viewBox={`${x} ${y} ${atlas.size} ${atlas.size}`} overflow="hidden" className={className}>
        <image href={artwork} width={atlas.width} height={atlas.height} onError={() => setLocalFailed(true)} />
      </svg>;
    return cell.length === 4 ? <>{tile(cell[0], cell[1], "connector-icon-light")}{tile(cell[2], cell[3], "connector-icon-dark")}</> : tile(cell[0], cell[1]);
  }
  const remote = httpsIcon(iconUrl);
  if (remote && !remoteFailed) {
    return <img src={remote} alt="" width={size} height={size} loading="lazy" referrerPolicy="no-referrer" onError={() => setRemoteFailed(true)} />;
  }
  return <Plug size={size} />;
}

export function AppIcon({ app, iconUrl, size = 22 }: { app: string; iconUrl?: string; size?: number }) {
  return <span className="connector-icon" aria-hidden="true"><Artwork key={JSON.stringify([app, iconUrl])} app={app} iconUrl={iconUrl} size={size} /></span>;
}

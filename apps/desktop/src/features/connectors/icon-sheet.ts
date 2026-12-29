import atlas from "./icon-atlas.json";

const palette = ["#176864", "#6a45b4", "#225c9d", "#9f3f54", "#905522", "#385775"];

export function iconImage(id: string, left: number, top: number) {
  const initials = id.replace(/[^a-z0-9]/gi, "").slice(0, 2).toUpperCase();
  const color = palette[id.charCodeAt(0) % palette.length];
  const tile = `<svg xmlns="http://www.w3.org/2000/svg" width="48" height="48">
    <rect width="48" height="48" rx="12" fill="${color}"/>
    <text x="24" y="32" text-anchor="middle" font-family="sans-serif" font-size="22" font-weight="600" fill="white">${initials}</text>
  </svg>`;
  return { href: `data:image/svg+xml,${encodeURIComponent(tile)}`, x: left, y: top, width: atlas.size, height: atlas.size };
}

export function nativeImage(engine: string) {
  return engine === "codex" || engine === "antigravity";
}

export function defaultAvatarAgent(current: string, available: string[]) {
  if (nativeImage(current) && available.includes(current)) return current;
  return ["codex", "antigravity", current].find((engine) => available.includes(engine)) ?? available[0] ?? "";
}

export const center = { x: 0, y: 0, zoom: 1 };
export type Crop = typeof center;

export function constrain(image: HTMLImageElement, crop: Crop) {
  const scale = crop.zoom / Math.min(image.naturalWidth, image.naturalHeight);
  const clamp = (offset: number, length: number) => {
    const bound = (length * scale - 1) / 2;
    return Math.max(-bound, Math.min(bound, offset));
  };
  return { x: clamp(crop.x, image.naturalWidth), y: clamp(crop.y, image.naturalHeight), zoom: crop.zoom };
}

export function paint(canvas: HTMLCanvasElement, image: HTMLImageElement, crop: Crop) {
  const ctx = canvas.getContext("2d")!;
  const side = Math.min(image.naturalWidth, image.naturalHeight) / crop.zoom;
  ctx.clearRect(0, 0, 512, 512);
  ctx.imageSmoothingQuality = "high";
  ctx.drawImage(image, (image.naturalWidth - side) / 2 - crop.x * side,
    (image.naturalHeight - side) / 2 - crop.y * side, side, side, 0, 0, 512, 512);
}

export function encodeAvatar(image: HTMLImageElement, crop = center) {
  const canvas = document.createElement("canvas");
  canvas.width = canvas.height = 512;
  paint(canvas, image, crop);
  const ctx = canvas.getContext("2d")!;
  const pixels = ctx.getImageData(0, 0, 512, 512).data;
  if (!pixels.some((v, i) => i % 4 === 3 && v > 0)) throw Error("Empty avatar");
  for (const quality of [0.92, 0.82, 0.68, 0.5, 0.32, 0.16, 0.06]) {
    const value = canvas.toDataURL("image/webp", quality);
    const prefix = "data:image/webp;base64,";
    if (value.startsWith(prefix) && value.length - prefix.length <= 4 * Math.floor(40 * 1024 / 3)) return value;
  }
  throw Error("Avatar too large");
}

export async function decodeAvatar(src: string) {
  const image = new Image();
  image.src = src;
  await image.decode();
  if (!image.naturalWidth || !image.naturalHeight || image.naturalWidth * image.naturalHeight > 50_000_000) throw Error("Invalid image");
  return image;
}

export async function openAvatar(file: File) {
  if (file.size > 12 * 1024 * 1024 || !["image/png", "image/jpeg", "image/webp"].includes(file.type)) throw Error("Invalid image");
  const src = await new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = reject;
    reader.readAsDataURL(file);
  });
  return decodeAvatar(src);
}

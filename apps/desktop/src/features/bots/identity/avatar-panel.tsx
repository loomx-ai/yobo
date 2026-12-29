import { useLayoutEffect, useRef, useState } from "react";
import { ArrowLeft, ImagePlus, RotateCcw, Sparkles, X, ZoomIn, ZoomOut } from "lucide-react";
import { IconButton } from "../../../components/icon-button";
import { useErrorT, useT } from "../../../i18n";
import { AvatarColors } from "./avatar";
import type { AvatarChange, AvatarEditorProps } from "./avatar-editor";
import { AvatarGenerator } from "./avatar-generator";
import { center, constrain, encodeAvatar, openAvatar, paint, type Crop } from "./avatar-image";

export default function AvatarPanel({ bot, source, inForm, onSave, close }: AvatarEditorProps & { close: () => void }) {
  const t = useT();
  const errorT = useErrorT();
  const file = useRef<HTMLInputElement>(null);
  const [image, setImage] = useState<HTMLImageElement>();
  const [generate, setGenerate] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const save = async (change: AvatarChange) => {
    setBusy(true);
    setError("");
    try {
      await onSave(change);
      if ("avatar" in change) close();
    } catch (err) {
      setError(errorT((err as Error).message));
    } finally {
      setBusy(false);
    }
  };
  const choose = () => file.current?.click();
  const unavailable = Array.isArray(source) && !source.length;
  return <>
    <header>
      {(image || generate) && <IconButton icon={ArrowLeft} label={t("Back")} disabled={busy}
        onClick={() => { setImage(undefined); setGenerate(false); setError(""); }} />}
      <strong>{generate ? t("Generate avatar") : image ? t("Crop avatar") : t("Edit avatar")}</strong>
      <IconButton icon={X} label={t("Close avatar editor")} onClick={close} />
    </header>
    <input ref={file} type="file" hidden accept="image/png,image/jpeg,image/webp" onChange={async (e) => {
      const selected = e.target.files?.[0];
      if (!selected) return;
      e.target.value = "";
      setError("");
      setBusy(true);
      try { setImage(await openAvatar(selected)); }
      catch { setError(t("Choose a PNG, JPEG or WebP up to 12 MB.")); }
      finally { setBusy(false); }
    }} />
    {image ? <AvatarCrop image={image} busy={busy} choose={choose}
      onUse={(crop) => {
        try { void save({ avatar: encodeAvatar(image, crop) }); }
        catch { setError(t("Unable to use this image. Try another one.")); }
      }} />
      : generate ? <AvatarGenerator bot={bot} source={source} saving={busy} onUse={(avatar) => void save({ avatar })} />
      : <>
        {!inForm && !bot.avatar && <AvatarColors value={bot.color ?? ""} disabled={busy}
          onChange={(color) => { if (color !== bot.color) void save({ color }); }} />}
        <div className="avatar-actions">
          <button type="button" className="secondary" disabled={busy} onClick={choose}>
            <ImagePlus size={16} />{t("Upload image")}
          </button>
          <button type="button" className="secondary" disabled={busy || unavailable}
            title={unavailable ? t("No Agent is ready on this device.") : undefined}
            onClick={() => { setError(""); setGenerate(true); }}>
            <Sparkles size={16} />{t("Generate with AI")}
          </button>
        </div>
        {bot.avatar && <div className="avatar-actions">
          <button type="button" className="avatar-link" disabled={busy} onClick={() => void save({ avatar: "" })}>
            <RotateCcw size={14} />{t("Restore default avatar")}
          </button>
        </div>}
      </>}
    {error && <p className="error-text" role="alert">{error}</p>}
  </>;
}

function AvatarCrop({ image, busy, choose, onUse }: {
  image: HTMLImageElement; busy: boolean; choose: () => void; onUse: (crop: Crop) => void;
}) {
  const t = useT();
  const canvas = useRef<HTMLCanvasElement>(null);
  const drag = useRef<{ x: number; y: number; start: Crop } | null>(null);
  const [crop, setCrop] = useState(center);
  useLayoutEffect(() => { setCrop(center); }, [image]);
  useLayoutEffect(() => paint(canvas.current!, image, crop), [image, crop]);
  return <>
    <canvas ref={canvas} className="avatar-crop" width={512} height={512} tabIndex={0}
      aria-label={t("Drag or use arrow keys to move the image")}
      onPointerDown={(e) => {
        e.currentTarget.setPointerCapture(e.pointerId);
        drag.current = { x: e.clientX, y: e.clientY, start: crop };
      }}
      onLostPointerCapture={() => { drag.current = null; }}
      onPointerMove={(e) => {
        const pos = drag.current;
        if (!pos || !e.currentTarget.hasPointerCapture(e.pointerId)) return;
        const size = e.currentTarget.clientWidth;
        setCrop(constrain(image, { ...pos.start, x: pos.start.x + (e.clientX - pos.x) / size, y: pos.start.y + (e.clientY - pos.y) / size }));
      }}
      onKeyDown={(e) => {
        const move: Record<string, number[]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };
        if (!move[e.key]) return;
        e.preventDefault();
        const [dx, dy] = move[e.key];
        setCrop(constrain(image, { ...crop, x: crop.x + dx / 40, y: crop.y + dy / 40 }));
      }} />
    <div className="avatar-zoom">
      <ZoomOut size={16} />
      <input type="range" min={1} max={4} step={0.01} value={crop.zoom} aria-label={t("Zoom")}
        onChange={(e) => {
          const zoom = Number(e.target.value);
          setCrop(constrain(image, { zoom, x: crop.x * zoom / crop.zoom, y: crop.y * zoom / crop.zoom }));
        }} />
      <ZoomIn size={16} />
    </div>
    <div className="avatar-actions">
      <button className="secondary" type="button" disabled={busy} onClick={choose}>{t("Choose another")}</button>
      <button className="primary" type="button" disabled={busy} onClick={() => onUse(crop)}>{t("Use avatar")}</button>
    </div>
  </>;
}

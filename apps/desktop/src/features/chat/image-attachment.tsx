import { useEffect, useEffectEvent, useRef, useState } from "react";
import { ChevronLeft, ChevronRight, Download, FileText, LoaderCircle, X } from "lucide-react";
import type { FileRecord } from "../../../../shared/schema";
import { Modal } from "../../components/modal";
import { useT } from "../../i18n";

const imageTypes: Partial<Record<string, string>> = {
  ".png": "image/png",
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".gif": "image/gif",
  ".webp": "image/webp",
  ".avif": "image/avif",
  ".bmp": "image/bmp",
  ".ico": "image/x-icon",
  ".svg": "image/svg+xml",
};

export function imageAttachmentType(name: string) {
  const extensionAt = name.lastIndexOf(".");
  return extensionAt >= 0 ? imageTypes[name.slice(extensionAt).toLowerCase()] : undefined;
}

export function isImageAttachment(file: { name: string }) {
  return !!imageAttachmentType(file.name);
}

type PreviewFile<Source> = { name: string; source: Source; version?: string };
type LoadImage<Source> = (source: Source, signal: AbortSignal) => Blob | Promise<Blob>;

async function loadLocalImage(id: string, signal: AbortSignal) {
  // Image elements cannot send the local service's bearer token.
  const response = await fetch("/v1/files/" + encodeURIComponent(id), {
    headers: { Authorization: `Bearer ${sessionStorage.getItem("yobo-token") || ""}` },
    signal,
  });
  if (!response.ok) throw Error(response.statusText);
  return response.blob();
}

function useAttachmentImage<Source>({ source, version }: PreviewFile<Source>, load: LoadImage<Source>, enabled: boolean) {
  const [url, setUrl] = useState("");
  const [failed, setFailed] = useState(false);
  const identity = version ?? source;
  const read = useEffectEvent((signal: AbortSignal) => load(source, signal));
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    let objectUrl = "";
    setUrl("");
    setFailed(false);
    const show = async () => {
      const blob = await read(controller.signal);
      if (controller.signal.aborted) return;
      objectUrl = URL.createObjectURL(blob);
      setUrl(objectUrl);
    };
    void show().catch(() => { if (!controller.signal.aborted) setFailed(true); });
    return () => {
      controller.abort();
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [identity, load, enabled]);
  return { url, failed, onError: () => setFailed(true) };
}

type AttachmentImage = ReturnType<typeof useAttachmentImage>;

function GalleryImage<Source>({ file, load, thumbnail }: {
  file: PreviewFile<Source>;
  load: LoadImage<Source>;
  thumbnail?: AttachmentImage;
}) {
  const t = useT();
  const fullImage = useAttachmentImage(file, load, !thumbnail);
  const { url, failed, onError } = thumbnail ?? fullImage;
  return <div className="image-gallery-content" aria-busy={!url && !failed}>
    {failed ? <p role="alert">{t("Image preview unavailable")}</p>
      : url ? <img src={url} alt={file.name} onError={onError} /> : <LoaderCircle className="spin" size={24} aria-hidden="true" />}
  </div>;
}

function ImageGallery<Source>({ files, initialIndex, thumbnail, load, onDownload, onClose }: {
  files: PreviewFile<Source>[];
  initialIndex: number;
  thumbnail: { source: Source; image: AttachmentImage };
  load: LoadImage<Source>;
  onDownload?: (source: Source) => void;
  onClose: () => void;
}) {
  const t = useT();
  const [selected, setSelected] = useState(initialIndex);
  const index = Math.min(selected, files.length - 1);
  const file = files[index];
  const openingImage = file.source === thumbnail.source && !thumbnail.image.failed ? thumbnail.image : undefined;
  useEffect(() => {
    const navigate = (event: KeyboardEvent) => {
      const next = event.key === "ArrowLeft" ? index - 1 : event.key === "ArrowRight" ? index + 1 : -1;
      if (next < 0 || next >= files.length) return;
      event.preventDefault();
      setSelected(next);
    };
    window.addEventListener("keydown", navigate);
    return () => window.removeEventListener("keydown", navigate);
  }, [files.length, index]);
  return <Modal title={file.name} wide headerless onClose={onClose}>
    <button type="button" className="image-gallery-control image-gallery-close" aria-label={t("Close")} onClick={onClose}><X size={20} /></button>
    {onDownload && <button type="button" className="image-gallery-control image-gallery-download"
      aria-label={t("Download attachment")} title={t("Download attachment")} onClick={() => onDownload(file.source)}><Download size={18} /></button>}
    <div className="image-attachment-viewer" data-multiple={files.length > 1}
      onClick={(event) => { if (event.target === event.currentTarget) onClose(); }}>
      <div className="image-gallery-stage">
        {index > 0 && <button type="button" className="image-gallery-nav image-gallery-previous" aria-label={t("Previous image")}
          onClick={() => setSelected(index - 1)}><ChevronLeft size={20} /></button>}
        <GalleryImage key={index} file={file} load={load} thumbnail={openingImage} />
        {index < files.length - 1 && <button type="button" className="image-gallery-nav image-gallery-next" aria-label={t("Next image")}
          onClick={() => setSelected(index + 1)}><ChevronRight size={20} /></button>}
      </div>
    </div>
    {files.length > 1 && <p className="image-gallery-count" role="status" aria-label={t("Image {current} of {total}", { current: index + 1, total: files.length })}>{index + 1} / {files.length}</p>}
  </Modal>;
}

export function ImageAttachment({ file, gallery = [file], onRemove }: { file: FileRecord; gallery?: FileRecord[]; onRemove?: () => void }) {
  return <ImagePreview file={{ name: file.name, source: file.id }}
    gallery={gallery.map(({ id, name }) => ({ name, source: id }))} load={loadLocalImage} onRemove={onRemove} />;
}

export function ImagePreview<Source>({ file, gallery, load, lazy = false, onRemove, removeDisabled, onDownload }: {
  file: PreviewFile<Source>;
  gallery: PreviewFile<Source>[];
  load: LoadImage<Source>;
  lazy?: boolean;
  onRemove?: () => void;
  removeDisabled?: boolean;
  onDownload?: (source: Source) => void;
}) {
  const t = useT();
  const trigger = useRef<HTMLButtonElement>(null);
  const [loadRequested, setLoadRequested] = useState(false);
  const [preview, setPreview] = useState(false);
  const image = useAttachmentImage(file, load, !lazy || loadRequested);
  const { url, failed, onError } = image;
  useEffect(() => {
    const button = trigger.current;
    if (!lazy || loadRequested || !button) return;
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) setLoadRequested(true);
    }, { root: button.closest(".transcript"), rootMargin: "120px 0px" });
    observer.observe(button);
    return () => observer.disconnect();
  }, [lazy, loadRequested]);
  const files = preview ? gallery.filter(isImageAttachment) : [];
  const index = files.findIndex((candidate) => candidate.source === file.source);
  return <>
    <div className="image-attachment">
      <button ref={trigger} type="button" className="image-attachment-preview" title={file.name}
        aria-label={t("Open ") + file.name} aria-haspopup="dialog" disabled={!onDownload && (!url || failed)}
        onClick={() => { setLoadRequested(true); setPreview(true); }}>
        {url && !failed ? <img src={url} alt={file.name} onError={onError} />
          : <><FileText size={20} /><span>{file.name}</span></>}
      </button>
      {onRemove && <button type="button" className="image-attachment-remove" aria-label={t("Remove ") + file.name}
        disabled={removeDisabled} onClick={onRemove}><X size={16} /></button>}
    </div>
    {index >= 0 && <ImageGallery files={files} initialIndex={index} thumbnail={{ source: file.source, image }}
      load={load} onDownload={onDownload} onClose={() => setPreview(false)} />}
  </>;
}

import { lazy, Suspense, useId, useRef, useState } from "react";
import { ChevronRight, ExternalLink, FileText, MoreHorizontal } from "lucide-react";
import type { FileRecord } from "../../../../shared/schema";
import { CopyButton } from "../../components/copy-button";
import { useErrorT, useT } from "../../i18n";
import { WebMarkdown } from "../chat/markup/web-links-view";
import type { FilePreview } from "./use-file-preview";

const FileSource = lazy(() => import("./file-source"));

export function FileResults({ artifacts, previewFile }: {
  artifacts: FileRecord[];
  previewFile: (file: FileRecord) => void;
}) {
  const t = useT();
  return artifacts.length ? (
    <ul className="file-list">
      {artifacts.toReversed().map((file) => (
        <li key={file.id}>
          <button type="button" className="file-row" onClick={() => previewFile(file)}>
            <FileText size={16} />
            <span title={file.name}>{file.name}</span>
            <ChevronRight size={14} />
          </button>
        </li>
      ))}
    </ul>
  ) : <p className="file-unavailable">{t("Your files will appear here")}</p>;
}

export function FileActions({ text, onOpen, onError, download = false }: {
  text: string;
  onOpen: () => void;
  onError: (message: string) => void;
  download?: boolean;
}) {
  const t = useT();
  const id = useId();
  const menu = useRef<HTMLDivElement>(null);
  return (
    <>
      <button type="button" className="icon-button file-actions-trigger" popoverTarget={id}
        aria-label={t("File actions")} title={t("File actions")}>
        <MoreHorizontal size={18} />
      </button>
      <div className="floating-menu file-actions" id={id} popover="auto" ref={menu}>
        <button type="button" onClick={() => { menu.current?.hidePopover(); onOpen(); }}>
          <ExternalLink size={16} />
          {t(download ? "Download attachment" : "Open file")}
        </button>
        <CopyButton className="" text={text} label={t("Copy contents")}
          onError={() => onError("Copy failed. Please try again.")} />
      </div>
    </>
  );
}

export function FilePreviewBody({ preview, onOpen, download = false }: {
  preview: FilePreview<{ name: string }>;
  onOpen: () => void;
  download?: boolean;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [rendered, setRendered] = useState(false);
  const [showBefore, setShowBefore] = useState(false);
  if ("error" in preview) {
    return (
      <div className="file-unavailable">
        <p>{errorT(preview.error)}</p>
        <button type="button" className="secondary" onClick={onOpen}>
          <ExternalLink size={14} />
          {t(download ? "Download attachment" : "Open file")}
        </button>
      </div>
    );
  }
  const markdown = /\.(md|markdown)$/i.test(preview.file.name);
  const document = (text: string) => markdown && rendered ? (
    <div className="file-document message-content">
      <WebMarkdown preview={false} showImages={false}>{text}</WebMarkdown>
    </div>
  ) : <FileSource name={preview.file.name} text={text} />;
  return (
    <Suspense fallback={<p className="muted" role="status">{t("Loading…")}</p>}>
      {markdown && <button type="button" className="file-markdown-toggle" onClick={() => setRendered(!rendered)}>
        {t(rendered ? "Show Markdown source" : "Preview Markdown")}
      </button>}
      {preview.before && (
        <details className="file-before" onToggle={(event) => setShowBefore(event.currentTarget.open)}>
          <summary>{t("Before")}</summary>
          {showBefore && document(preview.before)}
        </details>
      )}
      {document(preview.text)}
    </Suspense>
  );
}

import { useId, useState, type ReactNode } from "react";
import { ChevronDown, ChevronUp } from "lucide-react";
import type { FileRecord } from "../../../../../shared/schema";
import { useT } from "../../../i18n";
import { directoryPrefix } from "../../../platform/paths";
import { ImageAttachment, isImageAttachment } from "../image-attachment";

const INITIAL_FILE_COUNT = 3;

export function MessageAttachments<File extends { name: string; workspacePath?: string }>({ files, fileKey, onOpen, renderImage }: {
  files: File[];
  fileKey: (file: File) => string;
  onOpen: (file: File) => void;
  renderImage: (file: File) => ReactNode;
}) {
  const t = useT();
  const listId = useId();
  const [expanded, setExpanded] = useState(false);
  const remaining = files.length - INITIAL_FILE_COUNT;
  if (!files.length) return null;
  return <div className="message-files">
    <ul className="message-file-list" id={listId}>
      {(expanded ? files : files.slice(0, INITIAL_FILE_COUNT)).map((file) => {
        const key = fileKey(file);
        if (isImageAttachment(file)) return <li className="message-file-image" key={key}>{renderImage(file)}</li>;
        const path = file.workspacePath;
        const directory = path && directoryPrefix(path);
        return <li className="message-file-item" key={key}>
          <button type="button" className="message-file-row" title={path || file.name} onClick={() => onOpen(file)}>
            {directory && <span className="message-file-directory">{directory}</span>}
            <span className="message-file-name">{file.name}</span>
          </button>
        </li>;
      })}
    </ul>
    {remaining > 0 && <button type="button" className="message-file-disclosure" aria-expanded={expanded}
      aria-controls={listId} onClick={() => setExpanded(!expanded)}>
      {expanded ? t("Show fewer files") : remaining === 1 ? t("Show 1 more file") : t("Show {count} more files", { count: remaining })}
      {expanded ? <ChevronUp size={14} aria-hidden="true" /> : <ChevronDown size={14} aria-hidden="true" />}
    </button>}
  </div>;
}

export function LocalMessageAttachments({ files, onOpen }: { files: FileRecord[]; onOpen: (file: FileRecord) => void }) {
  return <MessageAttachments files={files} fileKey={(file) => file.id} onOpen={onOpen}
    renderImage={(file) => <ImageAttachment file={file} gallery={files} />} />;
}

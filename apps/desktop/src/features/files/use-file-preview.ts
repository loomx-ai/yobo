import { useCallback, useEffect, useRef, useState } from "react";
import { api } from "../../../../shared/api";
import type { FileRecord } from "../../../../shared/schema";
import { getDesktop, usageAction } from "../../platform/desktop";

export type FilePreview<F extends Pick<FileRecord, "name"> = FileRecord> = { file: F } & ({ text: string; before: string } | { error: string });
export function useFilePreview(onError: (error: string) => void, onPreview: () => void) {
  const request = useRef(0);
  const [preview, setPreview] = useState<FilePreview | null>(null);
  useEffect(
    () => () => {
      request.current++;
    },
    [],
  );
  const clearPreview = useCallback(() => {
    request.current++;
    setPreview(null);
  }, []);
  const previewFile = async (file: FileRecord) => {
    usageAction("feature/preview");
    const id = ++request.current;
    let result: FilePreview;
    try {
      const content = await api<{ text: string; before: string }>("/files/" + file.id + "/preview");
      result = { file, ...content };
    } catch (error) {
      result = { file, error: (error as Error).message };
    }
    if (id !== request.current) return;
    usageAction("error" in result ? "file/preview_failed" : "preview/other");
    setPreview(result);
    onPreview();
  };
  const openFile = async (file: FileRecord) => {
    try {
      const desktop = getDesktop();
      if (desktop) {
        await desktop.openFile(file.id);
        usageAction("file/opened");
      }
      else {
        const link = document.createElement("a");
        link.href = "/v1/files/" + file.id;
        link.download = file.name;
        link.click();
      }
    } catch (error) {
      usageAction("file/open_failed");
      onError((error as Error).message);
    }
  };
  return { preview, clearPreview, previewFile, openFile };
}

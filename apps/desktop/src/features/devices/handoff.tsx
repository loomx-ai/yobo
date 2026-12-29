import { useLayoutEffect, useRef, useState } from "react";
import { SyncError, type DeviceConnection, type HandoffPage, type ReferenceFile } from "../../../../shared/device-sync";
import { useErrorT, useT } from "../../i18n";

type ReferenceMessage = { id: string; role: string; text: string; created?: string; textTruncated?: boolean };
type PreviewPage = HandoffPage & { messages: ReferenceMessage[] };

const referenceErrorText = {
  handoff_already_started: "Work started",
  handoff_result_needs_review: "The previous work may have run before this host was restored. Starting new work could repeat changes or sends.",
  execution_context_changed: "The working context changed. Review it before sending again.",
  data_epoch_changed: "The host was restored. Review the history before sending again.",
  reference_unavailable: "The source host is unavailable.",
  reference_expired: "The history reference expired.",
  access_revoked: "Access has been revoked or is unavailable.",
  file_transfer_busy: "The host is busy transferring files. Try again shortly.",
  file_version_changed: "This attachment version has changed.",
  file_version_missing: "This attachment version is unavailable.",
} as const;

export function useHandoffError() {
  const t = useT();
  const errorT = useErrorT();
  return (error: unknown) => {
    const message = error instanceof Error ? error.message : String(error);
    return Object.hasOwn(referenceErrorText, message)
      ? t(referenceErrorText[message as keyof typeof referenceErrorText])
      : errorT(message);
  };
}

export function HandoffRecoveryReview({ checked, disabled, onChange }: {
  checked: boolean; disabled: boolean; onChange: (checked: boolean) => void;
}) {
  const t = useT();
  return <div className="sync-recovery-review">
    <p>{t("The previous work may have run before this host was restored. Starting new work could repeat changes or sends.")}</p>
    <label className="sync-toggle">
      <input type="checkbox" checked={checked} disabled={disabled}
        onChange={(event) => onChange(event.target.checked)} />
      <span>{t("I understand that starting new work may repeat earlier actions.")}</span>
    </label>
  </div>;
}

export function HandoffPreview({ id, reference, started, needsRecoveryReview, connection, canDownload, canStart, selected, start, openStartedWork }: {
  id: string; reference: boolean; started: boolean; needsRecoveryReview?: boolean; connection?: Pick<DeviceConnection, "json" | "referenceFile">; canDownload: boolean;
  canStart: boolean; selected: boolean; start: () => void; openStartedWork?: () => void;
}) {
  const t = useT();
  const errorText = useHandoffError();
  const [pages, setPages] = useState<PreviewPage[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const request = useRef<AbortController | undefined>(undefined);
  const close = () => {
    request.current?.abort();
    request.current = undefined;
    setPages([]);
    setError("");
    setBusy(false);
  };
  useLayoutEffect(() => {
    close();
    return () => { request.current?.abort(); request.current = undefined; };
  }, [connection, canDownload]);
  const run = (action: (signal: AbortSignal) => Promise<void>) => {
    if (request.current) return;
    const controller = new AbortController();
    request.current = controller;
    setBusy(true);
    setError("");
    void action(controller.signal).catch((err: unknown) => {
      if (controller.signal.aborted) return;
      if (err instanceof SyncError && [403, 410, 503].includes(err.status)) setPages([]);
      setError(errorText(err));
    }).finally(() => {
      if (request.current !== controller) return;
      request.current = undefined;
      setBusy(false);
    });
  };
  const load = (before?: string) => {
    if (!connection) return;
    const path = "/handoffs/" + encodeURIComponent(id) + (before ? "?" + new URLSearchParams({ before }) : "");
    run(async (signal) => {
      const page = await connection.json<HandoffPage>(path, undefined, signal);
      const messages = reference && page.context
        ? page.context.split("\n").map((line) => JSON.parse(line) as ReferenceMessage)
        : [];
      const preview = { ...page, messages };
      if (!signal.aborted) setPages((history) => before ? [preview, ...history] : [preview]);
    });
  };
  const download = (file: ReferenceFile) => {
    if (!connection || !canDownload) return;
    run(async (signal) => {
      const bytes = await connection.referenceFile(id, file, signal);
      if (signal.aborted) return;
      const url = URL.createObjectURL(new Blob([bytes], { type: "application/octet-stream" }));
      const link = document.createElement("a");
      link.href = url;
      link.download = file.name;
      link.click();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    });
  };
  const open = !!connection && pages.length > 0;
  const before = pages[0]?.before;
  return <article className="section-card sync-record" aria-busy={busy}>
    <div className="sync-row">
      <strong>{reference ? t("History reference") : t("Imported history")}</strong>
      {open ? <button className="secondary" type="button" onClick={close}>{t("Close")}</button>
        : <button className="secondary" type="button" disabled={!connection || busy} onClick={() => load()}>{t("View history")}</button>}
    </div>
    {error && <p role="alert">{error}</p>}
    {open && before && <div><button className="secondary" type="button" disabled={busy} onClick={() => load(before)}>{t("Load older messages")}</button></div>}
    {open && !pages.some((page) => page.context) && <p>{t("No messages in the authorized range.")}</p>}
    {open && pages.map((page, index) => reference ? <ol key={page.before ?? index} aria-label={t("History reference")}>
      {page.messages.map((message) => <li key={message.id}>
        <small>{message.role} · {message.created ? new Date(message.created).toLocaleString() : message.id}</small>
        <p>{message.text}</p>
        {message.textTruncated && <small>{t("Message preview shortened.")}</small>}
        {canDownload && page.files?.filter((file) => file.messageId === message.id).map((file) =>
          <button className="secondary" key={file.id} type="button" disabled={busy} onClick={() => download(file)}>{file.name}</button>)}
      </li>)}
    </ol> : <div key={index}>
      <p>{page.context}</p>
      {canDownload && page.files?.map((file) => <button className="secondary" key={file.id} type="button" disabled={busy} onClick={() => download(file)}>{file.name}</button>)}
    </div>)}
    {!started && needsRecoveryReview && <p>{t("Result needs review")}</p>}
    {started ? <>
      <p>{t("Work started")}</p>
      {openStartedWork && <button className="secondary" type="button" onClick={openStartedWork}>{t("Open first message")}</button>}
    </> : <button className="secondary" type="button" aria-pressed={selected} disabled={!connection || !canStart || selected}
      onClick={start}>{t("Start work from this history")}</button>}
  </article>;
}

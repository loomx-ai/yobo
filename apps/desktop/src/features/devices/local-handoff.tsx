import { useEffect, useMemo, useState } from "react";
import { History } from "lucide-react";
import { randomID, readSharedFile, request, SyncError, type Receipt } from "../../../../shared/device-sync";
import { localDeviceFile, localDeviceRequest, nativeCache } from "../../../../shared/device-sync-native";
import { IconButton } from "../../components/icon-button";
import { Modal } from "../../components/modal";
import { useT } from "../../i18n";
import { getDesktop } from "../../platform/desktop";
import { HandoffPreview, HandoffRecoveryReview, useHandoffError } from "./handoff";

type Handoff = { id: string; reference: boolean; started?: Receipt; remoteWorkspaceLabel?: string; recoveryReviewId?: string };
type WorkspaceContext = {
  dataEpoch: string;
  workspaceRef: string;
  workspaceLabel: string;
  executionRevision: number;
};
type LocalHistory = WorkspaceContext & { items: Handoff[] };
type ChosenWorkspace = WorkspaceContext & { path: string };
type StartRequest = {
  commandId: string;
  expectedDataEpoch: string;
  workspaceRef: string;
  workdir?: string;
  executionRevision: number;
  text: string;
  reviewedRecoveryId?: string;
};
type Draft = { text: string; attempt?: StartRequest; workspace?: ChosenWorkspace };
const cacheProfile = "local-handoff";
const lastDraftKey = "handoff-start/last";
const draftKey = (id: string) => `handoff-start/${id}`;

export function DesktopImportedHistory({ conversation, refresh, openMessage }: {
  conversation: string; refresh: () => Promise<unknown>; openMessage: (id: string) => void;
}) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const title = t("Imported history");
  return <>
    <IconButton icon={History} label={title} onClick={() => setOpen(true)} />
    {open && <Modal title={title} onClose={() => setOpen(false)}>
      <ImportedHistory conversation={conversation} refresh={refresh} openMessage={(id) => {
        setOpen(false);
        openMessage(id);
      }} />
    </Modal>}
  </>;
}

function ImportedHistory({ conversation, refresh, openMessage }: {
  conversation: string; refresh: () => Promise<unknown>; openMessage: (id: string) => void;
}) {
  const t = useT();
  const errorText = useHandoffError();
  const [controller] = useState(() => new AbortController());
  const [history, setHistory] = useState<LocalHistory>();
  const [selected, setSelected] = useState("");
  const [reviewed, setReviewed] = useState("");
  const [form, setForm] = useState<Draft>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const prefix = `/conversations/${encodeURIComponent(conversation)}`;
  const signal = controller.signal;
  const connection = useMemo((): Parameters<typeof HandoffPreview>[0]["connection"] => ({
    json: (path, _body, signal) => request(localDeviceRequest(prefix + path, { signal })),
    referenceFile: (id, file, signal) => {
      if (!file.messageId) return localDeviceFile(file.id, file, signal);
      const query = new URLSearchParams({ file: file.id, message: file.messageId, version: file.checksum });
      const path = `${prefix}/handoffs/${encodeURIComponent(id)}?${query}`;
      return readSharedFile(file, (range) => localDeviceRequest(path, { signal, headers: range ? { Range: range } : undefined }), signal);
    },
  }), [prefix]);
  const read = () => request<LocalHistory>(localDeviceRequest(prefix + "/handoffs", { signal }));
  useEffect(() => {
    const load = async () => {
      const next = await read();
      if (signal.aborted) return;
      setHistory(next);
      const last = await nativeCache<string>(cacheProfile, conversation, lastDraftKey);
      if (!last || signal.aborted || !next.items.some((item) => item.id === last)) return;
      const draft = await nativeCache<Draft>(cacheProfile, conversation, draftKey(last));
      if (!signal.aborted && draft?.text) {
        setSelected(last);
        setForm(draft);
      }
    };
    setBusy(true);
    void load().catch((err) => {
      if (!signal.aborted) setError(errorText(err));
    }).finally(() => { if (!signal.aborted) setBusy(false); });
    return () => controller.abort();
  }, [controller, prefix]);
  const choose = async (id: string) => {
    setReviewed("");
    setBusy(true);
    setError("");
    try {
      const saved = await nativeCache<Draft>(cacheProfile, conversation, draftKey(id));
      if (!signal.aborted) {
        setSelected(id);
        setForm(saved ?? { text: "" });
      }
    } catch (err) {
      if (!signal.aborted) setError(errorText(err));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  };
  const markStarted = (receipt: Pick<Receipt, "conversationId" | "messageId">) => {
    if (receipt.conversationId !== conversation || !receipt.messageId) return;
    setHistory((current) => current && { ...current, items: current.items.map((item) => item.id === selected
      ? { ...item, started: { commandId: "", ...receipt } } : item) });
  };
  const chooseWorkspace = async () => {
    const desktop = getDesktop();
    if (!desktop || !form || !selected) return;
    setBusy(true);
    setError("");
    try {
      const path = await desktop.chooseDirectory();
      if (!path || signal.aborted) return;
      const workspace = await request<WorkspaceContext>(localDeviceRequest(`${prefix}/handoffs/${encodeURIComponent(selected)}/workspace`, {
        method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ path }), signal,
      }));
      if (!signal.aborted) setForm({ ...form, workspace: { ...workspace, path } });
    } catch (err) {
      if (!signal.aborted) setError(errorText(err));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  };
  const setRemoteWorkspace = async (workspace?: ChosenWorkspace) => {
    if (!history || !selected) return;
    setBusy(true);
    setError("");
    try {
      await request(localDeviceRequest(`${prefix}/handoffs/${encodeURIComponent(selected)}/workspace`, {
        method: "PUT", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ path: workspace?.path ?? "", workspaceRef: workspace?.workspaceRef, expectedDataEpoch: history.dataEpoch }), signal,
      }));
      const next = await read();
      if (!signal.aborted) setHistory(next);
    } catch (err) {
      if (!signal.aborted) setError(errorText(err));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  };
  const workspace = form?.workspace ?? history;
  const picked = history?.items.find((item) => item.id === selected);
  const recoveryReviewId = picked?.recoveryReviewId;
  const reviewAccepted = !recoveryReviewId || reviewed === recoveryReviewId;
  const submit = async () => {
    if (!workspace || !form || !selected || busy || (!form.attempt && (!workspace.workspaceRef || !form.text.trim() || !reviewAccepted))) return;
    const attempt = form.attempt ?? {
      commandId: randomID(), expectedDataEpoch: workspace.dataEpoch, workspaceRef: workspace.workspaceRef,
      executionRevision: workspace.executionRevision, workdir: form.workspace?.path, text: form.text, reviewedRecoveryId: recoveryReviewId,
    };
    const path = `${prefix}/handoffs/${encodeURIComponent(selected)}/start`;
    setBusy(true);
    setError("");
    try {
      if (!form.attempt) {
        const pending = { ...form, attempt };
        await nativeCache(cacheProfile, conversation, lastDraftKey, selected);
        await nativeCache(cacheProfile, conversation, draftKey(selected), pending);
        signal.throwIfAborted();
        setForm(pending);
      }
      let receipt: Receipt;
      try {
        receipt = await request<Receipt>(localDeviceRequest(path, {
          method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(attempt), signal,
        }));
        if (receipt.commandId !== attempt.commandId || receipt.conversationId !== conversation || !receipt.messageId) {
          throw new SyncError(502, "connection_failed");
        }
      } catch (err) {
        signal.throwIfAborted();
        if (err instanceof SyncError && (err.status < 500 && err.status !== 429 || err.message === "reference_unavailable")) {
          const draft = { text: form.text };
          if (err.message === "handoff_already_started" && err.receipt) markStarted(err.receipt);
          await nativeCache(cacheProfile, conversation, draftKey(selected), draft);
          if (!signal.aborted) setForm(draft);
          if (err.message === "execution_context_changed" || err.message === "data_epoch_changed" || err.message === "handoff_result_needs_review") {
            const next = await read();
            if (!signal.aborted) setHistory(next);
          }
        }
        throw err;
      }
      await nativeCache(cacheProfile, conversation, draftKey(selected), { text: "" });
      if (!signal.aborted) {
        setForm(undefined);
        markStarted(receipt);
        void refresh().catch(() => {});
      }
    } catch (err) {
      if (!signal.aborted) setError(errorText(err));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  };
  return <div className="modal-content local-handoff imported-history" aria-busy={busy || (!history && !error)}>
    {history?.items.map((item) => <HandoffPreview key={item.id} id={item.id} reference={item.reference}
      started={!!item.started} needsRecoveryReview={!!item.recoveryReviewId} connection={connection} canDownload canStart={!busy && !!history.executionRevision}
      selected={selected === item.id} start={() => { void choose(item.id); }}
      openStartedWork={item.started?.messageId ? () => openMessage(item.started!.messageId!) : undefined} />)}
    {form && picked && <form onSubmit={(event) => { event.preventDefault(); void submit(); }}>
      <label>{t("Message")}
        <textarea value={form.text} readOnly={busy || !!form.attempt || !!picked.started}
          onChange={(event) => setForm({ ...form, text: event.target.value })} maxLength={64000} />
      </label>
      {!picked.started && <div className="sync-row">
        {workspace?.workspaceLabel && <span>{t("Working directory")} · {workspace.workspaceLabel}</span>}
        <button className="secondary" type="button" disabled={busy || !!form.attempt} onClick={() => void chooseWorkspace()}>{t("Choose working directory")}</button>
        {form.workspace && <button className="secondary" type="button" disabled={busy || !!form.attempt}
          onClick={() => void setRemoteWorkspace(form.workspace)}>{t("Allow this directory for remote start")}</button>}
        {picked.remoteWorkspaceLabel !== undefined && <button className="secondary" type="button" disabled={busy || !!form.attempt}
          onClick={() => void setRemoteWorkspace()}>{t("Remove remote directory access")}{picked.remoteWorkspaceLabel && ` · ${picked.remoteWorkspaceLabel}`}</button>}
      </div>}
      {!picked.started && !form.attempt && recoveryReviewId && <HandoffRecoveryReview checked={reviewAccepted}
        disabled={busy} onChange={(checked) => setReviewed(checked ? recoveryReviewId : "")} />}
      {(!picked.started || form.attempt) && <button className="primary" type="submit"
        disabled={busy || (!form.attempt && (!form.text.trim() || !workspace?.workspaceRef || !reviewAccepted))}>
        {form.attempt ? t("Check send result") : t("Send")}
      </button>}
    </form>}
    {error && <p role="alert">{error}</p>}
  </div>;
}

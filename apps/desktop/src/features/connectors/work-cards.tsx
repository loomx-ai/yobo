import { useRef, useState } from "react";
import { ShieldCheck } from "lucide-react";
import { api } from "../../../../shared/api";
import type { State, ConnectionRequest, ConnectorIntent, ConnectorPreview, WorkInput } from "../../../../shared/schema";
import { useT, useErrorT } from "../../i18n";
import { connectorAccountAlias } from "./connector-copy";
import { ConnectionAccessFields, ConnectionAccessFrame } from "./connection-access-card";
import type { PermissionSelection } from "./permissions/permissions";
import { needsConnectorReconnect, useActionLabel } from "./permissions/connector-access";

function AccessCard({ request, state, refresh, onConnect }: {
  request: ConnectionRequest; state: State; refresh: () => Promise<unknown>; onConnect: (app: string) => void;
}) {
  const [reviewing, setReviewing] = useState(false);
  const [account, setAccount] = useState("");
  const [selection, setSelection] = useState<PermissionSelection>({ actions: [], resources: [], recipients: [] });
  const [remember, setRemember] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const requestId = useRef(crypto.randomUUID());
  // The UI belongs to the user. The model's tools never receive this list.
  const accounts = (state.connections || []).filter((c) => c.appId === request.appId && c.status === "active" && !needsConnectorReconnect(c));
  const resolve = async (skip: boolean) => {
    if (busy) return; setBusy(true); setError("");
    try { await api(`/connection-requests/${request.id}/resolve`, { workItemId: request.workItemId, requestId: requestId.current, connectionId: account, ...selection, remember, skip }); await refresh(); }
    catch (e) { setError((e as Error).message); } finally { setBusy(false); }
  };
  return <ConnectionAccessFrame id={request.id} appId={request.appId} status={request.status} onExpand={() => setReviewing(true)}>
    {reviewing ? <ConnectionAccessFields appId={request.appId} reason={request.reason} accounts={accounts} accountID={account}
      onAccount={(id) => { setAccount(id); setSelection({ actions: [], resources: [], recipients: [] }); }}
      remember={remember} onRemember={setRemember} busy={busy} error={error} onPermissions={setSelection}
      connect={() => onConnect(request.appId)} allow={selection.actions.length ? () => void resolve(false) : undefined}
      skip={() => void resolve(true)} cancel={() => void api(`/work-items/${request.workItemId}/cancel`, {}).then(refresh).catch((e: Error) => setError(e.message))} /> : null}
  </ConnectionAccessFrame>;
}

function ActionCard({ intent, state, refresh }: { intent: ConnectorIntent; state: State; refresh: () => Promise<unknown> }) {
  const t = useT();
  const errorT = useErrorT();
  const actionLabel = useActionLabel();
  const [preview, setPreview] = useState<ConnectorPreview>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const connection = state.connections?.find((c) => c.id === intent.connectionId);
  const alias = connection ? connectorAccountAlias(t, connection) : undefined;
  const account = connection ? `${alias} · ${connection.subject}` : undefined;
  const previewAccount = connection && alias !== connection.alias && preview?.account.startsWith(`${connection.alias} · `)
    ? alias + preview.account.slice(connection.alias.length)
    : preview?.account;
  const [changes, setChanges] = useState("");
  // Each ActionCard is keyed by intent. A lost response or a delayed state
  // refresh must keep the same request ID for this exact revision.
  const revisions = useRef(new Map<string, string>());
  const requestChanges = async () => {
    if (busy || !changes.trim()) return;
    const requestId = revisions.current.get(changes) ?? crypto.randomUUID();
    revisions.current.set(changes, requestId);
    setBusy(true);
    setError("");
    try {
      await api(`/work-items/${intent.workItemId}/inputs`, { requestId, intentId: intent.id, text: changes } satisfies WorkInput);
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const approval = state.approvals.find((p) => p.id === intent.approvalId);
  const receipt = state.connectorReceipts?.find((r) => r.intentId === intent.id);
  const pending = ["awaiting_approval", "approved", "deferred"].includes(intent.status);
  const recoveryReview = intent.status === "unknown" && intent.recoveryReviewId;
  const unknownStatus = recoveryReview
    ? intent.recoveryReviewClosed ? "Review closed · result unknown" : "Result needs review"
    : "Result unknown; check the provider. This action will not be resent.";
  const statusText = intent.status === "failed" ? "Provider refused the action." : intent.status === "unknown" ? unknownStatus : intent.status === "dispatching" || intent.status === "approved" ? "Processing…" : intent.status === "deferred" ? "Deferred; nothing has been sent." : pending ? "Waiting for your approval" : intent.status === "succeeded" ? "Receipt" : "Action expired or rejected. Nothing was dispatched.";
  const resolve = async (decision: string) => { if (!approval || busy) return; setBusy(true); setError(""); try { await api(`/approvals/${approval.id}/resolve`, { digest: approval.digest, decision }); await refresh(); } catch (e) { setError((e as Error).message); } finally { setBusy(false); } };
  const reviewAction = async (action: "receipt/check" | "recovery-review/close") => {
    if (busy) return;
    setBusy(true); setError("");
    try {
      await api(`/connector-intents/${encodeURIComponent(intent.id)}/${action}`, action === "recovery-review/close" ? { reviewId: intent.recoveryReviewId } : {});
      await refresh();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return <article className="connector-work-card" data-connector-intent={intent.id}>
    <header><ShieldCheck size={19} /><h4>{t(statusText)}</h4></header>
    <p>{account} → {intent.target || intent.resource}</p>
    <small>{actionLabel(intent.action)}</small>
    {pending && !preview && <div className="connector-actions"><button disabled={busy} onClick={() => { setBusy(true); void api<ConnectorPreview>(`/connector-intents/${intent.id}/preview`).then(setPreview).catch((e: Error) => setError(e.message)).finally(() => setBusy(false)); }}>{t("Review action")}</button></div>}
    {preview && pending && <section className="connector-preview"><dl><dt>{t("Sender account")}</dt><dd>{previewAccount}</dd>{preview.payload.to && <><dt>{t("Recipient")}</dt><dd>{preview.payload.to}</dd></>}{preview.payload.subject && <><dt>{t("Subject")}</dt><dd>{preview.payload.subject}</dd></>}{preview.payload.title && <><dt>{t("Title")}</dt><dd>{preview.payload.title}</dd></>}{preview.payload.replyTo && <><dt>{t("Reply target")}</dt><dd>{preview.payload.replyTo}</dd></>}{preview.payload.head && <><dt>{t("Head branch and commit")}</dt><dd>{preview.payload.resource} / {preview.payload.head}<br />{preview.payload.headSha}</dd><dt>{t("Base branch and commit")}</dt><dd>{preview.payload.resource} / {preview.payload.base}<br />{preview.payload.baseSha}</dd></>}</dl><strong>{t("Full content")}</strong><pre>{preview.payload.body || ""}</pre><small>{t("Review the complete content before approving.")}</small>
      {preview.payload.input && <pre>{JSON.stringify(preview.payload.input, null, 2)}</pre>}
      <dl>{preview.payload.cc?.length ? <><dt>{t("Cc")}</dt><dd>{preview.payload.cc.join(", ")}</dd></> : null}{preview.payload.bcc?.length ? <><dt>{t("Bcc")}</dt><dd>{preview.payload.bcc.join(", ")}</dd></> : null}{preview.payload.resource && <><dt>{t("Source folder")}</dt><dd>{preview.payload.resource}</dd></>}{preview.payload.targetFolder && <><dt>{t("Destination folder")}</dt><dd>{preview.payload.targetFolder}</dd></>}{preview.payload.messageId && <><dt>{t("Message reference")}</dt><dd>{preview.payload.messageId}</dd></>}</dl>
      {preview.payload.html && <><strong>{t("HTML source")}</strong><pre>{preview.payload.html}</pre></>}
      {preview.payload.attachments?.map((attachment) => <p key={attachment.fileId}>{attachment.name} · {t("{size} bytes", { size: attachment.size || 0 })}<br/><small>{attachment.checksum}</small></p>)}
      <div className="connector-actions"><button className="primary" disabled={busy || intent.status === "approved"} onClick={() => void resolve("approved")}>{t("Approve once")}</button><button disabled={busy || intent.status === "approved"} onClick={() => void resolve("rejected")}>{t("Reject")}</button><button disabled={busy || intent.status === "approved"} onClick={() => void resolve("deferred")}>{t("Defer")}</button></div>
    </section>}
    {preview && pending && intent.status !== "approved" && <form onSubmit={(e) => { e.preventDefault(); void requestChanges(); }}>
      <label>{t("Describe the changes to make, then review a new approval.")}<textarea value={changes} disabled={busy} onChange={(e) => setChanges(e.target.value)} /></label>
      <button disabled={busy || !changes.trim()}>{t("Request changes")}</button>
    </form>}
    {receipt && <p role="status">{errorT(receipt.summary)}<br /><small>{receipt.providerId}</small>{receipt.url?.startsWith("https://github.com/") && <a href={receipt.url} target="_blank" rel="noreferrer">{t("Receipt")}</a>}</p>}
    {intent.status === "unknown" && (connection || (recoveryReview && !intent.recoveryReviewClosed)) && <div className="connector-actions">
      {connection && <button disabled={busy} onClick={() => void reviewAction("receipt/check")}>{t("Check result")}</button>}
      {recoveryReview && !intent.recoveryReviewClosed && <button disabled={busy} onClick={() => void reviewAction("recovery-review/close")}>{t("Close review")}</button>}
    </div>}
    {pending && <small>{new Date(intent.expires).toLocaleString()}</small>}
    {error && <p role="alert" className="connector-error">{errorT(error)}</p>}
  </article>;
}

export function ConnectorWorkCards({ state, conversationId, refresh, onConnect }: { state: State; conversationId: string; refresh: () => Promise<unknown>; onConnect: (app: string) => void }) {
  const work = new Set(state.workItems.filter((w) => w.conversationId === conversationId).map((w) => w.id));
  return <>{state.connectionRequests?.filter((r) => work.has(r.workItemId)).map((request) => <AccessCard key={request.id} request={request} state={state} refresh={refresh} onConnect={onConnect} />)}{state.connectorIntents?.filter((i) => work.has(i.workItemId)).map((intent) => <ActionCard key={intent.id} intent={intent} state={state} refresh={refresh} />)}</>;
}

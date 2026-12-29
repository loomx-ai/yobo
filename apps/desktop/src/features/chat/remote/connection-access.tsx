import { type BuildCommand } from "../../../../../shared/device-sync";
import { useCallback, useEffect, useRef, useState } from "react";
import { SyncError, type Command, type ConnectionRequest, type DeviceConnection, type Receipt } from "../../../../../shared/device-sync";
import type { ConnectorResource } from "../../../../../shared/schema";
import { ConnectionAccessFields, ConnectionAccessFrame, type AccessAccount } from "../../connectors/connection-access-card";
import type { PermissionSelection } from "../../connectors/permissions/permissions";
import { useErrorT, useT } from "../../../i18n";
import type { ConversationCache } from "../../../platform/devices/conversation-cache";

type Options = { status: string; accounts?: AccessAccount[]; reason?: string };
const emptySelection: PermissionSelection = { actions: [], resources: [], recipients: [] };

export function ConnectionAccessCard({ id, request, connection, access, command, canRemember }: {
  id: string; request: ConnectionRequest; connection?: DeviceConnection; access: ConversationCache; command: BuildCommand;
  canRemember: boolean;
}) {
  const pending = request.status === "pending";
  const [reviewing, setReviewing] = useState(false);
  const [decision, setDecision] = useState<string>();
  useEffect(() => { if (!connection) setReviewing(false); }, [connection]);
  if (access.signal.aborted) return null;

  const status = pending ? decision ?? "pending" : request.status;
  return <ConnectionAccessFrame id={id} appId={request.appId} status={status} onExpand={connection ? () => setReviewing(true) : undefined}>
    {reviewing && connection ? <ConnectionSelection {...{ id, request, connection, access, command, canRemember }} onDecision={setDecision} /> : null}
  </ConnectionAccessFrame>;
}

function ConnectionSelection({ id, request, connection, access, command, canRemember, onDecision }: {
  id: string; request: ConnectionRequest; connection: DeviceConnection; access: ConversationCache; command: BuildCommand;
  canRemember: boolean; onDecision: (status: string) => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [options, setOptions] = useState<Options>();
  const [accountID, setAccountID] = useState("");
  const [selection, setSelection] = useState(emptySelection);
  const [remember, setRemember] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [readAttempt, setReadAttempt] = useState(0);
  const signalRef = useRef<AbortSignal | undefined>(undefined);
  const attempt = useRef<{ fingerprint: string; command: Command } | undefined>(undefined);
  const path = `/connection-requests/${encodeURIComponent(id)}`;
  useEffect(() => {
    const controller = new AbortController();
    const signal = AbortSignal.any([access.signal, controller.signal]);
    signalRef.current = signal;
    setError("");
    void connection.json<Options>(path, undefined, signal).then((result) => {
      if (signal.aborted) return;
      if (result.status === "pending") setOptions(result);
      else onDecision(result.status);
    }).catch((err: Error) => { if (!signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, [access, connection, onDecision, path, readAttempt]);

  const loadResources = useCallback((account: string) => connection.json<ConnectorResource[]>(
    `${path}/accounts/${encodeURIComponent(account)}/resources`, undefined, signalRef.current,
  ), [connection, path]);
  const decide = async (skip: boolean) => {
    const signal = signalRef.current;
    if (!signal || signal.aborted || busy) return;
    const base = { workItemId: request.workItemId, skip };
    const payload = skip ? base : { ...base, connectionId: accountID, ...selection, remember: canRemember && remember };
    const fingerprint = JSON.stringify(payload);
    if (attempt.current?.fingerprint !== fingerprint) {
      attempt.current = { fingerprint, command: command("connection.decide", id, payload) };
    }
    const sent = attempt.current.command;
    const settled = skip ? "skipped" : "selected";
    setBusy(true);
    setError("");
    try {
      await connection.json("/commands", sent, signal);
      if (!signal.aborted) onDecision(settled);
    } catch (err) {
      if (signal.aborted) return;
      if (!(err instanceof SyncError) || err.status >= 500 || err.status === 408) {
        const receipt = await connection.json<Receipt>(`/commands/${sent.commandId}?expectedDataEpoch=${sent.expectedDataEpoch}`, undefined, signal)
          .catch(() => undefined);
        if (signal.aborted) return;
        if (receipt?.commandId === sent.commandId && receipt.workId === request.workItemId) {
          onDecision(settled);
          return;
        }
      }
      if (err instanceof SyncError && [400, 409].includes(err.status)) {
        const current = await connection.json<Options>(path, undefined, signal).catch(() => undefined);
        if (signal.aborted) return;
        if (current && current.status !== "pending") {
          onDecision(current.status);
          return;
        }
        if (current?.status === "pending" && err.message === "execution_context_changed") {
          setOptions(current);
          setAccountID("");
          setSelection(emptySelection);
        }
      }
      setError((err as Error).message);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  };

  if (!options) return error ? <><p role="alert">{errorT(error)}</p>
    <button className="secondary" onClick={() => setReadAttempt((count) => count + 1)}>{t("Retry")}</button></> : <p role="status">{t("Loading…")}</p>;
  return <ConnectionAccessFields appId={request.appId} reason={options.reason} accounts={options.accounts ?? []} accountID={accountID}
    onAccount={(value) => { setAccountID(value); setSelection(emptySelection); }}
    remember={remember} onRemember={canRemember ? setRemember : undefined} busy={busy} error={error}
    onPermissions={setSelection} loadResources={loadResources} scoped
    allow={selection.actions.length ? () => void decide(false) : undefined} skip={() => void decide(true)} />;
}

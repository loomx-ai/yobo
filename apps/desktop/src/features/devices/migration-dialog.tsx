import { useEffect, useState } from "react";
import { ArrowRight, Laptop, Monitor } from "lucide-react";
import { api } from "../../../../shared/api";
import { randomID, type DeviceConnection } from "../../../../shared/device-sync";
import type { MigrationAddress } from "../../../../shared/schema";
import { AgentIcon } from "../../components/agent-icon";
import { Modal } from "../../components/modal";
import { Select } from "../../components/select";
import { engineLabel } from "../chat/composer/bot-mentions";
import { useErrorT, useT } from "../../i18n";
import type { MigrationChoice } from "./migration";

type MigrationRuntime = { engine: string; model?: string; agents?: string[]; models?: { id: string; label: string }[]; default?: string };
type MigrationResult = { id?: string; phase?: string; error?: string; routines: number; target?: MigrationAddress; dingTalk?: boolean; runtime?: MigrationRuntime };
type Origin = { id: string; environment?: string; conversation?: string; name: string; deviceName: string };
export type MigrationDialogRequest = { source: Origin; target: MigrationChoice };

export function migrationBlocker(code: string | undefined) {
  switch (code) {
    case "migration_busy": return "The Bot is working. Try again after it finishes.";
    case "migration_dingtalk_bound": return "Remove this Bot’s DingTalk binding on its device before migrating.";
    case "migration_read_only": return "This conversation is read-only while its ownership is being verified.";
    case "migration_unavailable": return "This conversation cannot be migrated.";
    case "migration_needs_update": return "Update the other device to migrate this conversation.";
    case "migration_no_space": return "The destination does not have enough space.";
    case "migration_prepare_expired": return "The migration ended before the other device was ready. Try again.";
    case "connection_failed": return "The other device is offline.";
    default: return code;
  }
}

export function MigrationDialog({ request, blocked, routineCount, connection, onClose, refresh }: {
  request: MigrationDialogRequest; blocked?: string; routineCount: number; connection?: DeviceConnection;
  onClose: () => void; refresh: () => Promise<unknown>;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [id] = useState(randomID);
  const [status, setStatus] = useState<MigrationResult>();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [choice, setChoice] = useState<{ field: "engine" | "model"; value: string }>();
  const { source, target } = request;
  const path = "/migration-requests/" + id;
  const preflight = onlineRequest(request, connection, path);
  useEffect(() => {
    if (status?.phase || blocked || (source.environment && !connection)) return;
    const controller = new AbortController();
    setError("");
    void onlineRequest(request, connection, path)({ botId: source.id, targetEnvironmentId: target.id, preflight: true }, controller.signal)
      .then((result) => { if (!controller.signal.aborted) setStatus(result); })
      .catch((err: Error) => { if (!controller.signal.aborted) setError(err.message); });
    return () => controller.abort();
  }, [request, connection, path, blocked, source.environment, source.id, target.id, status?.phase]);
  useEffect(() => {
    if (!status?.phase || status.phase === "cancelled" || status.phase === "published") return;
    const controller = new AbortController();
    let pending = false;
    const poll = async () => {
      if (pending) return;
      pending = true;
      try {
        const result = await onlineRequest(request, connection, path)(undefined, controller.signal);
        if (!controller.signal.aborted) {
          setError("");
          setStatus(result);
        }
      } catch (err) {
        if (status.phase === "checking" && (err as Error).message === "migration_not_found" && !controller.signal.aborted) {
          setStatus(undefined);
        }
        // The source keeps the migration and its decision across reconnects.
      } finally {
        pending = false;
      }
    };
    const timer = window.setInterval(() => void poll(), 1000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [connection, path, request, status?.phase]);
  useEffect(() => {
    if (status?.phase === "published") {
      void refresh().catch(() => {});
      onClose();
    }
  }, [onClose, refresh, status?.phase]);
  const phase = status?.phase;
  const active = phase === "transferring" || phase === "decided" || phase === "checking" || phase === "recovery";
  const message = (!active && blocked) || error || status?.error;
  const count = status?.phase ? routineCount : status?.routines ?? routineCount;
  const dingTalk = status?.dingTalk === true;
  const runtime = status?.runtime;
  const field = runtime?.agents ? "engine" : "model";
  const agentName = (engine: string) => engineLabel(engine, t);
  const options = runtime?.agents?.map((engine) => ({
    value: engine, label: agentName(engine), icon: <AgentIcon engine={engine} size={15} />,
  })) ?? runtime?.models?.map(({ id, label }) => ({
    value: id, label: id === runtime.default ? t("{model} (default)", { model: label }) : label,
  })) ?? [];
  const defaultValue = runtime?.default || options[0]?.value;
  const selection = choice?.field === field && options.some((option) => option.value === choice.value) ? choice.value : defaultValue;
  const title = t("Move “{name}”", { name: source.name });
  const submit = async () => {
    if (pending || blocked || !status || (runtime && !selection) || (source.environment && !connection)) return;
    setPending(true);
    setError("");
    try {
      setStatus(await preflight({ botId: source.id, targetEnvironmentId: target.id, includeDingTalk: dingTalk || undefined,
        ...(runtime && selection ? { [field]: selection } : {}) }));
      void refresh().catch(() => {});
    } catch (err) {
      const message = (err as Error).message;
      if (message === "connection_failed" || err instanceof TypeError) {
        setStatus({ ...status, phase: "checking" });
      } else setError(message);
    } finally {
      setPending(false);
    }
  };
  const cancel = async () => {
    if (phase !== "transferring") {
      onClose();
      return;
    }
    setPending(true);
    try {
      await preflight({ cancel: true });
      void refresh().catch(() => {});
      onClose();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setPending(false);
    }
  };
  return <Modal title={title} headerless closeOnBackdrop={!pending && !active} onClose={() => { if (!pending && !active) onClose(); }}>
    <form className="modal-content sidebar-dialog migration-dialog" onSubmit={(event) => { event.preventDefault(); void submit(); }}>
      <h2>{title}</h2>
      <div className="migration-devices">
        {source.environment ? <Monitor size={18} /> : <Laptop size={18} />}{source.deviceName}
        <ArrowRight size={16} aria-hidden="true" />
        {target.local ? <Laptop size={18} /> : <Monitor size={18} />}{target.name}
      </div>
      <p className="muted">{t(count === 0 ? "History and attachments will move together." :
        count === 1 ? "History, attachments, and 1 routine will move together." :
        "History, attachments, and {count} routines will move together.", { count })}</p>
      {dingTalk && <p className="muted">{t("DingTalk conversations will move too. The robot will reconnect automatically.")}</p>}
      {runtime && !phase && <div className="migration-runtime">
        <p>{field === "engine" ? t("{agent} is unavailable on the destination.", { agent: agentName(runtime.engine) }) :
          t("The destination’s {agent} does not support {model}.", { agent: agentName(runtime.engine), model: runtime.model || "" })}</p>
        <strong>{t(field === "engine" ? "Agent" : "Model")}</strong>
        <Select label={t(field === "engine" ? "Agent" : "Model")} options={options} value={selection || ""}
          disabled={pending || !!blocked} onChange={(value) => setChoice({ field, value })} />
        {field === "model" && selection !== runtime.default && <p className="muted">
          {t("The selected model will become the default for {agent}.", { agent: agentName(runtime.engine) })}
        </p>}
      </div>}
      {!status && !message && <p className="muted" role="status">{t("Checking the destination…")}</p>}
      {active && <p role="status">{t(phase === "transferring" ? "Moving conversation…" :
        phase === "recovery" ? "The handover needs to be verified on both devices." :
        phase === "decided" && dingTalk ? "Waiting for DingTalk to reconnect…" : "Waiting for confirmation…")}</p>}
      {message && <p className="error-text" role="alert">{errorT(migrationBlocker(message)!)}</p>}
      <div className="sidebar-dialog-actions">
        <button className="secondary" type="button" disabled={pending} onClick={() => void cancel()}>
          {t(active && phase !== "transferring" ? "Close" : "Cancel")}
        </button>
        {!active && phase !== "cancelled" && <button className="primary" disabled={pending || !!blocked || !status || (!!runtime && !selection) || (source.environment !== undefined && !connection)} aria-busy={pending}>
          {t("Move conversation")}
        </button>}
        {phase === "checking" && <button className="primary" disabled={pending || !!blocked} aria-busy={pending}>{t("Check receipt")}</button>}
      </div>
    </form>
  </Modal>;
}

function onlineRequest(request: MigrationDialogRequest, connection: DeviceConnection | undefined, path: string) {
  return (body?: object, signal?: AbortSignal) => request.source.environment ?
    connection?.json<MigrationResult>(path, body, signal) ?? Promise.reject(Error("connection_failed")) :
    api<MigrationResult>("/device-sync" + path, body, undefined, signal);
}

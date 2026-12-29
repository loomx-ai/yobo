import { useEffect, useState } from "react";
import { api } from "../../../../shared/api";
import type { DingTalkEventRuntime, Routine } from "../../../../shared/schema";
import { Select } from "../../components/select";
import { useErrorT, useT } from "../../i18n";
import { AppIcon } from "../connectors/app-icon";
import "./dingtalk-event-connection.css";

export const dingTalkEventApp = "dingtalk-personal";
export const dingTalkEventKind = "dingtalk_event";
const appPath = `/connector-apps/${dingTalkEventApp}`;
const taskStatus = {
  dingtalk_install: "DWS is missing on this device.",
  dingtalk_login: "DingTalk is signed out on this device.",
  dingtalk_account: "DWS has no default account.",
  dingtalk_version: "Update DWS to resume monitoring.",
} as const;

export const dingTalkSetupStatus = (status?: string) => taskStatus[status as keyof typeof taskStatus];

export function DingTalkEventConnection({ routine, installed, refresh, disabled, showName = false }: {
  routine?: Routine; installed?: boolean; refresh: () => Promise<unknown>; disabled?: boolean; showName?: boolean;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [runtime, setRuntime] = useState<DingTalkEventRuntime>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const probe = !routine || routine.listenerStatus === "dingtalk_account";
  useEffect(() => {
    if (!probe) return;
    const controller = new AbortController();
    void api<DingTalkEventRuntime>(`${appPath}/runtime`, undefined, undefined, controller.signal)
      .then(setRuntime).catch((cause) => { if (!controller.signal.aborted) setError((cause as Error).message); });
    return () => controller.abort();
  }, [probe]);

  async function act(task: () => Promise<void>) {
    if (pending || disabled) return;
    setError("");
    setPending(true);
    try { await task(); await refresh(); }
    catch (cause) { setError((cause as Error).message); }
    finally { setPending(false); }
  }

  const install = () => act(async () => {
    await api(`${appPath}/install`, {});
    if (!routine) setRuntime(await api<DingTalkEventRuntime>(`${appPath}/runtime`));
  });
  const login = () => act(async () => { setRuntime(await api<DingTalkEventRuntime>(`${appPath}/login`, {})); });
  const waiting = t("Waiting to connect");
  const inactive = disabled || pending;
  const options = (runtime?.profiles ?? []).map((p) => ({ value: p.profile, label: [p.userName, p.corpName].filter(Boolean).join(" · ") || p.profile }));

  if (routine) {
    const status = routine.listenerStatus;
    const description = dingTalkSetupStatus(status);
    if (!description) return null;
    return <div className={`dingtalk-setup${showName ? " dingtalk-setup-card" : ""}`} aria-busy={pending}>
      {showName && <AppIcon app={dingTalkEventApp} size={26} />}
      <div className="dingtalk-setup-copy">
        {showName && <strong>{routine.name}</strong>}
        <p role="status">{pending ? waiting : t(description)}</p>
        {error && <p role="alert" className="error-text">{errorT(error)}</p>}
      </div>
      {status === "dingtalk_install" && <button type="button" className="secondary" disabled={inactive} onClick={() => void install()}>{t("Install DWS")}</button>}
      {status === "dingtalk_login" && <button type="button" className="primary" disabled={inactive} onClick={() => void login()}>{t("Sign in to DingTalk")}</button>}
      {status === "dingtalk_account" && options.length > 1 && <Select compact label={t("Choose an account")} value="" options={options} disabled={inactive}
        onChange={(profile) => void act(async () => { await api(`/routines/${routine.id}/event-account`, { profile, expectedVersion: routine.stateVersion }); })} />}
    </div>;
  }

  const ready = runtime?.status === "ready";
  const added = installed ?? runtime?.installed;
  const overview = !runtime ? waiting : runtime.status === "missing" ? t(taskStatus.dingtalk_install) : !ready
    ? t("DWS 1.0.65 or later in the 1.x series is required.") : options.length ? options.map((p) => p.label).join(" / ") : t(taskStatus.dingtalk_login);
  return <div className="dingtalk-setup dingtalk-app-setup" aria-busy={pending}>
    <div className="dingtalk-setup-copy">
      <p role="status">{pending ? waiting : overview}</p>
      {error && <p role="alert" className="error-text">{errorT(error)}</p>}
    </div>
    {runtime?.status === "missing" && <button type="button" className="secondary" disabled={pending} onClick={() => void install()}>{t("Install DWS")}</button>}
    {ready && !options.length && <button type="button" className="primary" disabled={pending} onClick={() => void login()}>{t("Sign in to DingTalk")}</button>}
    {ready && options.length > 0 && !added && <button type="button" className="secondary" disabled={pending} onClick={() => void install()}>{t("Add")}</button>}
  </div>;
}

import { useEffect, useState } from "react";
import { api } from "../../../../../shared/api";
import type { ConnectorLinkInput, ConnectorLinkResult, State } from "../../../../../shared/schema";
import { getDesktop } from "../../../platform/desktop";

export function useConnectorLinks({ open, appId, links, refresh, onSettled, onError }: {
  open: boolean;
  appId: string;
  links: State["appLinks"];
  refresh: () => Promise<unknown>;
  onSettled: () => void;
  onError: (message: string) => void;
}) {
  const [attempts, setAttempts] = useState<Partial<Record<string, ConnectorLinkResult>>>({});
  const attempt = attempts[appId];
  const pending = attempt?.status === "pending" ? attempt : links?.find((link) => link.appId === appId && attempt?.id !== link.id);
  const pendingID = pending?.id;

  const setAttempt = (result: ConnectorLinkResult) => setAttempts((all) => ({ ...all, [appId]: result }));
  const applyLink = async (result: ConnectorLinkResult) => {
    setAttempt(result);
    if (result.status !== "pending") onSettled();
  };

  useEffect(() => {
    if (!open || !pendingID || !appId) return;
    let live = true;
    let timer: number;
    const poll = async () => {
      try {
        const result = await api<ConnectorLinkResult>(`/connector-links/${pendingID}`);
        if (!live) return;
        setAttempts((all) => ({ ...all, [appId]: result }));
        onError("");
        if (result.status !== "pending") {
          onSettled();
          await refresh();
        }
      } catch (e) {
        if (live) onError((e as Error).message);
      } finally {
        if (live) timer = window.setTimeout(poll, 3000);
      }
    };
    timer = window.setTimeout(poll, 2000);
    return () => { live = false; clearTimeout(timer); };
  }, [open, pendingID, appId, refresh, onSettled, onError]);

  const begin = async (input: ConnectorLinkInput, onStarted: () => void) => {
    const linked = await api<ConnectorLinkResult>(`/connector-apps/${appId}/links`, input);
    setAttempt(linked);
    onStarted();
    if (linked.authorizationUrl) {
      const desktop = getDesktop();
      if (desktop) await desktop.openConnectorAuthorization(linked.id);
      else window.open(linked.authorizationUrl, "_blank", "noopener,noreferrer");
    } else {
      const done = await api<ConnectorLinkResult>(`/connector-links/${linked.id}`);
      await applyLink(done);
    }
  };
  const check = async () => {
    if (pendingID) await applyLink(await api<ConnectorLinkResult>(`/connector-links/${pendingID}`));
  };
  const cancel = async () => {
    if (!pendingID) return;
    await api(`/connector-links/${pendingID}`, undefined, "DELETE");
    setAttempt({ id: pendingID, status: "canceled", connectionId: "", expires: "" });
  };
  const clear = () => setAttempts((all) => {
    const next = { ...all };
    delete next[appId];
    return next;
  });
  const isPending = (id: string) => attempts[id]?.status === "pending" ||
    links?.some((link) => link.appId === id && attempts[id]?.id !== link.id);
  const pendingAttemptApps = Object.keys(attempts).filter((id) => attempts[id]?.status === "pending");
  return { attempt, pendingID, pendingAttemptApps, isPending, begin, check, cancel, clear };
}

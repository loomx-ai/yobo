import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type Ref } from "react";
import { api } from "../../../../shared/api";
import { type Bot, type Cursor, type Environment, type Row } from "../../../../shared/device-sync";
import { ChatHeader } from "../chat/chat-layout";
import { usePreloadHostModels } from "../chat/remote/host-model-catalog";
import { useT } from "../../i18n";
import { getDesktop } from "../../platform/desktop";
import { useRemoteBotCreation } from "./create-bot";
import { createDraftAttachments, type DraftAttachments } from "../../platform/devices/draft-attachments";
import { captureMigrationDraft } from "./migration";
import { useDeviceHistorySearch } from "./search";
export type { RemoteAddress } from "./search";
import { activeConnectionStates, connectionKey, useDeviceSession, type Connected, type Publish } from "../../platform/devices/session";
import { NotificationResult, useLANNotifications, useNotificationItem, type DeviceAddress } from "./notification";
import "./desktop.css";

const Conversation = lazy(() => import("../chat/remote/remote-conversation").then(({ Conversation }) => ({ default: Conversation })));
const attachmentAuthority = (entry: Environment, cursor: Cursor) => `${entry.publicKey}/${cursor.dataEpoch}/${cursor.authorizationVersion}`;

export type RemoteBot = { environment: Environment; bot: Row<Bot>; host: string; online: boolean };
export type GroupMember = { id: string; name: string; route: string };
export type GroupPeer = GroupMember & { publicKey: string; profile: string; online: boolean; migration?: boolean };
export type GroupStatus = {
  enabled: boolean; environmentId: string; name: string; route: string; members: GroupPeer[];
  localAddress?: string;
  incoming?: { id: string; member: GroupMember; members: GroupMember[] };
  outgoing?: { name: string; status: "starting" | "waiting" | "approved" | "rejected" | "expired" | "conflict" };
};

export function useDesktopConnections() {
  const native = !!getDesktop()?.platform;
  const [group, setGroup] = useState<GroupStatus>();
  const [entries, setEntries] = useState<Environment[]>([]);
  const [sessions, setSessions] = useState<Record<string, Connected>>({});
  const [target, setTarget] = useState<DeviceAddress>();
  const roster = useRef<Environment[]>([]);
  const [attachmentDrafts] = useState(() => new Map<string, { authority: string; files: DraftAttachments }>());
  const publish = useCallback<Publish>((entry, value) => {
    const key = connectionKey(entry);
    if (!roster.current.some((candidate) => connectionKey(candidate) === key && candidate.publicKey === entry.publicKey)) return;
    const cursor = value.shell?.cursor ?? value.detail?.cursor;
    if (cursor) {
      const authority = attachmentAuthority(entry, cursor);
      if (attachmentDrafts.get(key)?.authority !== authority) attachmentDrafts.set(key, { authority, files: createDraftAttachments() });
    } else if (["Authorization required", "Host approval required after restore", "Host identity changed",
      "Waiting for host approval", "Resynchronizing"].includes(value.status)) {
      attachmentDrafts.delete(key);
    }
    setSessions((old) => ({ ...old, [key]: value }));
  }, [attachmentDrafts]);
  const applyGroup = useCallback((value: GroupStatus) => {
    setGroup(value);
    const next = value.members.map((entry): Environment => ({ id: entry.id, name: entry.name, profile: entry.profile,
      publicKey: entry.publicKey, routes: [entry.route], trusted: true, native: true }));
    const keys = new Map(next.map((entry) => [connectionKey(entry), entry.publicKey]));
    for (const removed of roster.current.filter((entry) => keys.get(connectionKey(entry)) !== entry.publicKey)) {
      attachmentDrafts.delete(connectionKey(removed));
      void getDesktop()?.clearDeviceNotifications?.(removed.id).catch(() => {});
    }
    roster.current = next;
    setEntries((old) => {
      const previous = new Map(old.map((entry) => [connectionKey(entry), entry]));
      const stable = next.map((entry) => {
        const prior = previous.get(connectionKey(entry));
        return prior?.name === entry.name && prior.publicKey === entry.publicKey && prior.routes[0] === entry.routes[0] ? prior : entry;
      });
      return old.length === stable.length && stable.every((entry, i) => entry === old[i]) ? old : stable;
    });
    setSessions((old) => {
      const remaining = Object.entries(old).filter(([key]) => keys.has(key));
      return remaining.length === Object.keys(old).length ? old : Object.fromEntries(remaining);
    });
    setTarget((old) => old && !next.some((entry) => entry.id === old.environment) ? undefined : old);
  }, [attachmentDrafts]);
  useEffect(() => {
    if (!native) return;
    const controller = new AbortController();
    let pending = false;
    const refresh = async () => {
      if (pending) return;
      pending = true;
      try {
        const value = await api<GroupStatus>("/device-sync/group", undefined, "GET", controller.signal);
        if (!controller.signal.aborted) applyGroup(value);
      } catch {
        // Retain the last known roster when the local service reconnects.
      } finally { pending = false; }
    };
    void refresh();
    const timer = setInterval(refresh, 1000);
    return () => {
      controller.abort();
      clearInterval(timer);
    };
  }, [native, applyGroup]);
  const status = useMemo(() => activeConnectionStates(entries, sessions), [entries, sessions]);
  const botCreation = useRemoteBotCreation((entry) => roster.current.some((candidate) => connectionKey(candidate) === connectionKey(entry)));
  const bots: RemoteBot[] = entries.flatMap((environment) => {
    const current = status[environment.id];
    const online = !!current?.connection;
    return (current?.shell?.bots ?? []).filter((bot) => bot.value).map((bot) => ({
      environment, bot, host: environment.name, online,
    }));
  });
  return { botCreation, native, group, applyGroup, entries, target, setTarget, status, sessions, publish, bots, attachmentDrafts };
}

type DesktopConnections = ReturnType<typeof useDesktopConnections>;

function RemoteSession({ environment, target, publish }: { environment: Environment; target?: DeviceAddress; publish: Publish }) {
  useDeviceSession(environment, target?.conversation ?? "", publish, true, target?.notification);
  return null;
}

function DeviceUpdates({ environment, current }: { environment: Environment; current?: Connected }) {
  useLANNotifications(environment, current);
  usePreloadHostModels(current);
  return null;
}

export function DesktopDeviceSessions({ connections }: { connections: DesktopConnections }) {
  const selected = connections.entries.find((entry) => connections.target?.environment === entry.id);
  return <>
    {connections.entries.map((entry) => <RemoteSession key={connectionKey(entry)} environment={entry}
      target={selected === entry ? connections.target : undefined} publish={connections.publish} />)}
    {connections.entries.map((entry) =>
      <DeviceUpdates key={connectionKey(entry)} environment={entry} current={connections.sessions[connectionKey(entry)]} />)}
  </>;
}

export type RemoteDetails = { open: boolean; target: HTMLElement | null; trigger: Ref<HTMLButtonElement>; toggle: () => void };

export function DesktopRemoteConversation({ connections, onError, onToggleNav, migrationAction, onRecoverDraft, details }: {
  connections: DesktopConnections; onError: (error: string) => void; onToggleNav: () => void;
  migrationAction?: React.ReactNode; onRecoverDraft?: (text: string) => void;
  details: RemoteDetails;
}) {
  const t = useT();
  const { entries, target, status } = connections;
  const current = target ? status[target.environment] : undefined;
  const item = useNotificationItem(target, current);
  if (!target) return null;
  const selected = entries.find((entry) => entry.id === target.environment);
  const detail = current?.detail;
  const draft = selected && connections.attachmentDrafts.get(connectionKey(selected));
  const draftAttachments = selected && detail && draft && draft.authority === attachmentAuthority(selected, detail.cursor) ? draft.files : undefined;
  const openingNotification = !!target.notification && current?.notification !== target.notification;
  const statusText = current?.status === "Online" ?
    current.conversation === target.conversation ? "Connect to load history." : "Loading…" :
    current?.status ?? "Connect to load history.";
  const checkingCache = current?.shell && current.checkedCache !== target.conversation &&
    (current.status === "Connecting" || current.status === "Reconnecting" || current.status === "Offline");
  return <main className="main desktop-sync" aria-label={t("Conversation")}>
    {migrationAction && <div className="sync-empty">{migrationAction}</div>}
    {(openingNotification || !draftAttachments || detail?.cursor.scope !== target.conversation) && <ChatHeader onToggleNav={onToggleNav} />}
    {item && <NotificationResult notification={item.item} />}
    {openingNotification && <p className="sync-empty">{t(current ? statusText : "Notification item unavailable.")}</p>}
    {selected && draftAttachments && detail?.cursor.scope === target.conversation ?
      <div hidden={openingNotification} inert={openingNotification} style={{ display: openingNotification ? "none" : "contents" }}>
        <Suspense fallback={<><ChatHeader onToggleNav={onToggleNav} /><p className="sync-empty">{t("Loading…")}</p></>}>
          <Conversation key={selected.id + "/" + target.conversation} environment={selected} current={current!}
            detail={detail} details={details} draftAttachments={draftAttachments} onToggleNav={onToggleNav} onError={onError} onRecoverDraft={onRecoverDraft}
            onSelectConversation={(conversation) => {
              const desktopDraft = detail.channel ? target.desktopDraft :
                captureMigrationDraft(`${target.environment}/${target.conversation}`) ?? target.desktopDraft;
              connections.setTarget({ environment: target.environment, conversation, botId: detail.botId, desktopDraft });
            }}
            focusMessage={item?.item?.kind === "question" ? target.item : target.message} />
        </Suspense>
      </div> : !openingNotification && <p className="sync-empty">{t(checkingCache ? "Loading…" : statusText)}</p>}
  </main>;
}

export function useDesktopHistorySearch(connections: DesktopConnections, query: string) {
  return useDeviceHistorySearch(connections.entries, connections.status, query);
}

export function desktopCreationTargets(connections: DesktopConnections) {
  return connections.entries.map((entry) => {
    const current = connections.status[entry.id];
    return { value: entry.id, label: entry.name,
      online: !!current?.connection && !!current.fence && !!current.shell?.environmentPermissions?.includes("create_bot"),
      engines: current?.shell?.creation?.engines ?? [], defaultEngine: current?.shell?.creation?.defaultEngine ?? "" };
  });
}

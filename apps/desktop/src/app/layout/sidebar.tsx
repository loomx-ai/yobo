import { useContext, useState, useRef, useEffect, type DragEvent, type MouseEvent, type KeyboardEvent, type ReactNode } from "react";
import { Search, Plus, X, Settings as SettingsIcon, LayoutGrid, ChevronRight, User, CircleUserRound, LogOut, FolderPlus, Laptop, Monitor } from "lucide-react";
import type { Bot, BotGroup, LoomxAccountStatus, State } from "../../../../shared/schema";
import { api } from "../../../../shared/api";
import { assertCacheFence, randomID, SyncError, type Command, type DeviceConnection, type Environment, type Receipt, type Shell } from "../../../../shared/device-sync";
import { Avatar } from "../../features/bots/identity/avatar";
import type { BotReplies } from "../../features/chat/transcript/reply-state";
import { AccountAvatar, useAccountName } from "../../features/account/account-profile";
import { IconButton } from "../../components/icon-button";
import { LocaleContext, useSearchMatcher, useT } from "../../i18n";
import { formatSyncedWorkResult } from "../../features/routines/work-messages";
import { PanelResizer } from "../../components/layout/panel-resizer";
import { GROUP_RENAME_KEY, SidebarMenu, type SidebarItem, type SidebarTarget, type SidebarDialog as Dialog } from "./sidebar-menu";
import { MigrationDialog, migrationBlocker, type MigrationDialogRequest } from "../../features/devices/migration-dialog";
import type { conversationOwners } from "../../features/devices/migration";
import { CreateGroupDialog, SidebarDialog } from "./sidebar-dialog";
import { GroupNameEditor } from "./group-name-editor";
import { UpdateButton } from "../../features/updates/update-button";
import { useDesktopHistorySearch, type RemoteAddress, type RemoteBot, type useDesktopConnections } from "../../features/devices/desktop";
import {
  SIDEBAR_COLLAPSED,
  SIDEBAR_MIN,
  SIDEBAR_MAX,
  SIDEBAR_DEFAULT,
  sidebarWidth,
  type usePanels,
} from "../../components/layout/use-panels";

type RemoteDelete = { environment: Environment; command: Command<"bot.delete">; conversation?: string };
type PermissionCheck = { menu: SidebarTarget; connection: DeviceConnection; authority: string; result: "supported" | "unsupported" | "unavailable" };
type GroupEdit = { key: string; remote?: { environment: Environment; epoch: string } };
type SidebarBot = Pick<Bot, "id" | "pinned"> & { environment?: string };
const botDragType = "application/x-yobo-bot";

async function sendSidebarCommand(connection: DeviceConnection, command: Command) {
  const { commandId, expectedDataEpoch } = command;
  try {
    return await connection.json<Receipt>("/commands", command, AbortSignal.timeout(10000));
  } catch (error) {
    if (error instanceof SyncError && error.status < 500 && ![408, 429].includes(error.status)) throw error;
    return connection.json<Receipt>(`/commands/${commandId}?expectedDataEpoch=${expectedDataEpoch}`, undefined, AbortSignal.timeout(5000))
      .catch(() => { throw error; });
  }
}

export function Sidebar({
  state,
  replies,
  botId,
  remoteBots,
  owners,
  deviceConnections,
  remoteAddress,
  chooseRemote,
  unreadByBot,
  chooseBot,
  onCreate,
  onSettings,
  onConnectors,
  account,
  accountBusy,
  onSignIn,
  onSignOut,
  refresh,
  onError,
  panels,
}: {
  state: State;
  replies: BotReplies;
  botId: string;
  remoteBots: RemoteBot[];
  owners: ReturnType<typeof conversationOwners>;
  deviceConnections: ReturnType<typeof useDesktopConnections>;
  remoteAddress?: RemoteAddress;
  chooseRemote: (address: RemoteAddress) => void;
  unreadByBot: ReadonlySet<string>;
  chooseBot: (id: string) => void;
  onCreate: () => void;
  onSettings: () => void;
  onConnectors: () => void;
  account?: LoomxAccountStatus;
  accountBusy: boolean;
  onSignIn: () => void;
  onSignOut: () => void;
  refresh: () => Promise<unknown>;
  onError: (error: string) => void;
  panels: ReturnType<typeof usePanels>;
}) {
  const t = useT();
  const locale = useContext(LocaleContext);
  const signedIn = !!account?.userId;
  const accountName = useAccountName(account);
  const accountLabel = signedIn ? accountName : t("Sign in to LoomX");
  const [search, setSearch] = useState<string | null>(null);
  const historyHits = useDesktopHistorySearch(deviceConnections, search ?? "");
  const profileMenu = useRef<HTMLDivElement>(null);
  const addMenu = useRef<HTMLDivElement>(null);
  const [menu, setMenu] = useState<SidebarTarget | null>(null);
  const [permissionCheck, setPermissionCheck] = useState<PermissionCheck>();
  const [dialog, setDialog] = useState<(Dialog & { remoteDelete?: RemoteDelete }) | null>(null);
  const remoteDelete = dialog?.remoteDelete;
  const [createGroup, setCreateGroup] = useState<{ bot?: string; environment?: string }>();
  const [migrationDialog, setMigrationDialog] = useState<MigrationDialogRequest>();
  const [editingGroup, setEditingGroup] = useState<GroupEdit>();
  const [draggedBot, setDraggedBot] = useState<SidebarBot | null>(null);
  const [dropGroup, setDropGroup] = useState<string | null>(null);
  const housekeeper = state.bots.find((bot) => bot.id === state.assistant?.botId);
  const assistantName = t("Yobo · Assistant");
  const housekeeperReply = housekeeper && replies.get(housekeeper.id);
  const localGroups = state.botGroups ?? [];
  const groups = [...localGroups];
  if (state.bots.some((bot) => bot.id !== housekeeper?.id)) groups.splice(Math.max(0, Math.min(state.ungroupedIndex ?? groups.length, groups.length)), 0, { id: "ungrouped", name: t("Ungrouped") });
  const [collapsedGroups, setCollapsedGroups] = useState<Record<string, boolean>>(() => {
    try {
      const value = JSON.parse(localStorage.getItem("yobo-collapsed-groups") || "{}");
      return value && typeof value === "object" && !Array.isArray(value) ? value : {};
    } catch { return {}; }
  });
  useEffect(() => {
    localStorage.setItem("yobo-collapsed-groups", JSON.stringify(collapsedGroups));
  }, [collapsedGroups]);
  const matches = useSearchMatcher(search ?? "");
  const group = deviceConnections.group;
  const localEnvironment = group?.environmentId ?? "";
  const remoteRows = remoteBots.filter(({ bot, environment }) => owners.visible(environment.id, bot.value!.conversationId))
    .map((row) => {
      const { name, summary, summaryPresentation, migration, conversationId } = row.bot.value!;
      // Legacy hosts reserved the first Bot position for the non-migratable built-in assistant.
      const isAssistant = row.bot.value!.isAssistant ?? (row.bot.position === "000000" && !!conversationId && migration?.blocker === "migration_unavailable");
      return { ...row, isAssistant, displayName: isAssistant ? assistantName : name,
        summary: summaryPresentation ? formatSyncedWorkResult(summaryPresentation, summary, locale).text : summary };
    }).filter(({ bot, isAssistant, displayName, summary }) =>
      matches(bot.value!.name) || (isAssistant && matches(displayName)) || matches(summary ?? ""));
  const ungrouped = { id: "ungrouped", name: t("Ungrouped") };
  const remoteDevices = deviceConnections.entries.map((environment) => {
    const shell = deviceConnections.status[environment.id]?.shell;
    const fallback = new Map<string, BotGroup>();
    if (!shell?.botGroups) {
      for (const { bot, environment: owner } of remoteBots) {
        const { groupId, group: name } = bot.value!;
        if (owner.id === environment.id && groupId && name) fallback.set(groupId, { id: groupId, name });
      }
    }
    return {
      environment,
      rows: remoteRows.filter((row) => row.environment.id === environment.id),
      groups: (shell?.botGroups ?? [...fallback.values(), ungrouped]).map((group) => group.id === ungrouped.id ? ungrouped : group),
      online: !!deviceConnections.status[environment.id]?.connection,
    };
  });
  const paired = remoteDevices.length > 0;
  const localConversation = (bot: string) => state.conversations.find((c) => c.botId === bot && !c.source)?.id ?? "";
  const bots = state.bots.filter((b) => b.id !== housekeeper?.id && matches(b.name) && owners.visible(localEnvironment, localConversation(b.id)));
  const availability = (id: string, environment?: string) => environment ?
    remoteBots.find((row) => row.environment.id === environment && row.bot.id === id)?.bot.value?.migration : state.migrationBots?.[id];
  const deviceName = (id?: string) => id ? group?.members.find((member) => member.id === id)?.name ?? id : t("This device");
  const updateDevice = (name: string) => t("Update Yobo on {device}", { device: name });
  const groupingUnavailable = (environment: string, bot?: string) => {
    const current = deviceConnections.status[environment];
    if (!current?.connection || !current.fence) return t("Offline");
    if (!current.shell) return t("Loading…");
    if (!current.shell.botGroups) return updateDevice(deviceName(environment));
    // Bot rows can arrive through the stream before the next shell permissions snapshot.
    if (bot && current.shell.permissions[bot]?.includes("configure") === false) return "access_revoked";
    const phase = bot && availability(bot, environment)?.owner?.phase;
    if (phase && phase !== "active") return "migration_read_only";
  };
  const sendGroupCommand = async (environment: string, action: Pick<Extract<Command, { type: "bot.sidebar.move" }>, "type" | "payload"> | Pick<Extract<Command, { type: "bot.group.create" }>, "type" | "payload">, target: string, commandId = randomID()) => {
    const unavailable = groupingUnavailable(environment, target);
    const current = deviceConnections.status[environment];
    if (unavailable || !current?.connection || !current.shell) throw Error(unavailable || "Offline");
    return sendSidebarCommand(current.connection, { commandId, environmentId: environment, expectedDataEpoch: current.shell.cursor.dataEpoch, ...action, target });
  };
  const deletionUnavailable = (environment: string, bot: string) => {
    const current = deviceConnections.status[environment];
    if (!current?.connection || !current.fence) return t("Offline");
    if (!current.shell) return t("Loading…");
    const phase = availability(bot, environment)?.owner?.phase;
    if (phase && phase !== "active") return "migration_read_only";
  };
  const menuEnvironment = menu?.environment;
  const menuPeer = menuEnvironment ? deviceConnections.status[menuEnvironment] : undefined;
  const { connection, shell } = menuPeer ?? {};
  const epoch = shell?.cursor.dataEpoch;
  const authorization = shell?.cursor.authorizationVersion;
  const authority = `${epoch}/${authorization}`;
  const permission = menu?.kind === "group" ? "rename_bot_group" : "delete_bot";
  const unavailable = menu?.environment && (menu.kind === "group" ? groupingUnavailable(menu.environment) : deletionUnavailable(menu.environment, menu.item.id));
  const checkSupport = !!menuEnvironment && !unavailable && !shell?.environmentPermissions?.includes(permission);
  useEffect(() => {
    if (!checkSupport || !menu || !connection) return;
    // The live stream can resume without reloading the shell after a host upgrade.
    const controller = new AbortController();
    const finish = (result: PermissionCheck["result"]) => {
      if (!controller.signal.aborted) setPermissionCheck({ menu, connection, authority, result });
    };
    void connection.json<Pick<Shell, "cursor" | "environmentPermissions">>("/shell", undefined,
      AbortSignal.any([controller.signal, AbortSignal.timeout(5000)])).then(({ cursor, environmentPermissions }) => {
      if (cursor.environmentId !== menuEnvironment || cursor.scope !== "" || cursor.dataEpoch !== epoch ||
          cursor.authorizationVersion !== authorization) return finish("unavailable");
      finish(environmentPermissions?.includes(permission) ? "supported" : "unsupported");
    }).catch(() => finish("unavailable"));
    return () => controller.abort();
  }, [checkSupport, menu, connection, menuEnvironment, epoch, authorization, authority, permission]);
  const checked = permissionCheck?.menu === menu && permissionCheck.connection === connection && permissionCheck.authority === authority ?
    permissionCheck.result : undefined;
  const actionBlocked = unavailable ?? (!checkSupport || checked === "supported" ? undefined :
    checked === "unsupported" ? updateDevice(deviceName(menuEnvironment)) :
    checked === "unavailable" ? t("Connection failed. Try again.") : t("Loading…"));
  const sendRemoteEdit = async (environment: Environment, command: Command<"bot.group.rename" | "bot.delete">) => {
    const current = deviceConnections.status[environment.id];
    const blocked = command.type === "bot.group.rename" ? groupingUnavailable(environment.id) : deletionUnavailable(environment.id, command.target);
    if (blocked || !current?.connection || !current.fence || !current.shell) throw Error(blocked || "Offline");
    const host = current.connection.environment;
    if (host.profile !== environment.profile || host.publicKey !== environment.publicKey) throw Error("access_revoked");
    if (current.shell.cursor.dataEpoch !== command.expectedDataEpoch) throw Error("data_epoch_changed");
    await assertCacheFence(host, current.fence);
    return sendSidebarCommand(current.connection, command).catch((error: unknown) => {
      if (error instanceof SyncError && error.message === "unknown_command") throw Error(updateDevice(environment.name));
      throw error;
    });
  };
  const deleteRemoteBot = async ({ environment, command, conversation }: RemoteDelete) => {
    const current = deviceConnections.status[environment.id];
    const receipt = await sendRemoteEdit(environment, command);
    if (!receipt.botDeleted || receipt.commandId !== command.commandId || receipt.botId !== command.target) throw Error("connection_failed");
    deviceConnections.setTarget((selected) => selected?.environment === environment.id &&
      (selected.botId === command.target || selected.conversation === conversation ||
        (current.detail?.botId === command.target && current.detail.cursor.scope === selected.conversation)) ? undefined : selected);
  };
  const machineKey = (environment = "") => "machine/" + environment;
  const groupKey = (id: string, environment?: string) => environment ? `group/${environment}/${id}` : id;
  const beginGroupEdit = (id: string, environment?: string) => {
    if (id === ungrouped.id) return;
    const key = groupKey(id, environment);
    if (environment) {
      const peer = deviceConnections.status[environment];
      const blocked = groupingUnavailable(environment);
      if (blocked || !peer?.connection || !peer.shell) return onError(blocked || "Offline");
      setEditingGroup({ key, remote: { environment: peer.connection.environment, epoch: peer.shell.cursor.dataEpoch } });
    } else setEditingGroup({ key });
    if (collapsedNav) setNavWidth(SIDEBAR_DEFAULT);
  };
  const saveGroupName = async (edit: GroupEdit, id: string, name: string) => {
    if (!edit.remote) {
      await api(`/bot-groups/${id}`, { name }, "PATCH");
      await refresh();
      return;
    }
    const { environment, epoch } = edit.remote;
    const commandId = randomID();
    const result = await sendRemoteEdit(environment, { commandId, environmentId: environment.id, expectedDataEpoch: epoch,
      type: "bot.group.rename", target: id, payload: { name } });
    if (result.commandId !== commandId || result.groupId !== id) throw Error("connection_failed");
  };
  const openDestination = (id: string, environment?: string) => setCollapsedGroups((value) => ({
    ...value, [machineKey(environment)]: false, [groupKey(id || "ungrouped", environment)]: false,
  }));
  const moveBotToGroup = ({ id, pinned, environment }: SidebarBot, group: string, unpin = false) => {
    const groupId = group === ungrouped.id ? "" : group;
    const update = environment ? sendGroupCommand(environment, { type: "bot.sidebar.move", payload: { groupId, ...(unpin && pinned && { unpin: true }) } }, id) :
      api(`/bots/${id}/sidebar`, { groupId, ...(unpin && { pinned: false }) }, "PATCH").then(refresh);
    void update.then(() => openDestination(groupId, environment)).catch((e: Error) => onError(e.message));
  };
  const migrationMenu = menu?.kind === "bot" && group?.members.length ? (() => {
    const from = menu.environment ?? localEnvironment;
    const sourcePeer = group.members.find((member) => member.id === from);
    const choices = group.members.filter((member) => member.id !== from).map((member) => ({
      id: member.id, name: member.name, unavailable: !member.online ? "Offline" : !member.migration ? "Update required" : undefined,
    }));
    const local = menu.environment ? [{ id: localEnvironment, name: t("This device"), local: true }] : [];
    const source = { id: menu.item.id, environment: menu.environment, conversation: menu.conversation,
      name: menu.item.name, deviceName: deviceName(menu.environment) };
    return {
      choices: [...local, ...choices].sort((a, b) => Number(!!("unavailable" in a && a.unavailable)) - Number(!!("unavailable" in b && b.unavailable))),
      blocked: sourcePeer && !sourcePeer.online ? "Offline" : sourcePeer && !sourcePeer.migration ? updateDevice(sourcePeer.name) :
        migrationBlocker(availability(source.id, source.environment)?.blocker),
      onChoose: (target: MigrationDialogRequest["target"]) => {
        setMenu(null);
        setMigrationDialog({ source, target });
      },
    };
  })() : undefined;
  const { navWidth, setNavWidth, collapsedNav, setResizingNav } = panels;
  const openMenu = (event: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>, target: SidebarItem) => {
    if ("key" in event) {
      if (event.key === GROUP_RENAME_KEY && target.kind === "group" && target.item.id !== ungrouped.id) {
        const owner = target.environment;
        // If support is uncertain, open the menu to check the host and explain any restriction.
        if (!owner || (!groupingUnavailable(owner) && deviceConnections.status[owner]?.shell?.environmentPermissions?.includes("rename_bot_group"))) {
          event.preventDefault();
          beginGroupEdit(target.item.id, owner);
          return;
        }
      } else if (event.key !== "ContextMenu" && !(event.shiftKey && event.key === "F10")) return;
    }
    event.preventDefault();
    event.stopPropagation();
    const rect = event.currentTarget.getBoundingClientRect();
    setMenu({ ...target, trigger: event.currentTarget, x: "clientX" in event && event.clientX ? event.clientX : rect.left + 20, y: "clientY" in event && event.clientY ? event.clientY : rect.bottom });
  };
  const startBotDrag = (event: DragEvent, bot: SidebarBot, name: string) => {
    event.dataTransfer.setData(botDragType, bot.id);
    event.dataTransfer.effectAllowed = "move";
    const preview = document.createElement("div");
    preview.className = "bot-drag-preview";
    preview.setAttribute("aria-hidden", "true");
    const avatar = event.currentTarget.querySelector(".avatar")!.cloneNode(true);
    const label = document.createElement("span");
    label.textContent = name;
    preview.append(avatar, label);
    document.body.append(preview);
    event.dataTransfer.setDragImage(preview, 42, 47);
    requestAnimationFrame(() => preview.remove());
    setDraggedBot(bot);
  };
  const endBotDrag = () => { setDraggedBot(null); setDropGroup(null); };
  const dragging = (id: string, environment?: string) => draggedBot?.id === id && draggedBot.environment === environment;
  const botRow = (b: Bot) => {
    const reply = replies.get(b.id);
    const unread = unreadByBot.has(b.id);
    const last = state.messages.findLast((m) => (!m.exchangeKind || m.exchangeKind === "reply") && state.conversations.some((c) => c.id === m.conversationId && c.botId === b.id));
    const fromDingTalk = last && state.conversations.some((c) => c.id === last.conversationId && c.source?.startsWith("dingtalk:"));
    return <button className={"bot-row " + (b.id === botId ? "active " : "") + (dragging(b.id) ? "dragging" : "")} key={b.id}
      draggable onDragStart={(e) => startBotDrag(e, b, b.name)} onDragEnd={endBotDrag}
      onClick={() => chooseBot(b.id)} title={b.name} aria-label={b.name} aria-haspopup="menu"
      aria-description={[reply?.action && t(reply.action), unread && t("Unread messages")].filter(Boolean).join(" · ") || undefined}
      aria-current={b.id === botId ? "page" : undefined}
      onContextMenu={(e) => openMenu(e, { kind: "bot", item: b })}
      onKeyDown={(e) => openMenu(e, { kind: "bot", item: b })}>
      <div className="avatar-wrap"><Avatar bot={b} size={40} activity={reply?.activity ?? "idle"} /></div>
      <span className="bot-text"><strong>{b.name}</strong><small>{reply?.action ? t(reply.action) : last?.text ? (fromDingTalk ? t("DingTalk") + " · " : "") + last.text : b.role || t("Start a conversation")}</small></span>
      {unread && <span className="unread-dot" aria-hidden="true" />}
    </button>;
  };
  const remoteBotRow = ({ environment, bot, host, online, displayName, isAssistant, summary }: typeof remoteRows[number]) => {
    const { name, conversationId, unread, color, activeRuns, groupId, pinned } = bot.value!;
    const selectedDetail = deviceConnections.status[environment.id]?.detail;
    const selected = remoteAddress?.environment === environment.id && (remoteAddress.conversation === conversationId ||
      remoteAddress.botId === bot.id || (selectedDetail?.cursor.scope === remoteAddress.conversation && selectedDetail.botId === bot.id));
    const label = [displayName, host, !online && t("Offline")].filter(Boolean).join(" · ");
    const target: SidebarItem = { kind: "bot", item: { id: bot.id, name, groupId, pinned }, environment: environment.id, conversation: conversationId };
    const draggable = !isAssistant && !groupingUnavailable(environment.id, bot.id);
    return <button key={environment.id + "/" + bot.id} className={"bot-row " + (selected ? "active " : "") + (dragging(bot.id, environment.id) ? "dragging" : "")}
      draggable={draggable} onDragStart={draggable ? (e) => startBotDrag(e, { id: bot.id, pinned, environment: environment.id }, displayName) : undefined} onDragEnd={endBotDrag}
      aria-label={label} aria-current={selected ? "page" : undefined} title={label}
      aria-haspopup={isAssistant ? undefined : "menu"} onContextMenu={isAssistant ? undefined : (event) => openMenu(event, target)}
      onKeyDown={isAssistant ? undefined : (event) => openMenu(event, target)}
      onClick={() => chooseRemote({ environment: environment.id, conversation: conversationId, botId: bot.id })}>
      <div className="avatar-wrap"><Avatar bot={{ id: bot.id, color, avatar: bot.value?.avatar }} size={40} activity={activeRuns ? "working" : "idle"} /></div>
      <span className="bot-text"><strong>{displayName}</strong><small>{summary || t("Start a conversation")}</small></span>
      {unread > 0 && <span className="unread-dot" aria-hidden="true" />}
    </button>;
  };
  const renderMachine = (name: string, contents: ReactNode, environment?: string, online = true) => {
    const key = machineKey(environment);
    const collapsed = !search && collapsedGroups[key] === true;
    const Icon = environment ? Monitor : Laptop;
    return <section key={key} className="sidebar-machine" aria-label={name}>
      <button className="section-label group-label machine-label" type="button" title={name} aria-label={name}
        aria-description={online ? undefined : t("Offline")} aria-expanded={!collapsed} aria-controls={"bots-" + key}
        onClick={() => setCollapsedGroups((value) => ({ ...value, [key]: !collapsed }))}>
        <Icon size={15} aria-hidden="true" /><span>{name}</span>{!online && <small>{t("Offline")}</small>}
        <ChevronRight size={15} className="machine-disclosure" aria-hidden="true" />
      </button>
      <div id={"bots-" + key} className="machine-groups" hidden={collapsed}>{contents}</div>
    </section>;
  };
  const renderGroups = (remote?: typeof remoteDevices[number]) => {
    const available = remote?.groups ?? groups;
    const environment = remote?.environment.id;
    const movingBot = draggedBot && draggedBot.environment === environment &&
      (!environment || !groupingUnavailable(environment, draggedBot.id)) ? draggedBot : undefined;
    const assistant = remote?.rows.find(({ isAssistant }) => isAssistant);
    const remoteGroupRows = remote?.rows.filter(({ isAssistant }) => !isAssistant);
    const pinned = remoteGroupRows ? remoteGroupRows.filter(({ bot }) => bot.value!.pinned).map(remoteBotRow) : bots.filter((bot) => bot.pinned).map(botRow);
    const belongs = (groupId: string | undefined, group: BotGroup) =>
      (groupId && available.some((candidate) => candidate.id === groupId) ? groupId : ungrouped.id) === group.id;
    return <>
      {assistant && remoteBotRow(assistant)}
      {pinned.length > 0 && <><div className="section-label">{t("Pinned")}</div>{pinned}</>}
      {available.map((group) => {
        const members = remoteGroupRows ? remoteGroupRows.filter(({ bot }) => !bot.value!.pinned && belongs(bot.value!.groupId, group)).map(remoteBotRow) :
          bots.filter((bot) => !bot.pinned && belongs(bot.groupId, group)).map(botRow);
        if (!movingBot && (search || remote && group.id === ungrouped.id) && members.length === 0) return null;
        const key = groupKey(group.id, environment);
        const collapsed = !search && collapsedGroups[key] === true;
        const edit = editingGroup?.key === key ? editingGroup : undefined;
        const canRename = group.id !== ungrouped.id;
        const openGroupMenu = remote && !canRename ? undefined :
          (e: MouseEvent<HTMLElement> | KeyboardEvent<HTMLElement>) => openMenu(e, { kind: "group", item: group, environment });
        return <section className={"bot-group " + (movingBot && dropGroup === key ? "drop-target" : "")} key={key} aria-label={group.name} tabIndex={-1}
          onContextMenu={edit ? undefined : openGroupMenu}
          onDragOver={movingBot ? (e) => {
            if (!e.dataTransfer.types.includes(botDragType)) return;
            e.preventDefault();
            e.dataTransfer.dropEffect = "move";
            setDropGroup(key);
          } : undefined}
          onDragLeave={movingBot ? (e) => {
            if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setDropGroup((value) => value === key ? null : value);
          } : undefined}
          onDrop={movingBot ? (e) => {
            if (e.dataTransfer.getData(botDragType) !== movingBot.id) return;
            e.preventDefault();
            e.stopPropagation();
            endBotDrag();
            moveBotToGroup(movingBot, group.id, true);
          } : undefined}>
          {edit ? <GroupNameEditor name={group.name}
            onSave={(name) => saveGroupName(edit, group.id, name)}
            onDone={(restoreFocus) => {
              setEditingGroup((current) => current === edit ? undefined : current);
              if (restoreFocus) requestAnimationFrame(() => {
                if (document.activeElement === document.body) document.getElementById("group-label-" + key)?.focus({ preventScroll: true });
              });
            }} /> :
            <button id={"group-label-" + key} className="section-label group-label" aria-haspopup={openGroupMenu ? "menu" : undefined} title={group.name} aria-label={group.name}
              data-menu-open={menu?.kind === "group" && menu.environment === environment && menu.item.id === group.id || undefined}
              aria-keyshortcuts={canRename ? GROUP_RENAME_KEY : undefined}
              aria-expanded={!collapsed} aria-controls={"bot-group-" + key}
              onClick={() => setCollapsedGroups((value) => ({ ...value, [key]: !collapsed }))}
              onContextMenu={openGroupMenu} onKeyDown={openGroupMenu}>
              <span>{group.name}</span><span className="group-indicator" aria-hidden="true">
                {collapsed && <span className="group-count">{members.length}</span>}
                <ChevronRight size={15} />
              </span>
            </button>}
          <div id={"bot-group-" + key} className="group-content" aria-hidden={collapsed} inert={collapsed}>
            <div className="group-items">
              {members}
              {!paired && !search && members.length === 0 && <p className="group-empty">{t("Drag Bots here")}</p>}
            </div>
          </div>
        </section>;
      })}
    </>;
  };
  return (
    <aside className="sidebar" id="sidebar">
      <div className="sidebar-top">
        <div className="row">
          <IconButton
            icon={Search}
            label={t("Search Bots")}
            onClick={() => {
              if (collapsedNav) setNavWidth(SIDEBAR_DEFAULT);
              setSearch(search === null ? "" : null);
            }}
          />
          <button className="icon-button sidebar-add-trigger" type="button" aria-label={t("Add")} title={t("Add")}
            popoverTarget="sidebar-add-menu"><Plus size={18} /></button>
          <div className="floating-menu sidebar-add-menu" popover="auto" id="sidebar-add-menu" ref={addMenu}>
            <button type="button" aria-label={t("Create Bot")} onClick={() => { addMenu.current?.hidePopover(); onCreate(); }}>
              <Plus size={17} />{t("Create Bot")}
            </button>
            <button type="button" onClick={() => { addMenu.current?.hidePopover(); setCreateGroup({}); }}>
              <FolderPlus size={17} />{t("Create group")}
            </button>
          </div>
        </div>
      </div>
      {housekeeper && (
        <button
          className={"housekeeper " + (botId === housekeeper.id ? "active" : "")}
          onClick={() => chooseBot(housekeeper.id)}
          aria-label={t("Chat with Yobo")}
          aria-description={[housekeeperReply?.action && t(housekeeperReply.action), unreadByBot.has(housekeeper.id) && t("Unread messages")].filter(Boolean).join(" · ") || undefined}
          title={t("Chat with Yobo")}
          aria-current={botId === housekeeper.id ? "page" : undefined}
        >
          <Avatar bot={housekeeper} size={58} activity={housekeeperReply?.activity ?? "idle"} />
          <span>{assistantName}</span>
          {unreadByBot.has(housekeeper.id) && <span className="unread-dot" aria-hidden="true" />}
        </button>
      )}
      {search !== null && (
        <div className="search">
          <Search size={15} />
          <input
            autoFocus
            aria-label={t("Search Bots")}
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("Search Bots…")}
          />
          <IconButton icon={X} label={t("Close search")} onClick={() => setSearch(null)} />
        </div>
      )}
      <nav className="bot-list" aria-label={t("Bots")}>
        {paired ? (!search || bots.length > 0) && renderMachine(t("This device"), renderGroups()) : renderGroups()}
        {remoteDevices.filter((device) => !search || device.rows.length > 0).map((device) =>
          renderMachine(device.environment.name, renderGroups(device), device.environment.id, device.online))}
        {search && historyHits.length > 0 && <section aria-label={t("Search results")} className="remote-history-results">
          {historyHits.map(({ address, text, host, coverage }) => <button key={`${address.environment}/${address.message}`}
            type="button" className="bot-row" onClick={() => chooseRemote(address)}>
            <span className="bot-text"><strong>{text || t("Conversation")}</strong><small>{coverage ? `${host} · ${t(coverage)}` : host}</small></span>
          </button>)}
        </section>}
      </nav>
      {menu && <SidebarMenu target={menu} migration={migrationMenu}
        groups={menu.kind === "bot" && menu.environment ? remoteDevices.find(({ environment }) => environment.id === menu.environment)?.groups ?? [] : groups}
        moveBlocked={menu.kind === "bot" && menu.environment ? groupingUnavailable(menu.environment, menu.item.id) : undefined}
        deleteBlocked={menu.kind === "bot" ? actionBlocked : undefined}
        renameBlocked={menu.kind === "group" ? actionBlocked : undefined}
        onClose={() => setMenu(null)} onDialog={(value) => {
        setMenu(null);
        if (value.kind === "create-group") {
          if (paired && menu.kind === "bot") {
            setCreateGroup({ bot: value.id, environment: menu.environment ?? "" });
            return;
          }
          void api<BotGroup>("/bot-groups", { name: t("New group"), botId: value.id }).then(async (group) => {
            await refresh();
            setSearch(null);
            beginGroupEdit(group.id);
          }).catch((e) => onError((e as Error).message));
        } else if (value.kind === "rename-group") beginGroupEdit(value.id, menu.environment);
        else if (value.kind === "delete-bot" && menu.kind === "bot" && menu.environment) {
          const current = deviceConnections.status[menu.environment];
          if (!current?.connection || !current.shell) return;
          setDialog({ ...value, remoteDelete: { environment: current.connection.environment, conversation: menu.conversation,
            command: { commandId: randomID(), environmentId: menu.environment, expectedDataEpoch: current.shell.cursor.dataEpoch,
              type: "bot.delete", target: value.id, payload: {} } } });
        } else setDialog(value);
      }}
        onMove={(id) => {
          if (menu.kind !== "bot") return;
          setMenu(null);
          moveBotToGroup({ ...menu.item, environment: menu.environment }, id);
        }}
        onUpdate={(path, value) => {
          setMenu(null);
          void api(path, value, "PATCH").then(refresh).catch((e) => onError((e as Error).message));
        }} />}
      {dialog && <SidebarDialog dialog={dialog} onClose={() => setDialog(null)} refresh={refresh}
        remoteDelete={remoteDelete && { device: remoteDelete.environment.name, submit: () => deleteRemoteBot(remoteDelete) }} />}
      {createGroup && <CreateGroupDialog owner={createGroup.environment}
        devices={[{ value: "", label: t("This device") }, ...remoteDevices.map(({ environment }) => ({
          value: environment.id, label: environment.name, unavailable: groupingUnavailable(environment.id, createGroup.bot),
        }))]}
        onClose={() => setCreateGroup(undefined)}
        onCreate={async (name, environment, commandId) => {
          let id: string;
          if (environment) {
            const result = await sendGroupCommand(environment, { type: "bot.group.create", payload: { name } }, createGroup.bot ?? "", commandId);
            if (!result.groupId) throw Error("connection_failed");
            id = result.groupId;
          } else {
            id = (await api<BotGroup>("/bot-groups", { name, botId: createGroup.bot })).id;
            await refresh().catch((e) => onError((e as Error).message));
          }
          setSearch(null);
          if (collapsedNav) setNavWidth(SIDEBAR_DEFAULT);
          openDestination(id, environment);
        }} />}
      {migrationDialog && <MigrationDialog key={`${migrationDialog.source.environment ?? "local"}/${migrationDialog.source.id}/${migrationDialog.target.id}`} request={migrationDialog}
        blocked={availability(migrationDialog.source.id, migrationDialog.source.environment)?.blocker}
        routineCount={availability(migrationDialog.source.id, migrationDialog.source.environment)?.routines ?? 0}
        connection={migrationDialog.source.environment ? deviceConnections.status[migrationDialog.source.environment]?.connection : undefined}
        refresh={refresh} onClose={() => setMigrationDialog(undefined)} />}
      <div className="sidebar-bottom">
        <button
          className={signedIn ? "profile-button" : "profile-button profile-guest"}
          aria-label={t("Personal space menu")}
          aria-description={accountLabel}
          title={accountLabel}
          popoverTarget="profile-menu"
        >
          {signedIn ? <><AccountAvatar url={account?.avatarUrl} /><span className="profile-name">{accountLabel}</span></> : <User size={18} aria-hidden="true" />}
        </button>
        <UpdateButton botId={botId} address={botId && localEnvironment ? `${localEnvironment}/${localConversation(botId)}` : ""} />
        <IconButton icon={LayoutGrid} label={t("Apps")} onClick={onConnectors} />
        <div
          className="floating-menu profile-menu"
          id="profile-menu"
          popover="auto"
          ref={profileMenu}
          aria-label={t("Personal space")}
        >
          <button
            onClick={() => {
              profileMenu.current?.hidePopover();
              onSettings();
            }}
          >
            <SettingsIcon size={17} />
            {t("Settings")}
          </button>
          <button disabled={accountBusy} onClick={() => {
            profileMenu.current?.hidePopover();
            if (signedIn) onSignOut();
            else onSignIn();
          }}>
            {signedIn ? <LogOut size={17} /> : <CircleUserRound size={17} />}
            {t(signedIn ? "Sign out" : "Sign in")}
          </button>
        </div>
      </div>
      <PanelResizer
        className="sidebar-resizer"
        side="right"
        label={t("Resize sidebar")}
        controls="sidebar"
        min={SIDEBAR_COLLAPSED}
        max={SIDEBAR_MAX}
        value={navWidth}
        valueText={collapsedNav ? t("Icon bar") : undefined}
        onResize={(value) => setNavWidth(sidebarWidth(value))}
        onResizingChange={setResizingNav}
        onReset={() => setNavWidth(SIDEBAR_DEFAULT)}
        onKeyDown={(e) => {
          let next: number;
          if (e.key === "ArrowLeft")
            next = navWidth <= SIDEBAR_MIN ? SIDEBAR_COLLAPSED : navWidth - 16;
          else if (e.key === "ArrowRight") next = collapsedNav ? SIDEBAR_MIN : navWidth + 16;
          else if (e.key === "Home") next = SIDEBAR_COLLAPSED;
          else if (e.key === "End") next = SIDEBAR_MAX;
          else return;
          e.preventDefault();
          setNavWidth(sidebarWidth(next));
        }}
      />
    </aside>
  );
}

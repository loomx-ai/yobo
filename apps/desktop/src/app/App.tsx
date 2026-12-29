import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertCircle, LoaderCircle, X } from "lucide-react";
import { api } from "../../../shared/api";
import type { AppRef, Bot } from "../../../shared/schema";
import { LocaleContext, translator, translateError } from "../i18n";
import { IconButton } from "../components/icon-button";
import { Modal } from "../components/modal";
import { ChatWorkspace } from "../features/chat/local/chat-workspace";
import { currentBotReplies } from "../features/chat/transcript/reply-state";
import { DingTalkConversation } from "../features/channels/dingtalk/dingtalk-conversation";
import type { ChannelEntry } from "../features/channels/dingtalk/channel-model";
import { BotModal } from "../features/bots/identity/bot-modal";
import { readyAvatarAgents } from "../features/bots/identity/avatar-editor";
import { BotDetails } from "../features/bots/details/bot-details";
import { DetailsPanel } from "../features/bots/details/details-panel";
import { BotInstructionsModal } from "../features/bots/identity/bot-instructions-modal";
import { modelCatalog } from "../features/bots/models/model-catalog";
import { SettingsModal } from "../features/settings/settings-modal";
import { SignInModal } from "../features/account/sign-in-modal";
import { SignOutModal } from "../features/account/sign-out-modal";
import { useLoomxAccount } from "../features/account/use-loomx-account";
import { ConnectorModal } from "../features/connectors/connector-modal";
import { usePreferences } from "../features/settings/use-preferences";
import { useFilePreview } from "../features/files/use-file-preview";
import { getDesktop, usageAction, type AssistantNotificationTarget } from "../platform/desktop";
import { usePendingOutboxes } from "../platform/devices/outbox";
import { Sidebar } from "./layout/sidebar";
import { desktopCreationTargets, DesktopDeviceSessions, DesktopRemoteConversation, useDesktopConnections, type RemoteAddress } from "../features/devices/desktop";
import { DesktopImportedHistory } from "../features/devices/local-handoff";
import { carryMigrationDraft, conversationOwners, stageMigrationDraft } from "../features/devices/migration";
import { randomID } from "../../../shared/device-sync";
import { usePanels } from "../components/layout/use-panels";
import { localizeWorkMessages } from "../features/routines/work-messages";
import { useWorkspace } from "./state/use-workspace";
import { Statistics } from "../features/settings/statistics";
import { TranscriptVisible, useUnreadBots } from "../features/chat/transcript/use-unread-messages";
import logo from "../../../../assets/brand/yobo-logo.png";

// The shell owns navigation and presentation. Server state belongs to the
// workspace store; draft/send/scroll state belongs to the chat feature.
export function App() {
  const {
    data: snapshot, selectPage, navigate,
    offline,
    error: connectionError,
    settingsDraft,
    refresh,
    saveSettings,
  } = useWorkspace();
  const [error, setError] = useState("");
  const devices = useDesktopConnections();
  const remote = devices.target;
  const [botId, setBotId] = useState(localStorage.getItem("yobo-bot") || "");
  const [navigationVersion, setNavigationVersion] = useState(0);
  const [showDetails, setShowDetails] = useState(false);
  const [remoteDetailsTarget, setRemoteDetailsTarget] = useState<HTMLDivElement | null>(null);
  const [detailTab, setDetailTab] = useState<"overview" | "files">("overview");
  const [settingsEntry, setSettingsEntry] = useState<{ initialAgent?: string; channelBot?: string; channelEntry?: ChannelEntry }>();
  const showSettings = !!settingsEntry;
  const [channelView, setChannelView] = useState<{ id: string; archived: boolean }>();
  const [assistantTarget, setAssistantTarget] = useState<AssistantNotificationTarget & { conversationId?: string }>();
  const [showSignIn, setShowSignIn] = useState(false);
  const [signOutUser, setSignOutUser] = useState<string>();
  const locale = usePreferences({ ...snapshot?.state.settings, ...settingsDraft });
  const data = useMemo(() => snapshot && {
    ...snapshot, state: { ...snapshot.state, messages: localizeWorkMessages(snapshot.state, locale) },
  }, [snapshot, locale]);
  const account = useLoomxAccount(!!data, refresh);
  const signedIn = !!account.status?.userId;
  const requestSignOut = () => setSignOutUser(account.status?.userId);
  const [connectors, setConnectors] = useState<{ open: boolean; botId?: string; appId?: string; connectOnOpen?: boolean }>({ open: false });
  const [skillDraft, setSkillDraft] = useState<{ conversationId: string; text: string; ref: AppRef }>();
  const signInOpen = !signedIn && showSignIn;
  const closeConnectors = () => setConnectors((value) => ({ ...value, open: false }));
  const signInWasOpen = useRef(false);
  useEffect(() => {
    if (signedIn) {
      setShowSignIn(false);
      if (signInWasOpen.current) {
        void getDesktop()?.returnFromLoomxSignIn().catch((e: Error) => setError(e.message));
      }
    }
    signInWasOpen.current = signInOpen;
  }, [signedIn, signInOpen]);
  const [editBot, setEditBot] = useState<Bot | null | undefined>();
  const [instructionBot, setInstructionBot] = useState<Bot>();
  const editingBot = editBot !== undefined || !!instructionBot;
  useEffect(() => {
    if (editingBot) usageAction("feature/bot_editor");
  }, [editingBot]);
  useEffect(() => {
    if (settingsEntry?.channelEntry) usageAction("feature/channel_setup");
  }, [settingsEntry]);
  const [mobileNav, setMobileNav] = useState(false);
  const [workdir, setWorkdir] = useState("");
  const [editPath, setEditPath] = useState(false);
  const detailTrigger = useRef<HTMLButtonElement>(null);
  const remoteDetailTrigger = useRef<HTMLButtonElement>(null);
  const activeDetailTrigger = remote ? remoteDetailTrigger : detailTrigger;
  const panels = usePanels();
  const {
    navWidth,
    collapsedNav,
    resizingNav,
    resizingDetails,
    visiblePanelWidth,
    setResizingDetails,
  } = panels;
  const files = useFilePreview(setError, () => {
    setShowDetails(true);
    setDetailTab("files");
  });
  const st = data?.state;
  const bot = st?.bots.find((b) => b.id === botId) || st?.bots[0];
  const assistant = st?.assistant?.botId === bot?.id ? st?.assistant : undefined;
  const conv = st?.conversations.find((c) => c.botId === bot?.id && !c.source);
  const channelConversations = st?.conversations.filter((c) => c.botId === bot?.id && c.source?.startsWith("dingtalk:")) ?? [];
  const channelConversation = channelConversations.find((c) => c.id === channelView?.id);
  const localScope = remote ? "" : channelConversation?.id ?? conv?.id ?? "";
  const pagePending = !!data?.page && data.page.conversation !== localScope;
  const target = assistantTarget?.botId === bot?.id ? assistantTarget?.messageId : undefined;
  const artifactsFor = !remote && showDetails && detailTab === "files" ? conv?.id : undefined;
  useEffect(() => { selectPage(localScope, target, artifactsFor); }, [localScope, target, artifactsFor, selectPage]);
  const movePage = (direction: "older" | "newer" | "latest") => {
    setAssistantTarget(undefined);
    void navigate(direction).catch((e: Error) => setError(e.message));
  };
  const page = pagePending ? undefined : data?.page;
  const history = {
    loadOlder: page?.before ? () => movePage("older") : undefined,
    loadNewer: page?.after ? () => movePage("newer") : undefined,
    jumpLatest: page?.after ? () => movePage("latest") : undefined,
  };
  const visibleConversation = remote?.conversation ?? channelConversation?.id ?? conv?.id;
  const previousConversation = useRef(visibleConversation);
  useEffect(() => {
    if (visibleConversation && previousConversation.current && previousConversation.current !== visibleConversation) {
      usageAction("conversation/switched");
    }
    previousConversation.current = visibleConversation;
  }, [visibleConversation]);
  useEffect(() => {
    setError((previous) => previous === "migration_read_only" ? "" : previous);
  }, [remote?.environment, visibleConversation]);
  const localEnvironment = devices.group?.environmentId ?? "";
  const owners = conversationOwners(st, localEnvironment, devices.bots);
  const localMigration = bot && st?.migrationBots?.[bot.id]?.owner;
  const lockedConversation = !!localMigration && localMigration.phase !== "active";
  const remoteMain = remote?.botId && devices.bots.find((row) => row.environment.id === remote.environment && row.bot.id === remote.botId)?.bot.value?.conversationId;
  const owner = remote ? owners.successor(remote.environment, remoteMain || remote.conversation) : conv && owners.successor(localEnvironment, conv.id);
  const reviewOwner = remote?.migrationReview ? owner : undefined;
  const previousOutboxes = usePendingOutboxes(devices.entries,
    owners.previousDevices(remote?.environment ?? localEnvironment, visibleConversation ?? ""));
  const successor = (channelView?.archived && channelConversation) || remote?.notification || remote?.migrationReview ? undefined : owner;
  const successorEnvironment = successor?.environmentId;
  const successorConversation = successor?.conversationId;
  const successorBot = successor?.botId;
  const successorConnection = successorEnvironment ? devices.status[successorEnvironment]?.connection : undefined;
  const oldEnvironment = remote?.environment;
  const oldConversation = remoteMain || remote?.conversation;
  const oldMessage = oldConversation === remote?.conversation ? remote?.message : undefined;
  const desktopDraft = remote?.desktopDraft;
  const originalAddress = (oldEnvironment ?? localEnvironment) + "/" + (oldConversation ?? conv?.id ?? "");
  const setRemote = devices.setTarget;
  useEffect(() => {
    if (!successorEnvironment || !successorConversation || !successorBot) return;
    const open = (message?: string) => {
      setChannelView(undefined);
      if (successorEnvironment === localEnvironment) {
        setRemote(undefined);
        setBotId(successorBot);
        if (message) setAssistantTarget({ botId: successorBot, messageId: message });
      } else setRemote({ environment: successorEnvironment, conversation: successorConversation, message });
    };
    if (!oldMessage) {
      carryMigrationDraft(originalAddress, successorEnvironment + "/" + successorConversation, desktopDraft);
      open();
      return;
    }
    const controller = new AbortController();
    const oldAddress = [oldEnvironment ?? "", oldConversation ?? "", oldMessage].map(encodeURIComponent).join("/");
    const path = `/conversations/${encodeURIComponent(successorConversation)}/migration-alias/${oldAddress}`;
    const alias = successorEnvironment === localEnvironment
      ? api<{ messageId: string }>("/device-sync" + path, undefined, "GET", controller.signal)
      : successorConnection?.json<{ messageId: string }>(path, undefined, controller.signal);
    void alias?.then(({ messageId }) => { if (!controller.signal.aborted) open(messageId); }).catch(() => {});
    return () => controller.abort();
  }, [localEnvironment, oldConversation, oldEnvironment, oldMessage, originalAddress, desktopDraft, setRemote, successorBot, successorConnection, successorConversation, successorEnvironment]);
  const channelIds = new Set(channelConversations.map((c) => c.id));
  const unreadChannelMessage = st?.messages.findLast((m) => m.unread && channelIds.has(m.conversationId));
  const channelMessage = unreadChannelMessage
    ?? st?.messages.findLast((m) => channelIds.has(m.conversationId));
  const channelApproval = st?.runs.find((r) => r.status === "waiting_approval" &&
    st.conversations.some((c) => c.id === r.conversationId && c.source?.startsWith("dingtalk:")) &&
    st.approvals.some((p) => p.runId === r.id && p.status === "pending"));
  const overlayOpen = mobileNav || showSettings || editBot !== undefined || !!instructionBot || connectors.open || signInOpen || !!signOutUser || editPath;
  const chatCovered = !!remote || overlayOpen;
  const unreadByBot = useUnreadBots(st, data?.page?.unread);
  const t = translator(locale);
  const returnToOwner = (text?: string) => {
    if (!reviewOwner) return;
    if (text) stageMigrationDraft(reviewOwner.environmentId + "/" + reviewOwner.conversationId, text);
    if (reviewOwner.environmentId === localEnvironment) {
      setRemote(undefined);
      setBotId(reviewOwner.botId);
    } else setRemote({ environment: reviewOwner.environmentId, conversation: reviewOwner.conversationId });
  };
  const migrationAction = reviewOwner ?
    <button className="secondary" onClick={() => returnToOwner()}>{t("Back to the migrated conversation")}</button> :
    previousOutboxes.length ? previousOutboxes.map((source) => <button key={source.environment + "/" + source.conversation}
      className="secondary" onClick={() => setRemote({ ...source, migrationReview: true })}>
      {t("Review messages queued on the previous device")}
      {previousOutboxes.length > 1 && " · " + devices.entries.find((entry) => entry.id === source.environment)?.name}
    </button>) : undefined;
  const errorT = (message: string) => translateError(message, locale);
  useEffect(() => {
    if (st && data) void modelCatalog.preload(st.bots, data.runtimes);
  }, [st?.bots, data?.runtimes]);
  const clearAssistantTarget = useCallback(() => setAssistantTarget(undefined), []);
  useEffect(() => getDesktop()?.onAssistantNotification?.((target) => {
    devices.setTarget(undefined);
    setBotId(target.botId);
    setChannelView(undefined);
    setMobileNav(false);
    setAssistantTarget(target);
    void refresh().catch(() => {});
  }), [refresh, devices.setTarget]);
  useEffect(() => getDesktop()?.onDeviceNotification?.((target) => {
    clearAssistantTarget();
    setChannelView(undefined);
    setMobileNav(false);
    devices.setTarget({ ...target, notification: randomID() });
  }), [clearAssistantTarget, devices.setTarget]);
  const closeDetails = useCallback(() => {
    files.clearPreview();
    setResizingDetails(false);
    setShowDetails(false);
    activeDetailTrigger.current?.focus();
  }, [files.clearPreview, setResizingDetails, activeDetailTrigger]);
  useEffect(() => {
    files.clearPreview();
    setDetailTab("overview");
    setResizingDetails(false);
  }, [bot?.id, conv?.id, remote?.environment, remote?.conversation, files.clearPreview, setResizingDetails]);
  useEffect(() => {
    if (!st || !bot) return;
    if (bot.id !== botId) setBotId(bot.id);
    setWorkdir(conv ? conv.workdir : st.settings.workdir);
  }, [bot?.id, conv?.id, st?.settings.workdir]);
  useEffect(() => {
    localStorage.setItem("yobo-bot", botId);
    localStorage.removeItem("yobo-conversation");
  }, [botId]);
  useEffect(() => {
    if (!showDetails) return;
    const handle = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !document.querySelector("dialog[open], [popover]:popover-open"))
        closeDetails();
    };
    window.addEventListener("keydown", handle);
    return () => window.removeEventListener("keydown", handle);
  }, [showDetails, closeDetails]);
  const openChannelConversation = (bot: string, conversation: string, archived = false) => {
    devices.setTarget(undefined);
    clearAssistantTarget();
    setBotId(bot);
    const phase = st?.migrationBots?.[bot]?.owner.phase;
    setChannelView({ id: conversation, archived: archived || phase === "retired" || phase === "recovery" });
    setMobileNav(false);
    closeDetails();
    setSettingsEntry(undefined);
  };
  const chooseBot = (id: string) => {
    devices.setTarget(undefined);
    clearAssistantTarget();
    setBotId(id);
    setChannelView(undefined);
    if (reviewOwner?.environmentId !== localEnvironment || reviewOwner.botId !== id)
      setNavigationVersion((version) => version + 1);
    setMobileNav(false);
  };
  const chooseRemote = (address: RemoteAddress) => {
    clearAssistantTarget();
    setChannelView(undefined);
    devices.setTarget(address);
    setMobileNav(false);
  };
  const chooseDir = async () => {
    const desktop = getDesktop();
    if (!desktop) {
      setEditPath(true);
      return;
    }
    try {
      const path = await desktop.chooseDirectory();
      if (path) setWorkdir(path);
    } catch (error) {
      setError((error as Error).message);
    }
  };
  const act = async (action: () => Promise<unknown>) => {
    try {
      await action();
      await refresh();
    } catch (error) {
      setError((error as Error).message);
    }
  };
  if (!data || !bot)
    return (
      <div className="startup">
        <img src={logo} width="56" alt={t("Yobo")} />
        <h1>{t("Yobo")}</h1>
        <p>{errorT(error || connectionError || "") || t("Connecting to your local assistant…")}</p>
        {error || connectionError ? (
          <button className="primary" onClick={() => location.reload()}>
            {t("Reconnect")}
          </button>
        ) : (
          <LoaderCircle className="spin" size={20} />
        )}
      </div>
    );
  const replies = currentBotReplies(data, channelConversation?.id ?? conv?.id);
  return (
    <LocaleContext value={locale}>
      <Statistics surface={signInOpen ? "account" : showSettings ? "settings" : editingBot ? "bots" :
        connectors.open ? "connectors" : channelView ? "channels" : remote ? "devices" :
        showDetails && detailTab === "files" ? "files" : assistant ? "assistant" : "chat"} />
      <div
        className={
          "app " +
          (showDetails ? "with-details " : "") +
          (collapsedNav ? "sidebar-collapsed " : "") +
          (resizingNav ? "resizing-sidebar " : "") +
          (resizingDetails ? "resizing-details " : "") +
          (mobileNav ? "nav-open" : "")
        }
        style={
          {
            "--sidebar-width": `${navWidth}px`,
            "--details-width": `${visiblePanelWidth}px`,
          } as React.CSSProperties
        }
      >
        <Sidebar
          state={data.state}
          replies={replies}
          botId={remote ? "" : bot.id}
          remoteBots={devices.bots}
          owners={owners}
          deviceConnections={devices}
          remoteAddress={remote}
          chooseRemote={chooseRemote}
          unreadByBot={unreadByBot}
          chooseBot={chooseBot}
          onCreate={() => {
            devices.botCreation.clearError();
            setEditBot(null);
          }}
          onSettings={() => setSettingsEntry({})}
          onConnectors={() => setConnectors({ open: true })}
          account={account.status}
          accountBusy={account.busy}
          onSignIn={() => setShowSignIn(true)}
          onSignOut={requestSignOut}
          refresh={refresh}
          onError={setError}
          panels={panels}
        />
        {mobileNav && (
          <button
            className="nav-dismiss"
            aria-label={t("Close sidebar")}
            onClick={() => setMobileNav(false)}
          />
        )}
        <DesktopDeviceSessions connections={devices} />
        <TranscriptVisible.Provider value={!overlayOpen && (!!remote || !lockedConversation)}>
          {remote && <DesktopRemoteConversation connections={devices} onError={setError} onToggleNav={() => setMobileNav(!mobileNav)}
            details={{ open: showDetails, target: remoteDetailsTarget, trigger: remoteDetailTrigger, toggle: () => setShowDetails(!showDetails) }}
            migrationAction={migrationAction} onRecoverDraft={reviewOwner ? returnToOwner : undefined} />}
          <ChatWorkspace {...history}
            replies={replies}
            hidden={!!remote || !!channelConversation || pagePending}
            navigationVersion={navigationVersion}
            data={data}
            bot={bot}
            importedHistory={conv && !remote && !channelConversation && !offline && devices.native && st?.handoffBots?.[bot.id] &&
              <DesktopImportedHistory key={conv.id} conversation={conv.id}
                refresh={refresh} openMessage={(messageId) => setAssistantTarget({ botId: bot.id, messageId })} />}
            assistant={assistant}
            assistantIntroVisible={!chatCovered && !channelConversation}
            onAssistantSettings={() => {
              files.clearPreview();
              setShowDetails(true);
              setDetailTab("overview");
            }}
            messageTargetId={assistantTarget?.botId === bot.id && !assistantTarget.conversationId && !chatCovered ? assistantTarget.messageId : undefined}
            onLocateHistory={messageId => setAssistantTarget({ botId: bot.id, messageId })}
            onMessageLocated={clearAssistantTarget}
            onOpenChannelEvidence={(conversationId, messageId) => {
              openChannelConversation(bot.id, conversationId);
              setAssistantTarget({ botId: bot.id, conversationId, messageId });
            }}
            offline={offline}
            readOnly={lockedConversation}
            environment={localEnvironment}
            migrationAction={migrationAction}
            locale={locale}
            workdir={workdir}
            chooseDir={chooseDir}
            showDetails={showDetails}
            detailTrigger={detailTrigger}
            refresh={refresh}
            onChooseBot={chooseBot}
            onToggleDetails={() => {
              files.clearPreview();
              setShowDetails(!showDetails || detailTab !== "overview");
              setDetailTab("overview");
            }}
            onHideDetails={() => setShowDetails(false)}
            onToggleNav={() => setMobileNav(!mobileNav)}
            onSettings={() => setSettingsEntry({})}
            onError={setError}
            previewFile={files.previewFile}
            skillDraft={skillDraft}
            onConnectors={(appId) => setConnectors({ open: true, appId })}
            channelHistoryUnread={!!unreadChannelMessage || !!data.page?.unread?.some(id => channelIds.has(id))}
            onChannelHistory={channelMessage && (() => openChannelConversation(bot.id, channelMessage.conversationId))}
          />
          {channelConversation && !remote && !pagePending && (
            <DingTalkConversation {...history}
              replies={replies}
              conversation={channelConversation}
              conversations={channelConversations}
              data={data}
              bot={bot}
              locale={locale}
              offline={offline}
              messageTargetId={assistantTarget?.conversationId === channelConversation.id && !chatCovered ? assistantTarget.messageId : undefined}
              onMessageLocated={clearAssistantTarget}
              onSelect={(id) => { clearAssistantTarget(); setChannelView((view) => view && { ...view, id }); }}
              onClose={() => { clearAssistantTarget(); setChannelView(undefined); }}
              onToggleNav={() => setMobileNav(!mobileNav)}
              onOpenFile={files.previewFile}
              onConnectors={(appId) => setConnectors({ open: true, appId })}
              onError={setError}
              refresh={refresh}
            />
          )}
        </TranscriptVisible.Provider>
        {remote ? <DetailsPanel showDetails={showDetails} closeDetails={closeDetails} panels={panels}>
          <div ref={setRemoteDetailsTarget} />
        </DetailsPanel> : <BotDetails
          onChannels={(entry) => setSettingsEntry({ channelBot: bot.id, channelEntry: entry })}
          channelsCovered={showSettings}
          onConnectors={(appId) => setConnectors({ open: true, botId: bot.id, appId })}
          onInstructions={() => setInstructionBot(bot)}
          bot={bot}
          assistant={showDetails ? assistant : undefined}
          accountId={account.status?.userId}
          routines={data.state.routines.filter((r) => r.botId === bot.id && !r.deleted)}
          offline={offline}
          runtime={data.runtimes.find((r) => r.engine === bot.engine)}
          avatarAgents={readyAvatarAgents(data.runtimes)}
          workdir={workdir}
          chooseDir={chooseDir}
          showDetails={showDetails}
          closeDetails={closeDetails}
          detailTab={detailTab}
          panels={panels}
          files={files}
          artifacts={data.state.files.filter(
            (file) => file.conversationId === conv?.id && file.kind === "artifact",
          )}
          locale={locale}
          refresh={refresh}
          onAgentSettings={() => setSettingsEntry({ initialAgent: bot.engine })}
          onError={setError}
        />}
        <ConnectorModal key={account.status?.userId || ""} open={connectors.open && !signInOpen}
          initialBotId={connectors.botId || bot.id} initialAppId={connectors.appId} connectOnOpen={connectors.connectOnOpen} state={data.state} refresh={refresh}
          signedIn={signedIn} onSignIn={(appId) => {
            if (appId) setConnectors((value) => ({ ...value, appId, connectOnOpen: true }));
            setShowSignIn(true);
          }} onClose={closeConnectors}
          onDraft={conv && !channelConversation ? (text, ref) => setSkillDraft({ conversationId: conv.id, text, ref }) : undefined}/>
        {signInOpen && (
          <SignInModal account={account} onClose={() => {
            setShowSignIn(false);
            closeConnectors();
          }} />
        )}
        {settingsEntry && (
          <SettingsModal
            {...settingsEntry}
            onOpenChannelConversation={openChannelConversation}
            deviceGroup={devices.group}
            onDeviceGroup={devices.applyGroup}
            snapshot={data}
            settings={{ ...data.state.settings, ...settingsDraft }}
            runtimes={data.runtimes}
            account={account.status}
            accountBusy={account.busy}
            onSignOut={requestSignOut}
            onClose={() => setSettingsEntry(undefined)}
            onSave={saveSettings}
            onRefresh={() => void act(() => api("/runtimes/detect", {}))}
            onPrepare={(engine) => void act(() => api("/runtimes/" + engine + "/prepare", {}))}
            onError={setError}
            onKey={async (key) => {
              await api("/runtimes/deepseek/auth", { key });
              await getDesktop()?.saveKey(key);
              await refresh();
            }}
          />
        )}
        {signOutUser && signOutUser === account.status?.userId && (
          <SignOutModal busy={account.busy} onClose={() => setSignOutUser(undefined)} onSignOut={account.signOut} />
        )}
        {instructionBot && (
          <BotInstructionsModal initial={instructionBot.instructions} offline={offline} onSave={async (instructions) => {
            await api("/bots/" + instructionBot.id + "/instructions", { instructions }, "PATCH");
            await refresh();
          }} onClose={() => setInstructionBot(undefined)} />
        )}
        {editBot !== undefined && (
          <BotModal
            initial={editBot}
            defaultBot={data.state.bots.at(-1)}
            defaultEngine={data.state.settings.defaultEngine || "codex"}
            onClose={() => setEditBot(undefined)}
            destinations={desktopCreationTargets(devices)}
            avatarSource={(device) => {
              if (!device) return readyAvatarAgents(data.runtimes);
              const connection = devices.status[device]?.connection;
              return connection ? { connection } : [];
            }}
            saveError={devices.botCreation.error ? t(devices.botCreation.error) : undefined}
            onSave={async (value, destination) => {
              if (destination) {
                const current = devices.status[destination];
                if (!current?.connection) return;
                const conversation = await devices.botCreation.create(current, { name: value.name, color: value.color, engine: value.engine, avatar: value.avatar });
                if (conversation) {
                  chooseRemote({ environment: destination, conversation });
                  setEditBot(undefined);
                }
                return;
              }
              const saved = await api<Bot>("/bots", value);
              await refresh();
              if (!editBot) chooseBot(saved.id);
              setEditBot(undefined);
            }}
          />
        )}
        {editPath && (
          <Modal title={t("Working directory")} onClose={() => setEditPath(false)}>
            <form
              className="modal-content"
              onSubmit={(event) => {
                event.preventDefault();
                setEditPath(false);
              }}
            >
              <label>
                {t("Absolute local path")}
                <input
                  autoFocus
                  value={workdir}
                  onChange={(event) => setWorkdir(event.target.value)}
                />
              </label>
              <p className="muted">{t("The agent starts in this directory and uses its own permission settings.")}</p>
              <button className="primary">{t("Use this directory")}</button>
            </form>
          </Modal>
        )}
        {channelApproval && !showSettings && channelApproval.conversationId !== channelConversation?.id && (
          <button className="secondary dingtalk-approval-shortcut" onClick={() => openChannelConversation(channelApproval.botId, channelApproval.conversationId)}>{t("DingTalk task needs approval")}</button>
        )}
        {error && (
          <div className="error-toast" role="alert">
            <AlertCircle size={17} />
            <span>{error === "storage_unavailable" ? t("Storage unavailable") : errorT(error)}</span>
            <IconButton icon={X} label={t("Dismiss error")} onClick={() => setError("")} />
          </div>
        )}
      </div>
    </LocaleContext>
  );
}

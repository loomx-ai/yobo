import searchAliases from "../../../../shared/locales/search-aliases.json" with { type: "json" };
import languageNames from "../../../../shared/locales/language-names.json" with { type: "json" };
import { useState, useRef, useEffect } from "react";
import {
  X,
  Settings as SettingsIcon,
  Bot,
  Folder,
  MessagesSquare,
  MonitorSmartphone,
} from "lucide-react";
import type { Settings, Runtime, LoomxAccountStatus, Snapshot } from "../../../../shared/schema";
import { Modal } from "../../components/modal";
import { Statistics } from "./statistics";
import { Select } from "../../components/select";
import { IconButton } from "../../components/icon-button";
import { SearchableSelect } from "../../components/searchable-select";
import { useErrorT, useT } from "../../i18n";
import { getDesktop, type BackgroundHostStatus } from "../../platform/desktop";
import { AgentSettings } from "./agent-settings";
import { AccountSettings } from "./account-settings";
import { DevicesSettings } from "./devices-settings";
import type { GroupStatus } from "../devices/desktop";
import { DingTalkChannels } from "../channels/dingtalk/dingtalk-channels";
import type { ChannelEntry } from "../channels/dingtalk/channel-model";
export function SettingsModal({
  settings,
  runtimes,
  account,
  accountBusy,
  onSignOut,
  onClose,
  onSave,
  onRefresh,
  onPrepare,
  onError,
  onKey,
  initialAgent,
  channelBot,
  channelEntry,
  onOpenChannelConversation,
  deviceGroup,
  onDeviceGroup,
  snapshot,
}: {
  settings: Settings;
  runtimes: Runtime[];
  account?: LoomxAccountStatus;
  accountBusy: boolean;
  onSignOut: () => void;
  onClose: () => void;
  onSave: (s: Partial<Settings>) => Promise<void>;
  onRefresh: () => Promise<Snapshot>;
  onPrepare: (engine: string) => Promise<void>;
  onError: (e: string) => void;
  onKey: (k: string) => Promise<void>;
  initialAgent?: string;
  channelBot?: string;
  channelEntry?: ChannelEntry;
  onOpenChannelConversation?: (bot: string, conversation: string, archived: boolean) => void;
  deviceGroup?: GroupStatus;
  onDeviceGroup: (value: GroupStatus) => void;
  snapshot: Snapshot;
}) {
  const t = useT();
  const errorText = useErrorT();
  const desktop = getDesktop();
  const [tab, setTab] = useState(initialAgent ? "engines" : channelBot ? "channels" : "general");
  const [agent, setAgent] = useState(initialAgent);
  // Only text not yet submitted belongs to the dialog. The workspace owns
  // optimistic saves and rollback, so its effective settings stay authoritative.
  const [unsent, setUnsent] = useState<Partial<Settings>>({});
  const s = { ...settings, ...unsent };
  const [saveError, setSaveError] = useState("");
  const pending = useRef<Partial<Settings>>({});
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);
  const persist = (patch: Partial<Settings>) => {
    setSaveError("");
    return onSave(patch).catch((e) => {
      setSaveError((e as Error).message);
      onError((e as Error).message);
    });
  };
  const flush = () => {
    clearTimeout(timer.current);
    const patch = pending.current;
    if (Object.keys(patch).length) persist(patch);
    pending.current = {};
    setUnsent({});
  };
  const update = (patch: Partial<Settings>, debounce = false) => {
    if (debounce) {
      pending.current = { ...pending.current, ...patch };
      setUnsent(pending.current);
      clearTimeout(timer.current);
      timer.current = setTimeout(flush, 600);
    } else {
      const remaining = { ...pending.current };
      for (const key of Object.keys(patch) as (keyof Settings)[]) delete remaining[key];
      const saved = persist(patch);
      pending.current = remaining;
      setUnsent(remaining);
      return saved;
    }
  };
  const close = () => {
    flush();
    onClose();
  };
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <Modal title={t("Settings")} wide headerless onClose={close}>
      <div className="settings-layout">
        <div className="settings-close">
          <IconButton icon={X} label={t("Close settings")} onClick={close} />
        </div>
        <nav aria-label={t("Settings categories")}>
          {[
            { id: "general", name: t("General"), icon: SettingsIcon },
            { id: "engines", name: t("Agent"), icon: Bot },
            { id: "channels", name: t("Chat channels"), icon: MessagesSquare },
            { id: "devices", name: t("Devices"), icon: MonitorSmartphone },
          ].map((t) => (
            <button
              key={t.id}
              className={tab === t.id ? "active" : ""}
              aria-current={tab === t.id ? "page" : undefined}
              onClick={() => {
                setTab(t.id);
                if (t.id !== "engines") setAgent(undefined);
              }}
            >
              <t.icon size={16} />
              {t.name}
            </button>
          ))}
        </nav>
        <div className="settings-content">
          {tab === "devices" ? <DevicesSettings status={deviceGroup} onStatus={onDeviceGroup} /> : tab === "channels" ? <DingTalkChannels snapshot={snapshot} initialBot={channelBot} entry={channelEntry} onOpenConversation={onOpenChannelConversation && ((bot, conversation, archived) => { close(); onOpenChannelConversation(bot, conversation, archived); })} /> : tab === "engines" ? (
            <AgentSettings
              settings={s}
              runtimes={runtimes}
              selected={agent}
              onSelect={setAgent}
              onUpdate={update}
              onFlush={flush}
              onRefresh={onRefresh}
              onPrepare={onPrepare}
              onError={onError}
              onKey={onKey}
            />
          ) : (
            <>
              <div className="settings-heading"><h3>{t("General")}</h3></div>
              {account?.userId && <AccountSettings key={account.userId} account={account} busy={accountBusy}
                onSignOut={onSignOut} />}
              <section className="settings-section" aria-labelledby="appearance-heading">
                <h4 id="appearance-heading">{t("Appearance")}</h4>
                <div className="section-card settings-group">
                  <div className="setting-row">
                    <span>{t("Theme")}</span>
                    <Select
                      label={t("Theme")}
                      value={s.theme || "system"}
                      options={[
                        { value: "system", label: t("System") },
                        { value: "light", label: t("Light") },
                        { value: "dark", label: t("Dark") },
                      ]}
                      onChange={(theme) => update({ theme })}
                    />
                  </div>
                  <div className="setting-row">
                    <span>{t("Language")}</span>
                    <SearchableSelect
                      label={t("Language")}
                      value={s.language || "system"}
                      searchPlaceholder={t("Search languages")}
                      emptyMessage={t("No languages found")}
                      closeLabel={t("Close language menu")}
                      options={[
                        {
                          value: "system",
                          label: t("System"),
                          searchTerms: searchAliases["system"],
                        },
                        {
                          value: "zh-CN",
                          label: languageNames["zh-CN"],
                          description: t("Simplified Chinese"),
                          searchTerms: searchAliases["zh-CN"],
                        },
                        {
                          value: "zh-TW",
                          label: languageNames["zh-TW"],
                          description: t("Traditional Chinese"),
                          searchTerms: searchAliases["zh-TW"],
                        },
                        {
                          value: "en",
                          label: languageNames.en,
                          description: t("English"),
                          searchTerms: searchAliases["en"],
                        },
                      ]}
                      onChange={(language) => update({ language })}
                    />
                  </div>
                </div>
              </section>
              <section className="settings-section" aria-labelledby="workdir-heading">
                <h4 id="workdir-heading">{t("Workspace")}</h4>
                <div className="section-card settings-group">
                  <div className="setting-row setting-row-stacked">
                    <label htmlFor="default-workdir">{t("Default working directory")}</label>
                    <div className="input-with-button">
                      <input
                        id="default-workdir"
                        value={s.workdir}
                        onChange={(e) => update({ workdir: e.target.value }, true)}
                        onBlur={flush}
                      />
                      {desktop && (
                        <button
                          type="button"
                          className="secondary"
                          aria-label={t("Choose default working directory")}
                          onClick={() => {
                            void desktop!.chooseDirectory().then((path) => {
                              if (path) update({ workdir: path });
                            });
                          }}
                        >
                          <Folder size={15} />
                          {t("Choose")}
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              </section>
              <BackgroundHostSettings runtimes={runtimes} />
              <Statistics />
            </>
          )}
          {saveError && (
            <p className="error-text" role="alert">
              {errorText(saveError)}
            </p>
          )}
        </div>
      </div>
    </Modal>
  );
}

function BackgroundHostSettings({ runtimes }: { runtimes: Runtime[] }) {
  const t = useT();
  const errorT = useErrorT();
  const [status, setStatus] = useState<BackgroundHostStatus>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    void getDesktop()?.backgroundHostStatus?.().then(setStatus).catch(() => {});
  }, []);
  if (!status?.supported) return null;

  const toggle = async () => {
    const desktop = getDesktop();
    if (!desktop) return;
    setBusy(true);
    setError("");
    try {
      await desktop.setBackgroundHost(!status.enabled);
      setStatus(await desktop.backgroundHostStatus());
    } catch (error) {
      setError((error as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return <section className="settings-section" aria-labelledby="background-host-heading">
    <h4 id="background-host-heading">{t("Background host")}</h4>
    <div className="section-card settings-group">
      <div className="setting-row">
        <span>{t(status.enabled ? "Running in the background" : "Running in the desktop app")}</span>
        <button type="button" className="secondary" disabled={busy} onClick={() => void toggle()}>
          {t(status.enabled ? "Stop background host" : "Keep online after login")}
        </button>
      </div>
      {Object.entries(status.check?.harnesses ?? {}).filter(([engine]) => !runtimes.some((runtime) => runtime.engine === engine && runtime.status === "ready" && runtime.authenticated))
        .map(([engine, issue]) => <p key={engine} className="setting-row muted">{engine} · {t(issue === "needs_unlock" ? "Unlock on the host" :
          issue === "sign_in_required" ? "Sign in on the host" : "Runtime unavailable in the background")}</p>)}
      {status.check?.directories.map((directory) => <div key={directory} className="setting-row setting-row-stacked">
        <span>{t("Working directory unavailable in the background")}</span><code className="background-host-path">{directory}</code>
      </div>)}
      {error && <p className="error-text" role="alert">{errorT(error)}</p>}
    </div>
  </section>;
}

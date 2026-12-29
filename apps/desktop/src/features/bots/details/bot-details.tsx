import { ArrowLeft, Folder, ChevronRight, Plug, FileText } from "lucide-react";
import type { AssistantSettings, Bot, Runtime, FileRecord, Routine } from "../../../../../shared/schema";
import { api } from "../../../../../shared/api";
import { runtimeLabels } from "../../../../../shared/status";
import { agents } from "../../../agents";
import { useT } from "../../../i18n";
import { directoryLabel } from "../../../platform/paths";
import { AgentIcon } from "../../../components/agent-icon";
import { IconButton } from "../../../components/icon-button";
import type { usePanels } from "../../../components/layout/use-panels";
import { DetailsPanel } from "./details-panel";
import { BotProfile } from "./bot-profile";
import { FileActions, FilePreviewBody, FileResults } from "../../files/file-results";
import { BotRoutines } from "../../routines/bot-routines";
import { AssistantDetails } from "../../assistant/assistant-details";
import { DingTalkBotEntry } from "../../channels/dingtalk/dingtalk-bot-entry";
import type { ChannelEntry } from "../../channels/dingtalk/channel-model";
import type { useFilePreview } from "../../files/use-file-preview";

export function BotDetails({
  bot,
  assistant,
  accountId,
  routines,
  offline,
  runtime,
  avatarAgents,
  workdir,
  chooseDir,
  showDetails,
  closeDetails,
  detailTab,
  panels,
  files,
  artifacts,
  locale,
  refresh,
  onAgentSettings,
  onConnectors,
  onInstructions,
  onChannels,
  channelsCovered,
  onError: setError,
}: {
  bot: Bot;
  assistant?: AssistantSettings;
  accountId?: string;
  routines: Routine[];
  offline: boolean;
  runtime?: Runtime;
  avatarAgents: string[];
  workdir: string;
  chooseDir: () => void;
  showDetails: boolean;
  closeDetails: () => void;
  detailTab: "overview" | "files";
  panels: ReturnType<typeof usePanels>;
  files: ReturnType<typeof useFilePreview>;
  artifacts: FileRecord[];
  locale: string;
  refresh: () => Promise<unknown>;
  onAgentSettings: () => void;
  onConnectors: (appId?: string) => void;
  onInstructions: () => void;
  onChannels: (entry: ChannelEntry) => void;
  channelsCovered: boolean;
  onError: (error: string) => void;
}) {
  const t = useT();
  const agent = agents.find(({ engine }) => engine === bot.engine);
  const preview = detailTab === "files" ? files.preview : null;
  const openPreview = () => { if (preview) void files.openFile(preview.file); };
  return (
    <DetailsPanel showDetails={showDetails} closeDetails={closeDetails} panels={panels}
      headerClassName={detailTab === "files" ? "file-header" : undefined} bodyKey={preview?.file.id ?? detailTab}
      header={detailTab === "files" && (
        <>
          {preview && artifacts.some((file) => file.id !== preview.file.id) && (
            <IconButton icon={ArrowLeft} label={t("All files")} onClick={files.clearPreview} />
          )}
          <strong className="file-title" title={preview?.file.name}>
            {preview?.file.name ?? t("Files")}
          </strong>
          {preview && "text" in preview && (
            <FileActions key={preview.file.id} text={preview.text} onOpen={openPreview} onError={setError} />
          )}
        </>
      )}>
        {detailTab === "overview" && (
          <>
            <BotProfile bot={bot} visible={showDetails} source={avatarAgents}
              onSaveAvatar={async (change) => {
                await api("/bots/" + bot.id + "/identity", change, "PATCH");
                await refresh();
              }}
              onSaveName={async (name) => {
                await api("/bots/" + bot.id + "/identity", { name }, "PATCH");
                await refresh();
              }} />
            <BotRoutines routines={routines} locale={locale} offline={offline} refresh={refresh} />
            <div className="bot-detail-links">
              {assistant && <AssistantDetails key={assistant.botId + ":" + (accountId ?? "")}
                enabled={assistant.enabled} engine={bot.engine} status={assistant.observationStatus}
                offline={offline} refresh={refresh} onError={setError} />}
              {bot.instructions?.trim() && (
                <button className="detail-link" aria-haspopup="dialog" onClick={onInstructions}>
                  <FileText size={17} /><span>{t("Bio")}</span><ChevronRight size={14} />
                </button>
              )}
              <button className="detail-link" onClick={() => onConnectors()}><Plug size={17} /><span>{t("Apps this Bot can use")}</span><ChevronRight size={14} /></button>
              <DingTalkBotEntry bot={bot} visible={showDetails && !channelsCovered && !offline} onOpen={onChannels} />
              <button
                className="detail-link"
                aria-haspopup="dialog"
                onClick={onAgentSettings}
              >
                <AgentIcon engine={bot.engine} size={17} />
                <span>
                  {agent ? t(agent.name) : bot.engine}
                </span>
                <small>{t(runtimeLabels[runtime?.status || "detecting"])}</small>
                <ChevronRight size={14} />
              </button>
              <button
                className="detail-link"
                aria-label={t("Choose current working directory")}
                title={workdir || t("Choose working directory")}
                onClick={() => void chooseDir()}
              >
                <Folder size={17} />
                <span>{t("Working directory")}</span>
                <small>{directoryLabel(workdir) || t("Not selected")}</small>
                <ChevronRight size={14} />
              </button>
            </div>
          </>
        )}
        {detailTab === "files" && (preview
          ? <FilePreviewBody key={preview.file.id} preview={preview} onOpen={openPreview} />
          : <FileResults artifacts={artifacts} previewFile={files.previewFile} />)}
    </DetailsPanel>
  );
}

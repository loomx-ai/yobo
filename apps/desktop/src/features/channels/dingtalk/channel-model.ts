import type { DingTalkAccount, DingTalkChannel, DingTalkSettingsInput } from "../../../../../shared/schema";
import type { TranslationKey } from "../../../../../shared/locales/translation-key";
import type { useT } from "../../../i18n";

export const dingTalkPath = "/channels/dingtalk";

export type ChannelEntry = { account?: string; setup?: boolean };
export type ChannelDetail = { kind: "group"; id: string } | { kind: "rule"; index: number } | { kind: "match" };
export type SaveSettings = (settings: DingTalkSettingsInput) => Promise<boolean>;

const keys = {
  binding_pending: "Sender permissions not set",
  online: "Connected", offline: "Offline", connecting: "Connecting", reconnecting: "Reconnecting", credentials_required: "Credentials need attention",
  migrated: "Moved to another device",
  migration_recovery: "Ownership needs verification",
  default: "Default Bot", rule: "Matched rule", ignored: "No rule matched; ignored", bot_unavailable: "The receiving Bot is unavailable",
  sender_not_allowed: "Sender is not authorized", group_sender_not_allowed: "Sender is not authorized in this group", group_not_enabled: "Group is not enabled", mention_required: "Mention the robot in DingTalk",
  verified: "Identity verified", group_enabled: "Group enabled", failed: "DingTalk delivery failed", unknown: "DingTalk delivery unconfirmed",
  pending: "Waiting for DingTalk delivery", sent: "Delivered to DingTalk", revoked: "DingTalk access revoked", sending: "Sending to DingTalk",
} satisfies Record<string, TranslationKey>;
export const statusKey = (value: string) => keys[value as keyof typeof keys] ?? "Unknown";

export const appliesTo = (a: DingTalkAccount, bot?: string) => !bot || a.defaultBot === bot || a.rules?.some((r) => r.bot === bot && !r.disabled);
export const customName = (a: DingTalkAccount) => a.name === a.clientId ? "" : a.name;
export const config = (a: DingTalkAccount): DingTalkSettingsInput => ({
  name: a.name, access: a.access, members: a.members || [], defaultBot: a.defaultBot, rules: a.rules || [], groups: [], workspace: a.workspace, reply: a.reply,
});
type Translate = ReturnType<typeof useT>;
export const accessLabel = (access: string) => access === "organization" ? "Organization members with access to the robot" : access === "members" ? "Selected organization members" : "Only me";
export const notificationLabel = (a: DingTalkAccount, target: DingTalkChannel["targets"][number], t: Translate) =>
  target.kind === "direct" ? t("My DingTalk private chat") : a.groups?.find((g) => g.id === target.chat)?.name || target.chat;

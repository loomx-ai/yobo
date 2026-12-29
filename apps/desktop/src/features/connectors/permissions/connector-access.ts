import type { Connection } from "../../../../../shared/schema";
import { connectorActionLabel, useConnectorLocale } from "../connector-copy";

const connectorActionNames = {
  mail_search: "Search mail", mail_read_message: "Read message", mail_send_message: "Send email", mail_reply_message: "Reply to message",
  mail_list_folders: "List mail folders", mail_folder_status: "Folder status", mail_download_attachment: "Download attachment", mail_mark_read: "Mark as read", mail_mark_unread: "Mark as unread", mail_move_message: "Move email", mail_delete_message: "Permanently delete email", mail_forward_message: "Forward email",
  github_repo: "Repository details", github_issues: "List Issues", github_issue: "Read Issue", github_pulls: "List PRs", github_pull: "Read PR", github_diff: "Read diff", github_create_issue: "Create Issue", github_create_pull: "Create PR",
} as const;
export const catalogAction = (a: string) => /^(read|call)\./.test(a);
export const mailTools = (appId: string) => Object.keys(connectorActionNames).filter((a) => appId === "gmail"
  ? ["mail_search", "mail_read_message", "mail_send_message", "mail_reply_message"].includes(a) : a.startsWith("mail_"));
export const usesCatalogTools = (connection: Pick<Connection, "appId" | "actions">) => connection.appId === "github" || !!connection.actions?.some(catalogAction);
export const accountAllowsTool = (connection: Pick<Connection, "actions" | "canRead" | "canSend">, action: string) =>
  (!connection.actions || connection.actions.includes(action)) && (isWriteAction(action) ? connection.canSend : connection.canRead);
export const accountTools = (connection: Connection) =>
  (usesCatalogTools(connection) ? connection.actions?.filter(catalogAction) ?? [] : mailTools(connection.appId))
    .filter((action) => accountAllowsTool(connection, action));
export const needsConnectorReconnect = (connection: Connection) =>
  connection.appId === "github" && !connection.actions?.some(catalogAction);
export const isWriteAction = (a: string) => catalogAction(a) ? a.startsWith("call.") : /send_|reply_|create_|mark_|move_|delete_|forward_/.test(a);
export function useActionLabel(loadLabels = true) {
  const locale = useConnectorLocale(loadLabels);
  return (action: string) => connectorActionLabel(locale, action,
    Object.hasOwn(connectorActionNames, action) ? connectorActionNames[action as keyof typeof connectorActionNames] : undefined);
}

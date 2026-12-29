import { Fragment, type ComponentProps, type ReactNode, type RefObject } from "react";
import { ChatMessage, MessageTime } from "./transcript/messages";
import type { conversationActions } from "./conversation-model";
import { useT } from "../../i18n";
import { Avatar } from "../bots/identity/avatar";
import { useVisibleReads } from "./transcript/use-unread-messages";
import { ChatSendButton } from "./chat-layout";
import { MentionInput } from "./composer/mention-input";
import { composerAction } from "./conversation-model";

export function ConversationView({ viewport, scope, channel, empty, unread, markRead, children, progress }: {
  viewport: RefObject<HTMLElement | null>; scope?: string; channel?: boolean; empty: boolean;
  unread: string[]; markRead: (ids: string[]) => Promise<unknown>; children: ReactNode; progress?: ReactNode;
}) {
  const t = useT();
  useVisibleReads(viewport, scope, unread, markRead);
  return <>
    <section ref={viewport} className={channel ? "transcript channel-transcript" : "transcript"}
      aria-label={t(channel ? "DingTalk conversations" : "Messages")}>
      <div className={"chat-column" + (empty ? " empty-chat" : "")}>{children}</div>
    </section>
    {progress && <div className="composer-dock chat-progress-dock"><div className="composer-wrap">{progress}</div></div>}
  </>;
}

type Input = Omit<ComponentProps<typeof MentionInput>, "avatar" | "label" | "placeholder" | "self">;
export function ConversationInput({ identity, answering, offline, busy, files, retry, canSend, stop, stopping, ...input }: Input & {
  identity: { id: string; name: string }; answering: boolean; offline: boolean; busy: boolean; files: boolean;
  retry?: boolean; canSend: boolean; stop?: () => void; stopping?: boolean;
}) {
  const t = useT();
  const action = composerAction(!!retry, !!stop, input.draft.text, files);
  const placeholder = answering ? t("Type your answer or start another topic") :
    !input.plain ? t("Message… Type @ to choose a Bot") : offline ? t("Draft for this host") : t("Message");
  return <>
    <MentionInput {...input} self={identity.id} label={t("Message ") + identity.name} placeholder={placeholder}
      avatar={(bot, size) => <Avatar bot={bot} size={size} />} />
    {action === "receipt" ? <button className="secondary" type="button" disabled={!canSend} onClick={input.onSend}>{t("Check receipt")}</button> :
      action === "stop" ? <ChatSendButton stop disabled={offline || busy || !!stopping} onClick={stop} /> :
      <ChatSendButton busy={busy} offline={offline} disabled={!canSend} onClick={input.onSend} />}
  </>;
}

type Row = { id: string; showTime: boolean };
export function ConversationTimeline<T extends Row>({ rows, created, timeFormat, children, before }: {
  rows: readonly T[]; created: (row: T) => string; timeFormat: ComponentProps<typeof ChatMessage>["timeFormat"];
  children: (row: T) => ReactNode; before?: (id?: string) => ReactNode;
}) {
  return <>
    {rows.map(row => <Fragment key={row.id}>
      {row.showTime && <MessageTime separator created={created(row)} format={timeFormat} />}
      {before?.(row.id)}
      {children(row)}
    </Fragment>)}
    {before?.()}
  </>;
}

type EditPolicy = Pick<ReturnType<typeof conversationActions>, "canEdit" | "editBlocked" | "editHarness">;
export function ConversationMessage({ actions, onEdit, onRequestEdit, ...props }:
  Omit<ComponentProps<typeof ChatMessage>, "editBlocked" | "editHarness"> & { actions: EditPolicy }) {
  const allowed = actions.canEdit(props.message.id, props.message.historical);
  return <ChatMessage {...props} editBlocked={actions.editBlocked} editHarness={actions.editHarness}
    onEdit={allowed ? onEdit : undefined} onRequestEdit={allowed ? onRequestEdit : undefined} />;
}

import { Avatar } from "../identity/avatar";
import { AvatarEditor, type AvatarBot, type AvatarChange, type AvatarSource } from "../identity/avatar-editor";
import { BotNameEditor } from "../identity/bot-name-editor";

export function BotProfile({ bot, visible, onSaveName, onSaveAvatar, source }: {
  bot: AvatarBot;
  source: AvatarSource;
  visible: boolean;
  onSaveName?: (name: string) => Promise<void>;
  onSaveAvatar?: (change: AvatarChange) => Promise<void>;
}) {
  return <div className="bot-profile">
    {onSaveAvatar ? <AvatarEditor key={`avatar:${bot.id}`} bot={bot} visible={visible} source={source} onSave={onSaveAvatar} /> : <Avatar bot={bot} size={80} />}
    {onSaveName ? <BotNameEditor key={`name:${bot.id}`} bot={bot} visible={visible} onSave={onSaveName} /> : <h2>{bot.name}</h2>}
  </div>;
}

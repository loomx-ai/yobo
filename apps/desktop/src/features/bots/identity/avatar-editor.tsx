import { lazy, Suspense, useEffect, useId, useRef, useState } from "react";
import { Pencil } from "lucide-react";
import type { DeviceConnection } from "../../../../../shared/device-sync";
import type { Bot, Runtime } from "../../../../../shared/schema";
import { useT } from "../../../i18n";
import { Avatar } from "./avatar";
import "./avatar-editor.css";

const AvatarPanel = lazy(() => import("./avatar-panel"));

export function readyAvatarAgents(runtimes: Runtime[]) {
  return runtimes.filter((r) => r.status === "ready" && r.authenticated).map((r) => r.engine);
}

export type AvatarChange = { color: string } | { avatar: string };
export type AvatarBot = Pick<Bot, "id" | "name"> & Partial<Pick<Bot, "role" | "engine" | "color" | "avatar">>;
export type AvatarSource = string[] | { connection: DeviceConnection; botId?: string };

export type AvatarEditorProps = {
  bot: AvatarBot;
  source: AvatarSource;
  inForm?: boolean;
  onSave: (change: AvatarChange) => Promise<void>;
};

export function AvatarEditor({ visible, ...props }: AvatarEditorProps & { visible: boolean }) {
  const t = useT();
  const id = useId();
  const picker = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (!visible) picker.current?.hidePopover();
  }, [visible]);
  return <>
    <button type="button" className="avatar-edit" title={t("Edit avatar")} aria-label={t("Edit avatar")}
      popoverTarget={id} aria-haspopup="dialog" disabled={!visible}>
      <Avatar bot={props.bot} size={80} />
      <span className="avatar-edit-overlay"><Pencil size={22} /></span>
    </button>
    <div ref={picker} id={id} className="floating-menu avatar-color-picker" popover="auto" role="dialog"
      aria-label={t("Edit avatar")} onToggle={(e) => {
        if (e.target === e.currentTarget) setOpen(e.newState === "open");
      }}>
      {open && <Suspense fallback={<span role="status">{t("Loading…")}</span>}>
        <AvatarPanel {...props} close={() => picker.current?.hidePopover()} />
      </Suspense>}
    </div>
  </>;
}

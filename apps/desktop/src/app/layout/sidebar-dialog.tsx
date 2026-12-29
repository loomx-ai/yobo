import { useRef, useState } from "react";
import { api } from "../../../../shared/api";
import { randomID } from "../../../../shared/device-sync";
import { Modal } from "../../components/modal";
import { Select } from "../../components/select";
import { useErrorT, useT } from "../../i18n";
import type { SidebarDialog as Dialog } from "./sidebar-menu";

export function SidebarDialog({ dialog, remoteDelete, onClose, refresh }: {
  dialog: Dialog;
  remoteDelete?: { device: string; submit: () => Promise<void> };
  onClose: () => void;
  refresh: () => Promise<unknown>;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [name, setName] = useState(dialog.name);
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const [error, setError] = useState("");
  const deleting = dialog.kind === "delete-group" || dialog.kind === "delete-bot";
  const title = deleting ? t("Delete “{name}”", { name: dialog.name }) : t("Rename Bot");
  return <Modal title={title} onClose={() => { if (!saving.current) onClose(); }} headerless={deleting}>
    <form className="modal-content sidebar-dialog" onSubmit={async (event) => {
      event.preventDefault();
      if (saving.current || (!deleting && !name.trim())) return;
      saving.current = true;
      setBusy(true);
      setError("");
      try {
        if (remoteDelete) await remoteDelete.submit();
        else {
          switch (dialog.kind) {
            case "rename-bot": await api(`/bots/${dialog.id}/identity`, { name: name.trim() }, "PATCH"); break;
            case "delete-group": await api(`/bot-groups/${dialog.id}`, undefined, "DELETE"); break;
            case "delete-bot": await api(`/bots/${dialog.id}`, undefined, "DELETE"); break;
          }
          await refresh();
        }
        onClose();
      } catch (e) {
        setError((e as Error).message);
      } finally {
        saving.current = false;
        setBusy(false);
      }
    }}>
      {deleting ? <>
        <h2>{title}</h2>
        <p className="muted">{remoteDelete ? t("This Bot will be deleted from {device} and its routines will stop.", { device: remoteDelete.device }) :
          dialog.kind === "delete-group" ? t("Bots in this group will move to Ungrouped. No Bots will be deleted.") : t("This Bot will be deleted and its routines will stop.")}</p>
      </> : <label>{t("Bot name")}
        <input autoFocus aria-label={t("Bot name")} value={name} maxLength={30} disabled={busy}
          onFocus={(e) => e.currentTarget.select()} onChange={(e) => setName(e.target.value)} required />
      </label>}
      {error && <p className="error-text" role="alert">{errorT(error)}</p>}
      <div className="sidebar-dialog-actions">
        <button type="button" className="secondary" autoFocus={deleting} disabled={busy} onClick={onClose}>{t("Cancel")}</button>
        <button className={deleting ? "primary danger-button" : "primary"} disabled={busy || (!deleting && !name.trim())} aria-busy={busy}>{deleting ? t("Delete") : t("Save")}</button>
      </div>
    </form>
  </Modal>;
}

type GroupDevice = { value: string; label: string; unavailable?: string };

export function CreateGroupDialog({ devices, owner, onCreate, onClose }: {
  devices: GroupDevice[];
  owner?: string;
  onCreate: (name: string, device: string, commandId: string) => Promise<void>;
  onClose: () => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [device, setDevice] = useState(owner ?? "");
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const saving = useRef(false);
  const attempts = useRef(new Map<string, string>());
  const selected = devices.find((option) => option.value === device);
  const title = t("Create group");
  return <Modal title={title} className="create-group-modal" headerless onClose={() => { if (!saving.current) onClose(); }}>
    <form className="modal-content sidebar-dialog" onSubmit={async (event) => {
      event.preventDefault();
      const trimmed = name.trim();
      if (saving.current || !trimmed || !selected || selected.unavailable) return;
      const key = JSON.stringify([device, trimmed]);
      const commandId = attempts.current.get(key) ?? randomID();
      attempts.current.set(key, commandId);
      saving.current = true;
      setBusy(true);
      setError("");
      try {
        await onCreate(trimmed, device, commandId);
        onClose();
      } catch (e) {
        setError((e as Error).message);
      } finally {
        saving.current = false;
        setBusy(false);
      }
    }}>
      <h2>{title}</h2>
      {owner === undefined && devices.length > 1 && <label>{t("Owning device")}
        <Select label={t("Owning device")} value={device} onChange={(value) => { setDevice(value); setError(""); }} disabled={busy}
          options={devices.map(({ value, label, unavailable }) => ({
            value, label, description: unavailable && errorT(unavailable), disabled: !!unavailable,
          }))} />
      </label>}
      {owner !== undefined && devices.length > 1 && <p className="muted">{selected?.label}</p>}
      <label>{t("Group name")}
        <input autoFocus value={name} maxLength={30} disabled={busy} required onChange={(e) => { setName(e.target.value); setError(""); }} />
      </label>
      {(error || selected?.unavailable || !selected) && <p className="error-text" role="alert">{errorT(error || selected?.unavailable || "Offline")}</p>}
      <div className="sidebar-dialog-actions">
        <button type="button" className="secondary" disabled={busy} onClick={onClose}>{t("Cancel")}</button>
        <button className="primary" aria-busy={busy} disabled={busy || !name.trim() || !selected || !!selected.unavailable}>{title}</button>
      </div>
    </form>
  </Modal>;
}

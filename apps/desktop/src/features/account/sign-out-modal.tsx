import { useState } from "react";
import { Modal } from "../../components/modal";
import { useErrorT, useT } from "../../i18n";
import "./sign-out-modal.css";

export function SignOutModal({ busy, onClose, onSignOut }: {
  busy: boolean;
  onClose: () => void;
  onSignOut: () => Promise<unknown>;
}) {
  const t = useT();
  const errorText = useErrorT();
  const [error, setError] = useState("");
  const title = t("Sign out?");
  return (
    <Modal title={title} headerless className="sign-out-modal" onClose={() => { if (!busy) onClose(); }}>
      <div className="modal-content">
        <h2>{title}</h2>
        <p>{t("Your bots and chats will stay on this device. Sign in again to use cloud connectors.")}</p>
        {error && <p className="sign-out-error" role="alert">{error}</p>}
        <div className="sign-out-actions">
          <button className="secondary" autoFocus disabled={busy} onClick={onClose}>{t("Cancel")}</button>
          <button className="primary" disabled={busy} onClick={() => {
            setError("");
            void onSignOut().then(onClose).catch((e: Error) => setError(errorText(e.message)));
          }}>{t("Sign out")}</button>
        </div>
      </div>
    </Modal>
  );
}

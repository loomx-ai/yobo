import { useState } from "react";
import { Modal } from "../../../components/modal";
import { useErrorT, useT } from "../../../i18n";

type InstructionsConflict = { instructions: string; acceptRevision: () => void };

export function BotInstructionsModal({ initial, offline, onSave, onClose }: {
  initial: string;
  offline: boolean;
  onSave: (instructions: string) => Promise<void | InstructionsConflict>;
  onClose: () => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const [base, setBase] = useState(initial);
  const [instructions, setInstructions] = useState(initial);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [conflict, setConflict] = useState<InstructionsConflict>();
  const close = () => { if (!saving) onClose(); };
  const resolve = (keep: boolean) => {
    if (!conflict) return;
    conflict.acceptRevision();
    setBase(conflict.instructions);
    if (!keep) setInstructions(conflict.instructions);
    setConflict(undefined);
  };
  return (
    <Modal title={t("Bio")} onClose={close} closeOnBackdrop={false} className="bot-instructions-modal" wide>
      <form className="modal-content" onSubmit={async (event) => {
        event.preventDefault();
        if (saving || offline || conflict || instructions === base) return;
        setSaving(true);
        setError("");
        try {
          const result = await onSave(instructions);
          if (result) setConflict(result);
          else onClose();
        } catch (e) {
          setError((e as Error).message);
        } finally {
          setSaving(false);
        }
      }}>
        <textarea
          aria-label={t("Bio")}
          value={instructions}
          onChange={(event) => setInstructions(event.target.value)}
          placeholder={t("What should this Bot do, and how should it work?")}
          rows={12}
          disabled={offline || saving}
        />
        {error && <p className="error-text" role="alert">{errorT(error)}</p>}
        {conflict && <div className="bio-conflict" role="alert">
          <p>{t("The host settings changed while you were editing.")}</p>
          <p>{conflict.instructions}</p>
          <button className="secondary" type="button" onClick={() => resolve(true)}>{t("Keep my changes")}</button>
          <button className="secondary" type="button" onClick={() => resolve(false)}>{t("Discard changes")}</button>
        </div>}
        <div className="form-footer">
          <button className="secondary" type="button" onClick={close} disabled={saving}>{t("Cancel")}</button>
          <button className="primary" disabled={saving || offline || !!conflict || instructions === base}>{t("Save")}</button>
        </div>
      </form>
    </Modal>
  );
}

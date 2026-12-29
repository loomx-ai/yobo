import { useState } from "react";
import type { BuildCommand, DeviceConnection, Routine } from "../../../../../shared/device-sync";
import { useErrorT, useT } from "../../../i18n";
import { Modal } from "../../../components/modal";
import { RoutineSummaryRow, RoutineTriggerDetails } from "../../routines/bot-routines";

type Props = {
  id: string;
  value: Routine;
  locale: string;
  canControl: boolean;
  connection?: DeviceConnection;
  signal: AbortSignal;
  command: BuildCommand;
};

export function RoutineOptions({ id, value, locale, canControl, connection, signal, command }: Props) {
  const t = useT();
  const errorT = useErrorT();
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [instructions, setInstructions] = useState<string>();
  const act = async (action: () => Promise<unknown>) => {
    if (pending) return;
    setPending(true);
    setError("");
    try { await action(); }
    catch (error) { if (!signal.aborted) setError((error as Error).message); }
    finally { setPending(false); }
  };
  return <li>
    <RoutineSummaryRow routine={value} locale={locale} disabled={!canControl || pending} offline={!connection}
      onToggle={(action) => void act(() => connection!.json("/commands", command("routine.control", id, {
        action, expectedVersion: value.stateVersion,
      }), signal))}
      onInspect={() => {
        setOpen(true);
        setError("");
        setInstructions(undefined);
        if (connection && canControl) void act(async () => {
          const current = await connection.json<{ instructions: string }>(`/routines/${encodeURIComponent(id)}`, undefined, signal);
          signal.throwIfAborted();
          setInstructions(current.instructions);
        });
      }} />
    {!open && error && <p role="alert" className="error-text">{errorT(error)}</p>}
    {open && <Modal title={value.name} onClose={() => setOpen(false)}>
      <dl className="modal-content routine-details">
        <RoutineTriggerDetails routine={value} locale={locale} />
        {instructions !== undefined && canControl && <><dt>{t(value.eventTrigger ? "Task instructions" : "Prompt")}</dt><dd className="routine-prompt">{instructions}</dd></>}
        {pending && instructions === undefined && <dd role="status">{t("Loading…")}</dd>}
        {error && <dd role="alert" className="error-text">{errorT(error)}</dd>}
      </dl>
    </Modal>}
  </li>;
}

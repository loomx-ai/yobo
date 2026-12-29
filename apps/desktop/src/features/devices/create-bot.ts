import { useRef, useState } from "react";
import {
  assertCacheFence, cache, clearCacheSection, randomID, sendQueued, sha256, SyncError,
  type Command, type Environment, type Receipt,
} from "../../../../shared/device-sync";
import type { TranslationKey } from "../../../../shared/locales/translation-key";
import { lockOutbox } from "../../platform/devices/outbox";
import { connectionKey, type Connected } from "../../platform/devices/session";

export function useRemoteBotCreation(canUse: (environment: Environment) => boolean) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<TranslationKey | "">("");
  const inFlight = useRef(false);
  const attempts = useRef(new Map<string, Command>());
  const canUseNow = useRef(canUse);
  canUseNow.current = canUse;

  const create = async (current: Connected, input: string | { name: string; engine: string; color: string; avatar?: string }) => {
    const { connection, shell, fence } = current;
    if (!connection || !shell || inFlight.current || !canUseNow.current(connection.environment)) return;
    const environment = connection.environment;
    const payload = typeof input === "string" ? { name: input } : input;
    inFlight.current = true;
    setPending(true);
    setError("");
    try {
      const key = JSON.stringify([connectionKey(environment), environment.publicKey, typeof input === "string" ? input : payload]);
      // Draft entries are retained across host restore and cleared when access is removed.
      const cacheKey = `draft/bot-create/${await sha256(new TextEncoder().encode(key))}`;
      if (environment.trusted && !fence) throw new SyncError(403, "connection_failed");
      const acknowledge = async () => {
        if (fence) await clearCacheSection(environment, cacheKey, fence);
        else attempts.current.delete(key);
      };
      const canSubmit = async () => {
        if (!canUseNow.current(environment)) throw new SyncError(403, "connection_failed");
        if (fence) await assertCacheFence(environment, fence);
      };
      const submit = async () => {
        await canSubmit();
        const previous = fence ? await cache<Command>(environment, cacheKey, undefined, fence) : attempts.current.get(key);
        const command: Command = previous ?? {
          commandId: randomID(), environmentId: environment.id, expectedDataEpoch: shell.cursor.dataEpoch,
          type: "bot.create", target: "", payload,
        };
        if (!previous) {
          if (fence) {
            if (!await cache(environment, cacheKey, command, fence)) throw new SyncError(403, "connection_failed");
          } else attempts.current.set(key, command);
        }
        await canSubmit();
        let lookingUpReceipt = !!previous;
        let receipt: Receipt;
        try {
          receipt = await sendQueued(connection, { command, attempted: !!previous }, AbortSignal.timeout(10000), {
            beforeRetry: async () => {
              await canSubmit();
              if (command.expectedDataEpoch !== shell.cursor.dataEpoch) throw new SyncError(409, "data_epoch_changed");
              lookingUpReceipt = false;
            },
          });
        } catch (failure) {
          if (failure instanceof SyncError && failure.status < 500 && ![408, 429].includes(failure.status)) {
            if (!lookingUpReceipt && !["data_epoch_changed", "device_reapproval_required"].includes(failure.message)) await acknowledge();
            throw failure;
          }
          if (previous) throw failure;
          await canSubmit();
          receipt = await connection.json<Receipt>(`/commands/${command.commandId}?expectedDataEpoch=${command.expectedDataEpoch}`,
            undefined, AbortSignal.timeout(5000)).catch((lookupError) => {
            if (lookupError instanceof SyncError && lookupError.message === "data_epoch_changed") throw lookupError;
            throw failure;
          });
        }
        if (receipt?.commandId !== command.commandId || !receipt.conversationId) throw new SyncError(502, "connection_failed");
        await canSubmit();
        await acknowledge();
        return receipt.conversationId;
      };
      // Trusted Web tabs share IndexedDB, so reconcile and submit under the same lock.
      const conversation = fence ? await lockOutbox(environment, cacheKey, undefined, submit) : await submit();
      if (canUseNow.current(environment)) return conversation;
    } catch (failure) {
      if (!canUseNow.current(environment)) return;
      const message = failure instanceof SyncError ? failure.message : "connection_failed";
      setError(["data_epoch_changed", "device_reapproval_required"].includes(message) ? "The host was restored. Review the history before sending again." :
        message === "connection_failed" ? "Connection failed. Try again." : "Could not create the Bot. Check the environment and try again.");
    } finally {
      inFlight.current = false;
      setPending(false);
    }
  };
  return { create, pending, error, clearError: () => setError("") };
}

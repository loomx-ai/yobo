import { useEffect, useRef, useState } from "react";
import { cache, purgeCacheIfCurrent, SyncError, withCurrentCacheFence, type DeviceConnection, type Environment } from "../../../../shared/device-sync";
import type { TranslationKey } from "../../../../shared/locales/translation-key";
import { useT } from "../../i18n";
import { getDesktop, type DeviceNotificationLocation } from "../../platform/desktop";
import type { RemoteAddress } from "./search";
import { retryEnvironment, type Connected } from "../../platform/devices/session";

export type DeviceAddress = RemoteAddress & { notification?: string; item?: string; migrationReview?: boolean; desktopDraft?: string };
type NotificationItem = { kind: "approval" | "question" | "run"; status: string };

export function useNotificationItem(target?: DeviceAddress, current?: Connected) {
  const [result, setResult] = useState<{ click: string; connection: DeviceConnection; item?: NotificationItem }>();
  const click = target?.notification;
  const item = target?.item;
  const conversation = target?.conversation;
  const connection = click && current?.notification === click && current.detail?.cursor.scope === conversation ? current.connection : undefined;
  useEffect(() => {
    if (!click || !item || !conversation || !connection) return;
    const controller = new AbortController();
    void connection.json<NotificationItem>(`/conversations/${encodeURIComponent(conversation)}/notification-items/${item}`, undefined, controller.signal)
      .then((item) => { if (!controller.signal.aborted) setResult({ click, connection, item }); })
      .catch(() => { if (!controller.signal.aborted) setResult({ click, connection }); });
    return () => controller.abort();
  }, [click, item, conversation, connection]);
  return result && result.click === click && result.connection === connection ? result : undefined;
}

const notificationCache = "lan-notifications";
const receiptWindow = 2 * 60 * 60 * 1000;

type DeliveryReceipt = { dataEpoch: string; items: Record<string, number> };

export function useLANNotifications(environment: Environment, current?: Connected) {
  const connection = current?.status === "Online" ? current.connection : undefined;
  const fence = current?.fence;
  const epoch = current?.shell?.cursor.dataEpoch;
  const sequence = current?.shell?.cursor.sequence;
  const wake = useRef<() => void>(() => {});
  useEffect(() => {
    const desktop = getDesktop();
    if (!desktop?.showDeviceNotification || !environment.trusted || !environment.profile.startsWith("peer-") || !connection || !epoch || !fence) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let running = false;
    let dirty = false;
    let retryAfter = 0;
    const schedule = () => {
      dirty = true;
      if (!signal.aborted && !running && timer === undefined) timer = setTimeout(read, Math.max(750, retryAfter - Date.now()));
    };
    const read = async () => {
      timer = undefined;
      running = true;
      dirty = false;
      try {
        const notices = await connection.json<Omit<DeviceNotificationLocation, "environment">[]>("/lan-notifications", undefined, signal)
          .catch((error: unknown) => {
            if (!signal.aborted && (!(error instanceof SyncError) || error.status >= 500 || error.status === 408 || error.status === 429))
              dirty = true;
            throw error;
          });
        if (!notices.length) return;
        const saved = await cache<DeliveryReceipt>(environment, notificationCache, undefined, fence, signal);
        const items = saved && saved.dataEpoch === epoch ? saved.items : {};
        const now = Date.now();
        for (const [item, at] of Object.entries(items)) if (now - at >= receiptWindow) delete items[item];
        for (const notice of notices) {
          if (Object.hasOwn(items, notice.item)) continue;
          const { delivery } = await withCurrentCacheFence(environment, fence, () => {
            signal.throwIfAborted();
            return { delivery: desktop.showDeviceNotification({ ...notice, environment: environment.id }) };
          });
          if (await delivery) {
            items[notice.item] = now;
            await cache<DeliveryReceipt>(environment, notificationCache, { dataEpoch: epoch, items }, fence, signal);
          }
        }
      } catch (error) {
        if (!signal.aborted && error instanceof SyncError) {
          if (error.message === "device_reapproval_required") retryEnvironment(environment);
          else if (error.status === 401 || error.status === 403) await purgeCacheIfCurrent(environment, fence).catch(() => {});
        }
        retryAfter = Date.now() + 5000;
      } finally {
        running = false;
        retryAfter = Math.max(retryAfter, Date.now() + 3000);
        if (dirty) schedule();
      }
    };
    wake.current = schedule;
    schedule();
    return () => {
      controller.abort();
      clearTimeout(timer);
      wake.current = () => {};
    };
  }, [environment, connection, epoch, fence]);
  useEffect(() => wake.current(), [sequence]);
}

export function NotificationResult({ notification }: { notification?: NotificationItem }) {
  const t = useT();
  if (!notification) return <p className="sync-notice" role="status">{t("Notification item unavailable.")}</p>;
  const labels: Partial<Record<string, TranslationKey>> = {
    "approval/pending": "Approval needed", "approval/deferred": "Deferred, awaiting your decision",
    "approval/approved": "Approval granted",
    "approval/rejected": "Approval rejected", "approval/expired": "Approval expired", "approval/cancelled": "Approval cancelled",
    "question/pending": "Answer needed", "question/answered": "Question answered", "question/handled": "Question resolved", "question/expired": "Question expired",
    "run/queued": "Queued", "run/running": "Working", "run/waiting_approval": "Approval needed", "run/waiting_input": "Answer needed",
    "run/completed": "Completed", "run/failed": "Failed", "run/cancelled": "Work cancelled", "run/interrupted": "Work interrupted",
  };
  const label = labels[notification.kind + "/" + notification.status];
  return <p className="sync-notice" role="status">{t(label ?? "Notification item unavailable.")}</p>;
}

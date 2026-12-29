const { randomUUID } = require("node:crypto");

module.exports = function notifications({ app, ipcMain, Notification, nativeText, request, validate, getWindow, isQuitting, note }) {
  const assistantNotificationGroup = "yobo-assistant";
  const assistantNotifications = new Set();
  let assistantNoticeInFlight = false;
  let pendingAssistantClick;

  const assistantInBackground = () => !isQuitting() && getWindow() && !getWindow().isDestroyed() &&
    (!getWindow().isVisible() || getWindow().isMinimized() || !getWindow().isFocused());

  function keepAssistantNotification(notification, botId, messageId) {
    assistantNotifications.add(notification);
    const forget = () => assistantNotifications.delete(notification);
    notification.once("click", () => {
      note?.("notification_clicked", "assistant");
      forget();
      if (!getWindow() || getWindow().isDestroyed() || isQuitting()) return;
      pendingAssistantClick = { botId, messageId };
      if (process.platform === "darwin") app.focus({ steal: true });
      if (getWindow().isMinimized()) getWindow().restore();
      getWindow().show();
      getWindow().focus();
      getWindow().webContents.send("assistant-notification-click");
    });
    notification.once("close", forget);
    notification.once("failed", forget);
  }

  async function restoreAssistantNotifications() {
    if (process.platform !== "darwin" || !Notification?.getHistory) return;
    const { settings } = await request("/assistant");
    if (!settings?.enabled || !settings.systemNotifications) return;
    for (const notification of await Notification.getHistory()) {
      if (notification.groupId !== assistantNotificationGroup) continue;
      const match = /^([a-f0-9]{32}):([a-f0-9]{32})$/.exec(notification.id);
      if (match && match[1] === settings.botId) keepAssistantNotification(notification, match[1], match[2]);
    }
  }

  async function deliverAssistantNotification() {
    if (assistantNoticeInFlight || !assistantInBackground()) return;
    assistantNoticeInFlight = true;
    try {
      const { claimed, reminderId, messageId, botId } = await request("/assistant", { action: "claim_system" });
      if (!claimed) return;
      const report = (outcome) => request("/assistant", { action: "system_result", reminderId, outcome }).catch(() => {});
      if (!assistantInBackground()) return await report("skipped");
      try {
        if (!Notification?.isSupported()) return await report("failed");
        const notification = new Notification({
          id: botId + ":" + messageId,
          groupId: assistantNotificationGroup,
          title: nativeText("Yobo"),
          body: nativeText("You have a time-sensitive reminder."),
        });
        keepAssistantNotification(notification, botId, messageId);
        notification.once("show", () => { note?.("notification_shown", "assistant"); void report("requested"); });
        notification.once("failed", () => { note?.("notification_failed", "assistant"); void report("failed"); });
        note?.("notification", "assistant");
        notification.show();
      } catch {
        await report("failed");
      }
    } catch {
      // The immutable chat message stays available even if the desktop bridge disconnects.
    } finally {
      assistantNoticeInFlight = false;
    }
  }

  const deviceNotificationGroup = "yobo-lan";
  const deviceNotifications = new Map();
  let pendingDeviceNotification;
  const deviceNotificationID = (id) => typeof id === "string" && /^[a-f0-9]{32}$/.test(id);

  ipcMain.handle("show-device-notification", (event, target) => {
    validate(event);
    const { environment, conversation, item } = target ?? {};
    if (event.senderFrame !== getWindow().webContents.mainFrame || ![environment, conversation, item].every(deviceNotificationID))
      throw Error("Invalid device notification.");
    if (!assistantInBackground()) return true;
    if (!Notification?.isSupported()) return false;
    const key = environment + ":" + conversation + ":" + item;
    const existing = deviceNotifications.get(key);
    if (existing) return existing.result;
    const notification = new Notification({ id: randomUUID(), groupId: `${deviceNotificationGroup}:${environment}`,
      title: nativeText("Yobo"), body: nativeText("Open Yobo to see an update.") });
    let resolve;
    const result = new Promise((settle) => { resolve = settle; });
    const record = { environment, result, shown: false, retire };
    const active = () => deviceNotifications.get(key) === record;
    const timeout = setTimeout(retire, 5000);
    timeout.unref();
    let expiry;
    function retire() {
      if (!active()) return;
      deviceNotifications.delete(key);
      clearTimeout(timeout);
      clearTimeout(expiry);
      resolve(false);
      if (record.shown) notification.close();
    }
    notification.once("show", () => {
      if (!active()) {
        notification.close();
        return;
      }
      clearTimeout(timeout);
      record.shown = true;
      note?.("notification_shown", "device");
      expiry = setTimeout(retire, 2 * 60 * 60 * 1000);
      expiry.unref();
      resolve(true);
    });
    notification.once("failed", retire);
    notification.once("failed", () => note?.("notification_failed", "device"));
    notification.once("click", () => {
      if (!active() || !getWindow() || getWindow().isDestroyed() || isQuitting()) return;
      pendingDeviceNotification = { environment, conversation, item };
      note?.("notification_clicked", "device");
      if (process.platform === "darwin") app.focus({ steal: true });
      if (getWindow().isMinimized()) getWindow().restore();
      getWindow().show();
      getWindow().focus();
      getWindow().webContents.send("device-notification-click");
    });
    deviceNotifications.set(key, record);
    note?.("notification", "device");
    notification.show();
    return result;
  });
  ipcMain.handle("clear-device-notifications", async (event, environment) => {
    validate(event);
    if (event.senderFrame !== getWindow().webContents.mainFrame || !deviceNotificationID(environment))
      throw Error("Invalid device notification environment.");
    if (pendingDeviceNotification?.environment === environment) pendingDeviceNotification = undefined;
    for (const notice of deviceNotifications.values()) {
      if (notice.environment === environment) notice.retire();
    }
    if (process.platform !== "darwin" || !Notification?.getHistory) return;
    const history = await Notification.getHistory().catch(() => []);
    for (const notice of history) {
      if (notice.groupId === `${deviceNotificationGroup}:${environment}` ||
          (notice.groupId === deviceNotificationGroup && notice.id.startsWith(environment + ":"))) notice.close();
    }
  });
  ipcMain.handle("take-device-notification-click", (event) => {
    validate(event);
    if (event.senderFrame !== getWindow().webContents.mainFrame) throw Error("Untrusted page.");
    const target = pendingDeviceNotification;
    pendingDeviceNotification = undefined;
    return target;
  });

  ipcMain.handle("take-assistant-notification-click", (event) => {
    validate(event);
    const target = pendingAssistantClick;
    pendingAssistantClick = undefined;
    return target;
  });

  return { restoreAssistantNotifications, deliverAssistantNotification };
};

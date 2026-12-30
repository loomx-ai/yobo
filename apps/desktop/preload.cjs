const { contextBridge, ipcRenderer } = require("electron");
contextBridge.exposeInMainWorld("desktop", {
  platform: process.platform,
  updates: process.platform === "darwin" && process.argv.includes("--yobo-updates") ? {
    resume: () => ipcRenderer.invoke("yobo-update-resume"),
    download: version => ipcRenderer.invoke("yobo-update-download", version),
    finish: (version, context) => ipcRenderer.invoke("yobo-update-finish", version, context),
    subscribe: callback => {
      let initial = true;
      const changed = (_event, state) => {
        initial = false;
        callback(state);
      };
      ipcRenderer.on("yobo-update-changed", changed);
      void ipcRenderer.invoke("yobo-update-status").then(state => {
        if (initial) callback(state);
      }).catch(() => {});
      return () => {
        initial = false;
        ipcRenderer.removeListener("yobo-update-changed", changed);
      };
    },
  } : undefined,
  statistics: (op, value) => ipcRenderer.invoke("statistics", op, value),
  onSystemResume: (callback) => {
    const resume = () => callback();
    ipcRenderer.on("system-resume", resume);
    return () => { ipcRenderer.removeListener("system-resume", resume); };
  },
  backgroundHostStatus: () => ipcRenderer.invoke("yobo-background-status"),
  setBackgroundHost: (enabled) => ipcRenderer.invoke("yobo-background-switch", enabled),
  copyText: (text) => ipcRenderer.invoke("copy-text", text),
  chooseDirectory: () => ipcRenderer.invoke("choose-directory"),
  openFile: (id) => ipcRenderer.invoke("open-file", id),
  loomxSignIn: (action) => ipcRenderer.invoke("loomx-sign-in", action),
  returnFromLoomxSignIn: () => ipcRenderer.invoke("loomx-sign-in-return"),
  loginCodex: () => ipcRenderer.invoke("login-codex"),
  loginQoder: () => ipcRenderer.invoke("login-qoder"),
  saveKey: (key) => ipcRenderer.invoke("save-key", key),
  openConnectorAuthorization: (id) => ipcRenderer.invoke("connector-authorize", id),
  macAppAccess: () => ipcRenderer.invoke("mac-app-access"),
  macAppSettings: (permission) => ipcRenderer.invoke("mac-app-settings", permission),
  clearDeviceNotifications: (environment) => ipcRenderer.invoke("clear-device-notifications", environment),
  showDeviceNotification: (target) => ipcRenderer.invoke("show-device-notification", target),
  onDeviceNotification: (callback) => {
    const read = () => void ipcRenderer.invoke("take-device-notification-click").then((target) => {
      if (target) callback(target);
    }).catch(() => {});
    ipcRenderer.on("device-notification-click", read);
    read();
    return () => ipcRenderer.removeListener("device-notification-click", read);
  },
  onAssistantNotification: (callback) => {
    const read = () => void ipcRenderer.invoke("take-assistant-notification-click").then((target) => {
      if (target) callback(target);
    }).catch(() => {});
    ipcRenderer.on("assistant-notification-click", read);
    read();
    return () => ipcRenderer.removeListener("assistant-notification-click", read);
  },
});

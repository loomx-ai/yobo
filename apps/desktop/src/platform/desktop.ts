// The preload bridge is desktop-specific. Shared HTTP code must remain usable
// without importing Electron capabilities or touching the browser at import time.
export function usageAction(action: string) {
  void getDesktop()?.statistics?.("action", action).catch(() => {});
}

export type DesktopUpdate = {
  phase: "available" | "downloading" | "installing" | "ready" | "waiting" | "restarting" | "failed";
  current: string;
  version: string;
  size: number;
  received?: number;
};

type UpdateSession = { botId: string; address: string; draft: string };

export type DesktopAPI = {
  updates?: {
    resume: () => Promise<({ version: string } & Partial<UpdateSession>) | undefined>;
    subscribe: (callback: (state?: DesktopUpdate) => void) => () => void;
    download: (version: string) => Promise<void>;
    finish: (version: string, context: UpdateSession) => Promise<void>;
  };
  statistics?: (op: "ready" | "status" | "on" | "off" | "shown" | "preview" | "action", value?: string) =>
    Promise<{ enabled: boolean; notice?: boolean; blocked?: boolean; invalid?: boolean; unavailable?: boolean } | undefined>;
  backgroundHostStatus: () => Promise<BackgroundHostStatus>;
  setBackgroundHost: (enabled: boolean) => Promise<void>;
  copyText: (text: string) => Promise<void>;
  chooseDirectory: () => Promise<string | null>;
  openFile: (id: string) => Promise<void>;
  loomxSignIn: (action: "start" | "reopen" | "copy") => Promise<{ error?: string }>;
  returnFromLoomxSignIn: () => Promise<void>;
  loginCodex: () => Promise<{ error?: string }>;
  loginQoder: () => Promise<{ error?: string }>;
  saveKey: (key: string) => Promise<void>;
  openConnectorAuthorization: (id: string) => Promise<void>;
  macAppAccess: () => Promise<Record<MacAppPermission, string> | null>;
  macAppSettings: (permission: MacAppPermission) => Promise<void>;
  onAssistantNotification: (callback: (target: AssistantNotificationTarget) => void) => () => void;
  clearDeviceNotifications: (environment: string) => Promise<void>;
  showDeviceNotification: (target: DeviceNotificationLocation) => Promise<boolean>;
  onDeviceNotification: (callback: (target: DeviceNotificationLocation) => void) => () => void;
  onSystemResume: (callback: () => void) => () => void;
  platform: string;
};
export type BackgroundHostStatus = {
  supported: boolean;
  enabled: boolean;
  check?: {
    environmentId: string;
    harnesses: Record<string, "needs_unlock" | "sign_in_required" | "runtime_unavailable">;
    directories: string[];
  };
};
export type DeviceNotificationLocation = { environment: string; conversation: string; item: string };
export type AssistantNotificationTarget = { botId: string; messageId: string };
export type MacAppPermission = "screen" | "accessibility";
declare global {
  interface Window {
    desktop?: DesktopAPI;
  }
}

export const getDesktop = () => window.desktop;

export function initializeDesktopSession() {
  const supplied = new URLSearchParams(location.hash.slice(1)).get("token");
  if (supplied) {
    sessionStorage.setItem("yobo-token", supplied);
    history.replaceState(null, "", location.pathname);
  }
}

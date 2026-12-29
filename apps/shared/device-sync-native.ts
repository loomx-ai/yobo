import { readSharedFile, type SharedFile, type Environment } from "./device-sync.ts";

const localRequest = (path: string, init: RequestInit = {}) => {
  const headers = new Headers(init.headers);
  headers.set("Authorization", `Bearer ${sessionStorage.getItem("yobo-token") ?? ""}`);
  return fetch("/v1" + path, { ...init, headers, redirect: "error", cache: "no-store", credentials: "omit" });
};

export const localDeviceRequest = (path: string, init: RequestInit = {}) =>
  localRequest("/device-sync/client" + path, init);

export function localDeviceFile(id: string, file: SharedFile, signal?: AbortSignal) {
  return readSharedFile(file, (range) => localRequest("/files/" + encodeURIComponent(id), {
    signal, headers: range ? { Range: range } : undefined,
  }), signal);
}

export function nativeDeviceRequest(environment: Environment, route: string, target: string, init: RequestInit) {
  if (!environment.native) return;
  const headers = new Headers(init.headers);
  headers.set("X-Yobo-Profile", environment.profile);
  headers.set("X-Yobo-Route", route);
  headers.set("X-Yobo-Host-Key", environment.publicKey);
  return localDeviceRequest("/environments/" + environment.id + target, { ...init, headers });
}

async function cachePath(profile: string, id: string, entry: string) {
  const bytes = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(profile));
  const hash = Array.from(new Uint8Array(bytes), (value) => value.toString(16).padStart(2, "0")).join("");
  return `/cache/${hash}/${id}/${entry}`;
}

export async function nativeCache<T>(profile: string, id: string, entry: string, value?: T, consumeDraft = false): Promise<T | undefined> {
  const path = await cachePath(profile, id, entry);
  if (value === undefined) {
    const response = await localDeviceRequest(path, { headers: { "X-Yobo-Cache-Profile": profile } });
    if (response.status === 404) return;
    if (!response.ok) throw Error("storage_unavailable");
    return response.headers.get("Content-Type") === "application/octet-stream"
      ? new Uint8Array(await response.arrayBuffer()) as T
      : response.json() as Promise<T>;
  }
  const binary = value instanceof Uint8Array;
  const response = await localDeviceRequest(path, {
    method: "PUT",
    headers: { "Content-Type": binary ? "application/octet-stream" : "application/json", "X-Yobo-Cache-Profile": profile,
      ...(consumeDraft ? { "X-Yobo-Consume-Draft": "true" } : {}) },
    body: binary ? new Uint8Array(value) : JSON.stringify(value),
  });
  if (!response.ok) throw Error("storage_unavailable");
  return value;
}

export async function deleteNativeCache(profile: string, id: string, entry = "", keepOutgoing = false) {
  const path = await cachePath(profile, id, entry);
  const response = await localDeviceRequest(path + (keepOutgoing ? "?keepOutgoing=true" : ""), { method: "DELETE" });
  if (!response.ok) throw Error("storage_unavailable");
}


export async function clearNativePartitionNotifications(environment: Environment) {
  if (environment.native && (environment.profile === "lan" || environment.profile.startsWith("peer-"))) {
    await globalThis.window?.desktop?.clearDeviceNotifications?.(environment.id).catch(() => {});
  }
}

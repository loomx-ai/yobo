import type { AssistantCommand, AssistantResult } from "./schema";

export async function api<T>(path: string, body?: unknown, method?: string, signal?: AbortSignal): Promise<T> {
  const response = await request(path, body, method, signal);
  return response.json();
}

export async function request(path: string, body?: unknown, method?: string, signal?: AbortSignal, tag?: string) {
  const isForm = body instanceof FormData;
  const response = await fetch("/v1" + path, {
    signal,
    method: method || (body !== undefined ? "POST" : "GET"),
    headers: {
      Authorization: `Bearer ${sessionStorage.getItem("yobo-token") || ""}`,
      ...(tag ? { "If-None-Match": tag } : {}),
      ...(body !== undefined && !isForm ? { "Content-Type": "application/json" } : {}),
    },
    body: body === undefined ? undefined : isForm ? body : JSON.stringify(body),
  });
  if (!response.ok && !(tag && response.status === 304)) {
    const data = await response.json().catch(() => ({
      error: response.status === 401 ? "Cannot connect to the local service. Reopen the desktop app." : "Request failed",
    }));
    throw Error(data.error || `Request failed (${response.status})`);
  }
  return response;
}
export function assistantCommand(input: AssistantCommand) {
  return api<AssistantResult>("/assistant", input);
}

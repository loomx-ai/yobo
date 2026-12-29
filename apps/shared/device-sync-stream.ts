const maxFrameBytes = 1 << 20;
const maxEventBytes = 4 << 20;
// The host sends a frame at least every 15 seconds when idle.
const streamIdleTimeout = 45_000;

interface MultipartEvent {
  name: string;
  index: number;
  bytes: number;
  decoder: TextDecoder;
  chunks: string[];
}

export async function readDeviceStream(
  body: ReadableStream<Uint8Array<ArrayBuffer>>,
  receive: (event: string, value: unknown) => Promise<void>,
  signal: AbortSignal,
  resetRequired: () => Error,
) {
  const reader = body.pipeThrough(new TextDecoderStream()).getReader();
  const encoder = new TextEncoder();
  let pending = "";
  let multipart: MultipartEvent | undefined;

  function parse(data: string): unknown {
    try {
      return JSON.parse(data);
    } catch {
      throw resetRequired();
    }
  }

  async function dispatch(name: string, data: string) {
    if (name === "reset_required") multipart = undefined;
    if (name !== "commit_part" && name !== "live_snapshot_part" && name !== "live_delta_part") {
      if (multipart) throw resetRequired();
      return receive(name, parse(data));
    }

    const value = parse(data) as { index?: unknown; final?: unknown; data?: unknown } | null;
    if (!value || typeof value.final !== "boolean" || typeof value.data !== "string" || !value.data.length) {
      throw resetRequired();
    }
    multipart ??= { name, index: 0, bytes: 0, decoder: new TextDecoder("utf-8", { fatal: true }), chunks: [] };
    if (multipart.name !== name || value.index !== multipart.index) throw resetRequired();

    try {
      const bytes = Uint8Array.from(atob(value.data), (byte) => byte.charCodeAt(0));
      multipart.bytes += bytes.length;
      if (multipart.bytes > maxEventBytes) throw resetRequired();
      multipart.chunks.push(multipart.decoder.decode(bytes, { stream: !value.final }));
    } catch {
      throw resetRequired();
    }
    multipart.index++;
    if (value.final) {
      const assembled = parse(multipart.chunks.join(""));
      multipart = undefined;
      await receive(name.slice(0, -5), assembled);
    }
  }

  try {
    while (!signal.aborted) {
      const timer = setTimeout(() => { void reader.cancel().catch(() => {}); }, streamIdleTimeout);
      const { value, done } = await reader.read().finally(() => clearTimeout(timer));
      if (done || signal.aborted) break;
      pending += value;
      let at = pending.indexOf("\n\n");
      while (at >= 0 && !signal.aborted) {
        const frame = pending.slice(0, at);
        pending = pending.slice(at + 2);
        if (frame.length + 2 > maxFrameBytes || encoder.encode(frame).length + 2 > maxFrameBytes) {
          throw resetRequired();
        }
        const [label, data] = frame.split("\n");
        if (label?.startsWith("event: ") && data?.startsWith("data: ")) await dispatch(label.slice(7), data.slice(6));
        at = pending.indexOf("\n\n");
      }
      if (pending.length > maxFrameBytes) throw resetRequired();
    }
  } finally {
    await reader.cancel().catch(() => {});
  }
}

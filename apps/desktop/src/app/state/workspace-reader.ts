import type { LiveFrame, Snapshot } from "../../../../shared/schema.ts";

type FetchPage = (path: string, tag?: string) => Promise<Response>;

// Preserve the sub-millisecond precision of the owner's RFC3339Nano ordering.
function after(a: string, b: string) {
  const delta = Date.parse(a) - Date.parse(b);
  if (delta !== 0) return delta > 0;
  const fraction = (time: string) => (time.match(/\.(\d+)/)?.[1] ?? "").padEnd(9, "0");
  return fraction(a) > fraction(b);
}

// A page is replaced on every sequence gap, owner change or navigation.
// Only clocks and ephemeral progress may change within the same base.
export function workspaceReader(fetchPage: FetchPage) {
  let conversation = "", from = "", newerThan = "", artifacts = "", generation = 0;
  let cached: Snapshot | undefined, tag: string | undefined;
  const invalidate = () => { generation++; cached = undefined; tag = undefined; };
  const select = (id: string, message?: string, filesFor = "") => {
    if (id === conversation && (!message || from === message) && filesFor === artifacts) return false;
    // Clearing a one-shot locate request must preserve the resulting window.
    if (id !== conversation || message) {
      from = message ?? "";
      newerThan = "";
    }
    conversation = id;
    artifacts = filesFor;
    invalidate();
    return true;
  };
  const move = (direction: "before" | "after" | "latest") => {
    const cursor = direction === "latest" ? "" : cached?.page?.[direction];
    if (cursor === undefined) return;
    from = direction === "before" ? cursor : "";
    newerThan = direction === "after" ? cursor : "";
    invalidate();
  };
  const read = async (allowRebase = true): Promise<Snapshot> => {
    const current = generation;
    const query = new URLSearchParams({ view: "workspace", conversation, from, after: newerThan, artifacts });
    if (cached?.page) query.set("base", cached.page.base);
    const response = await fetchPage("/state?" + query, tag);
    if (current !== generation) return read();
    if (response.status === 304 && cached) return cached;
    const result: Snapshot | LiveFrame = await response.json();
    if (current !== generation) return read();
    tag = response.headers.get("ETag") ?? undefined;
    if ("state" in result) {
      // A full window anchored by a previous page can run out of space for
      // new replies. Keep following the tail, but never leave a page the user
      // deliberately navigated to (move/select cleared the cached snapshot).
      if (cached?.page && !cached.page.after && result.page?.after && (from || newerThan)) {
        move("latest");
        return read(false);
      }
      return cached = result;
    }
    if (!cached?.page || result.base !== cached.page.base || result.sequence !== cached.sequence) {
      invalidate();
      if (!allowRebase) throw new Error("Invalid workspace response.");
      return read(false);
    }
    const state = cached.state;
    const streamPositions = result.streamPositions;
    for (const [id, position] of Object.entries(streamPositions ?? {})) {
      const scope = state.runs.find(r => r.id === id)?.conversationId;
      position.beforeMessageId = state.messages.find(m => m.conversationId === scope && after(m.created, position.created))?.id;
    }
    return cached = { ...cached, streams: result.streams, streamPositions, viewingImageRunIds: result.viewingImageRunIds,
      runProgress: result.runProgress, state: { ...state,
        runs: state.runs.map(r => r.id in result.runClocks ? { ...r, activeElapsedMs: result.runClocks[r.id] } : r),
        workItems: state.workItems.map(w => w.id in result.workClocks ? { ...w, activeElapsedMs: result.workClocks[w.id] } : w),
      } };
  };
  return { read, select, older: () => move("before"), newer: () => move("after"), latest: () => move("latest") };
}

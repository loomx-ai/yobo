import assert from "node:assert/strict";
import test from "node:test";
import { workspaceReader } from "./workspace-reader.ts";

const page = (conversation: string, sequence = 4) => ({ page: { base: "bound", before: "first", conversation }, sequence,
  state: { messages: [{ id: "first", conversationId: conversation, created: "2026-01-01T00:00:00.000000002Z" }],
    runs: [{ id: "run", conversationId: conversation }], workItems: [{ id: "work" }] } });
test("workspace deltas reuse the history, rebase on gaps and retain nanosecond ordering", async () => {
  const paths: URLSearchParams[] = [];
  const responses = [Response.json(page("a")), Response.json({ base: "bound", sequence: 4,
    runClocks: { run: 1000 }, workClocks: { work: 1000 },
    streamPositions: { run: { id: "reply", created: "2026-01-01T00:00:00.000000001Z" } } }),
    new Response(null, {status: 304}), Response.json({base: "bound", sequence: 7}),
    Response.json(page("a", 7)), Response.json(page("a", 7))];
  const reader = workspaceReader(async path => {
    paths.push(new URL(path, "http://localhost").searchParams);
    return responses.shift()!;
  });
  reader.select("a");
  const a = await reader.read();
  const live = await reader.read();
  assert.equal(live.state.messages, a.state.messages);
  assert.equal(live.state.runs[0].activeElapsedMs, 1000);
  assert.equal(live.state.workItems[0].activeElapsedMs, 1000);
  assert.equal(live.streamPositions?.run.beforeMessageId, "first");
  assert.equal(await reader.read(), live);
  assert.equal((await reader.read()).sequence, 7);
  assert.equal(paths[3].get("base"), "bound");
  assert.equal(paths[4].has("base"), false);
  reader.older();
  await reader.read();
  assert.equal(paths[5].get("from"), "first");
});
test("a reply in flight cannot replace a newer navigation or a legacy full snapshot", async () => {
  let finish!: (response: Response) => void;
  const wait = new Promise<Response>(resolve => { finish = resolve; });
  const reader = workspaceReader(async path => path.includes("conversation=a") ? wait : Response.json(page("b")));
  reader.select("a");
  const pending = reader.read();
  reader.select("b", "target");
  finish(Response.json(page("a")));
  assert.equal((await pending).page?.conversation, "b");
  const legacy = workspaceReader(async () => Response.json({ sequence: 2, state: {} }));
  assert.equal((await legacy.read()).sequence, 2);
});

test("a malformed owner cannot keep requesting the same replacement page", async () => {
  let calls = 0;
  const reader = workspaceReader(async () => {
    calls++;
    return Response.json({ base: "unknown", sequence: 3 });
  });
  await assert.rejects(reader.read(), /Invalid workspace response/);
  assert.equal(calls, 2);
});

test("deep links keep a bounded position until paging, jumping to latest or switching scopes", async () => {
  const paths: URLSearchParams[] = [];
  const reader = workspaceReader(async path => {
    const query = new URL(path, "http://localhost").searchParams;
    paths.push(query);
    const response = page(query.get("conversation")!);
    return Response.json({ ...response, page: { ...response.page, after: "last" } });
  });
  reader.select("a", "linked");
  await reader.read();
  assert.equal(reader.select("a"), false);
  await reader.read();
  assert.equal(paths.at(-1)?.get("from"), "linked");
  reader.newer();
  await reader.read();
  assert.equal(paths.at(-1)?.get("after"), "last");
  assert.equal(paths.at(-1)?.get("from"), "");
  reader.select("a", undefined, "main");
  await reader.read();
  assert.equal(paths.at(-1)?.get("artifacts"), "main");
  assert.equal(paths.at(-1)?.get("after"), "last");
  reader.older();
  await reader.read();
  assert.equal(paths.at(-1)?.get("after"), "");
  assert.equal(paths.at(-1)?.get("from"), "first");
  reader.latest();
  await reader.read();
  assert.equal(paths.at(-1)?.get("from"), "");
  assert.equal(paths.at(-1)?.get("after"), "");
  reader.newer();
  reader.select("b");
  await reader.read();
  for (const key of ["after", "from", "artifacts"]) assert.equal(paths.at(-1)?.get(key), "");
});

test("a refreshed full window follows new replies only if the previous page reached the tail", async () => {
  for (const direction of ["older", "newer"] as const) {
    const paths: URLSearchParams[] = [];
    const reader = workspaceReader(async path => {
      const query = new URL(path, "http://localhost").searchParams;
      paths.push(query);
      const result = page("a", paths.length);
      const detached = paths.length === 3 || (direction === "newer" && paths.length === 1);
      return Response.json({ ...result, page: { ...result.page, after: detached ? "edge" : undefined } });
    });
    reader.select("a", direction === "newer" ? "deep-link" : undefined);
    await reader.read();
    reader[direction]();
    const expanded = await reader.read();
    assert.equal(expanded.page?.after, undefined);
    const updated = await reader.read();
    assert.equal(updated.page?.after, undefined);
    assert.equal(updated.sequence, 4);
    assert.equal(paths[2].get("base"), "bound");
    assert.equal(paths[3].has("base"), false);
    assert.equal(paths[3].get("from"), "");
    assert.equal(paths[3].get("after"), "");
  }
});

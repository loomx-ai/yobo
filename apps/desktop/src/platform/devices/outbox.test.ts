import assert from "node:assert/strict";
import { test } from "node:test";
import type { Environment, Pending } from "../../../../shared/device-sync.ts";
import { repairOutboxIndex } from "./outbox.ts";

const environment: Environment = { id: "host", profile: "profile", name: "Host", publicKey: "", routes: [], trusted: true };
const index = "outbox-index";
const marker = "outbox/metadata/indexed";
const pending = (id: string): Pending[] => [{
  command: { commandId: id, environmentId: environment.id, expectedDataEpoch: "epoch", target: id, type: "message.send", payload: { text: "test", workspaceRef: "workspace" } },
}];

if (!navigator.locks) {
  Object.defineProperty(navigator, "locks", {
    value: { request: (_name: string, { signal }: { signal?: AbortSignal }, run: () => unknown) => {
      signal?.throwIfAborted();
      return run();
    } },
  });
}

function storage(entries: Map<string, unknown>) {
  const reads: string[] = [];
  const access = {
    async entry<T>(name: string, value?: T) {
      if (value !== undefined) entries.set(name, value);
      else reads.push(name);
      return entries.get(name) as T | undefined;
    },
    async clear(name: string) { entries.delete(name); },
  };
  const repair = (scopes: string[]) => repairOutboxIndex(environment, scopes, new AbortController().signal, access);
  return { access, reads, repair };
}

test("legacy pending queues are indexed and previously checked idle scopes stay cold", async () => {
  const busy = pending("old");
  const entries = new Map<string, unknown>([[index, ["existing"]], ["outbox/old", busy]]);
  const { reads, repair } = storage(entries);
  await repair(["existing", "old", "idle"]);
  assert.deepEqual(entries.get(index), ["existing", "old"]);
  assert.equal(entries.get("outbox/old"), busy);
  assert.deepEqual(reads.filter((name) => name.startsWith("outbox/") && name !== marker), ["outbox/old", "outbox/idle"]);

  const restarted = storage(entries);
  await restarted.repair(["existing", "old", "idle"]);
  assert.deepEqual(restarted.reads, [marker]);

  entries.set("outbox/later", pending("later"));
  await restarted.repair(["existing", "old", "idle", "later"]);
  assert.deepEqual(entries.get(index), ["existing", "old", "later"]);
  assert.deepEqual(restarted.reads.filter((name) => name.startsWith("outbox/") && name !== marker), ["outbox/later"]);
});

test("interrupted repair can resume without duplicating indexed scopes", async ({ mock }) => {
  const entries = new Map<string, unknown>([["outbox/old", pending("old")]]);
  const { access, repair } = storage(entries);
  const entry = access.entry;
  mock.method(access, "entry", async <T,>(name: string, value?: T) => {
    if (name === marker && value !== undefined) throw new TypeError("lost write");
    return entry(name, value);
  });
  await assert.rejects(repair(["old", "idle"]), TypeError);
  assert.deepEqual(entries.get(index), ["old"]);

  const restarted = storage(entries);
  await restarted.repair(["old", "idle"]);
  assert.deepEqual(entries.get(index), ["old"]);
  assert.ok(!restarted.reads.includes("outbox/old"));
});

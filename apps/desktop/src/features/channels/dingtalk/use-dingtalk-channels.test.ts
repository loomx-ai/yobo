import assert from "node:assert/strict";
import test from "node:test";
import type { DingTalkChannel } from "../../../../../shared/schema.ts";
import { createDingTalkChannelQuery } from "./use-dingtalk-channels.ts";

const turn = () => new Promise<void>((resolve) => setImmediate(resolve));

function row(name: string, state = "failed"): DingTalkChannel {
  return {
    account: { id: "robot", name } as DingTalkChannel["account"],
    status: "online",
    warnings: [],
    conversations: [],
    deliveries: [{ id: "delivery", state } as DingTalkChannel["deliveries"][number]],
    targets: [],
    bindingCandidates: [],
  };
}

function fixture(visible = true) {
  const reads: {
    resolve: (rows: DingTalkChannel[]) => void;
    reject: (error: Error) => void;
    signal: AbortSignal;
  }[] = [];
  const timers = new Set<() => void>();
  const visibilityListeners = new Set<() => void>();
  const query = createDingTalkChannelQuery({
    read(signal) {
      return new Promise((resolve, reject) => { reads.push({ signal, resolve, reject }); });
    },
    poll(tick) {
      timers.add(tick);
      return () => { timers.delete(tick); };
    },
    visible: () => visible,
    watchVisibility(notify) {
      visibilityListeners.add(notify);
      return () => { visibilityListeners.delete(notify); };
    },
  });
  return {
    query, reads, timers, visibilityListeners,
    tick: () => timers.forEach((tick) => tick()),
    show(value: boolean) {
      visible = value;
      visibilityListeners.forEach((notify) => notify());
    },
  };
}

test("visible DingTalk views share one poll and a Bot entry reads without keeping the poll alive", async () => {
  const f = fixture(false);
  const closeSettings = f.query.subscribe(() => {}, true);
  const closeConversation = f.query.subscribe(() => {}, true);
  await turn();
  assert.equal(f.reads.length, 0);
  assert.equal(f.timers.size, 0);

  f.show(true);
  await turn();
  assert.equal(f.reads.length, 1);
  assert.equal(f.timers.size, 1);
  f.tick();
  await turn();
  assert.equal(f.reads.length, 1);
  f.reads[0].reject(Error("Service offline"));
  await turn();
  assert.equal(f.query.getSnapshot().error, "Service offline");

  const closeBotEntry = f.query.subscribe(() => {}, false);
  closeSettings();
  f.tick();
  await turn();
  assert.equal(f.reads.length, 2);
  f.reads[1].resolve([row("Online")]);
  await turn();
  assert.deepEqual(f.query.getSnapshot(), { rows: [row("Online")] });

  f.show(false);
  f.tick();
  await turn();
  assert.equal(f.reads.length, 2);
  assert.equal(f.timers.size, 0);
  f.show(true);
  await turn();
  assert.equal(f.reads.length, 3);
  assert.equal(f.timers.size, 1);

  closeConversation();
  assert.equal(f.timers.size, 0);
  assert.equal(f.reads[2].signal.aborted, false);
  closeBotEntry();
  assert.equal(f.reads[2].signal.aborted, true);
  assert.equal(f.visibilityListeners.size, 0);
  f.reads[2].resolve([row("Closed")]);
  await turn();
  assert.deepEqual(f.query.getSnapshot(), {});
});

test("mutation refreshes coalesce and a late poll cannot revert settings or a retry", async () => {
  const f = fixture();
  const seen: [string, string][] = [];
  const unsubscribe = f.query.subscribe(() => {
    const channel = f.query.getSnapshot().rows?.[0];
    if (channel) seen.push([channel.account.name, channel.deliveries[0].state]);
  }, true);
  await turn();
  f.reads[0].resolve([row("Original")]);
  await turn();
  f.tick();
  await turn();

  const save = f.query.refresh();
  const retry = f.query.refresh((rows) => rows.map((channel) => ({
    ...channel,
    deliveries: channel.deliveries.map((delivery) => ({ ...delivery, state: "pending" })),
  })));
  assert.equal(f.reads[1].signal.aborted, true);
  assert.deepEqual(f.query.getSnapshot(), { rows: [row("Original", "pending")] });
  f.tick();
  await turn();
  assert.equal(f.reads.length, 2);
  f.reads[1].resolve([row("Stale poll")]);
  await turn();
  assert.equal(f.reads.length, 3);
  assert.deepEqual(seen, [["Original", "failed"], ["Original", "pending"]]);

  f.reads[2].resolve([row("Saved", "sent")]);
  await Promise.all([save, retry]);
  assert.deepEqual(seen, [["Original", "failed"], ["Original", "pending"], ["Saved", "sent"]]);
  unsubscribe();
});

test("an ended subscription cannot publish or refresh a reopened DingTalk view", async () => {
  const f = fixture();
  const unsubscribe = f.query.subscribe(() => {}, true);
  await turn();
  const refresh = f.query.refresh();
  unsubscribe();

  const closeReopened = f.query.subscribe(() => {}, true);
  await turn();
  f.reads[1].resolve([row("Reopened")]);
  f.reads[0].resolve([row("Old view")]);
  await refresh;
  assert.deepEqual(f.query.getSnapshot(), { rows: [row("Reopened")] });
  assert.equal(f.reads.length, 2);
  closeReopened();
});

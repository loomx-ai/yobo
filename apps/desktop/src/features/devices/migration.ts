import { useEffect, useRef } from "react";
import type { MigrationAddress, MigrationOwner, MigrationSummary, State } from "../../../../shared/schema";
import type { RemoteBot } from "./desktop";

type MigrationRow = { address: MigrationAddress; owner: MigrationOwner };
const visibleDrafts = new Map<string, () => string | undefined>();
const carriedDrafts = new Map<string, string>();

export function mergeMigrationDraft(current: string, text: string) {
  if (!text.trim() || current === text || current.endsWith("\n\n" + text)) return current;
  return current ? current + "\n\n" + text : text;
}

export function stageMigrationDraft(target: string, text: string) {
  if (text.trim()) carriedDrafts.set(target, mergeMigrationDraft(carriedDrafts.get(target) ?? "", text));
}

export function captureMigrationDraft(source: string) {
  return visibleDrafts.get(source)?.();
}

export function carryMigrationDraft(source: string, target: string, captured?: string) {
  const draft = captureMigrationDraft(source) ?? captured;
  if (draft) stageMigrationDraft(target, draft);
}

export function useMigrationDraft(address: string, ready: boolean, read: () => string | undefined, apply: (text: string) => void) {
  const latest = useRef({ read, apply });
  latest.current = { read, apply };
  useEffect(() => {
    if (!address) return;
    visibleDrafts.set(address, () => latest.current.read());
    return () => { visibleDrafts.delete(address); };
  }, [address]);
  useEffect(() => {
    const text = carriedDrafts.get(address);
    if (!ready || !text) return;
    carriedDrafts.delete(address);
    latest.current.apply(text);
  }, [address, ready]);
}

export function conversationOwners(state: State | undefined, localEnvironment: string, remoteBots: RemoteBot[]) {
  const rows = new Map<string, MigrationRow>();
  const current = new Map<string, MigrationRow>();
  const add = (address: MigrationAddress, migration?: MigrationSummary) => {
    const owner = migration?.owner;
    if (!owner || !owner.identity || (owner.version > 0 && !owner.proof)) return;
    const row = { address, owner };
    rows.set(address.environmentId + "/" + address.conversationId, row);
    const previous = current.get(owner.identity);
    const owns = (row: MigrationRow) => row.owner.phase === "active" &&
      row.address.environmentId === row.owner.address.environmentId && row.address.conversationId === row.owner.address.conversationId;
    if (!previous || owner.version > previous.owner.version ||
      (owner.version === previous.owner.version && owns(row) && !owns(previous))) current.set(owner.identity, row);
  };
  for (const [bot, owner] of Object.entries(state?.migrationBots ?? {})) {
    const conversation = state?.conversations.find((item) => item.botId === bot && !item.source);
    if (conversation) add({ environmentId: localEnvironment, conversationId: conversation.id, botId: bot }, owner);
  }
  for (const { environment, bot } of remoteBots) {
    if (bot.value?.conversationId) add({
      environmentId: environment.id, conversationId: bot.value.conversationId, botId: bot.id,
    }, bot.value.migration);
  }
  return {
    previousDevices(environment: string, conversation: string) {
      const row = rows.get(environment + "/" + conversation);
      if (!row || row.owner.phase !== "active" || current.get(row.owner.identity) !== row) return [];
      return [...rows.values()].flatMap(({ address, owner }) =>
        owner.identity === row.owner.identity && address !== row.address && address.environmentId !== localEnvironment
          ? [{ environment: address.environmentId, conversation: address.conversationId }] : []);
    },
    successor(environment: string, conversation: string) {
      const row = rows.get(environment + "/" + conversation);
      if (!row) return undefined;
      const owner = current.get(row.owner.identity);
      return owner && owner !== row && owner.owner.phase === "active" ? owner.address : undefined;
    },
    visible(environment: string, conversation: string) {
      const row = rows.get(environment + "/" + conversation);
      return !row || row === current.get(row.owner.identity);
    },
  };
}

export type MigrationChoice = { id: string; name: string; local?: boolean; unavailable?: string };

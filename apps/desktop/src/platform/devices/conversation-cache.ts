import { useLayoutEffect, useMemo } from "react";
import { cache, captureCacheFence, clearCacheSection, onCachePurged, type CacheFence, type Environment } from "../../../../shared/device-sync";

export function useConversationCache(environment: Environment, scope: string, epoch: string, authorization: number) {
  const access = useMemo(() => {
    let controller = new AbortController();
    let fence: Promise<CacheFence> | undefined;
    let pendingDraft: AbortController | undefined;
    return {
      get signal() { return controller.signal; },
      start() {
        controller = new AbortController();
        fence = environment.trusted ? captureCacheFence(environment) : undefined;
        // Consumers also await the original promise and report storage errors.
        void fence?.catch(() => {});
      },
      stop() { controller.abort(); },
      async entry<T>(name: string, value?: T, draft?: { name: string; text: string }) {
        const { signal } = controller;
        const captured = await fence;
        signal.throwIfAborted();
        return cache(environment, name, value, captured, signal, draft);
      },
      async saveDraft<T>(value: T) {
        controller.signal.throwIfAborted();
        pendingDraft?.abort();
        const write = new AbortController();
        pendingDraft = write;
        try {
          // Keep the last edit through navigation. The captured fence also protects queued writes after revocation.
          await cache(environment, "draft/" + scope, value, await fence, write.signal);
        } catch (error) {
          if (!write.signal.aborted) throw error;
        } finally {
          if (pendingDraft === write) pendingDraft = undefined;
        }
      },
      async clear(name: string) {
        const { signal } = controller;
        const captured = await fence;
        signal.throwIfAborted();
        return clearCacheSection(environment, name, captured);
      },
    };
  }, [environment, scope, epoch, authorization]);
  useLayoutEffect(() => {
    access.start();
    const unsubscribe = onCachePurged(environment, access.stop);
    return () => { unsubscribe(); access.stop(); };
  }, [access, environment]);
  return access;
}

export type ConversationCache = ReturnType<typeof useConversationCache>;

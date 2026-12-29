const empty: File[] = [];

export function createDraftAttachments() {
  const drafts = new Map<string, File[]>();
  const listeners = new Set<() => void>();
  const read = (scope: string) => drafts.get(scope) ?? empty;
  const write = (scope: string, files: File[]) => {
    if (files.length) drafts.set(scope, files);
    else drafts.delete(scope);
    for (const notify of listeners) notify();
  };
  return {
    read,
    write,
    consume(scope: string, sent: File[]) {
      const current = read(scope);
      if (current === sent) write(scope, empty);
      else if (sent.length) {
        const remaining = current.filter((file) => !sent.includes(file));
        if (remaining.length !== current.length) write(scope, remaining);
      }
    },
    subscribe(notify: () => void) {
      listeners.add(notify);
      return () => { listeners.delete(notify); };
    },
  };
}

export type DraftAttachments = ReturnType<typeof createDraftAttachments>;

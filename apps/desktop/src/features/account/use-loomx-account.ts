import { useEffect, useRef, useState } from "react";
import { api } from "../../../../shared/api";
import type { LoomxAccountStatus } from "../../../../shared/schema";
import { getDesktop, usageAction, type DesktopAPI } from "../../platform/desktop";

export function useLoomxAccount(ready: boolean, refresh: () => Promise<unknown>) {
  const [status, setStatus] = useState<LoomxAccountStatus>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const userId = useRef("");

  const signedInUser = status?.userId;
  useEffect(() => {
    if (!signedInUser) return;
    let live = true;
    void api("/account/connections/sync", {}).then(() => { if (live) return refresh(); }).catch(() => {});
    return () => { live = false; };
  }, [signedInUser, refresh]);

  useEffect(() => {
    if (!ready || busy) return;
    let active = true;
    let timer: number;
    async function check() {
      try {
        const next = await api<LoomxAccountStatus>("/account");
        if (!active) return;
        if (next.userId !== userId.current) await refresh();
        if (!active) return;
        if (next.userId && !userId.current && signingIn.current) {
          usageAction("account/sign_in_ok");
          signingIn.current = false;
        } else if (signingIn.current && next.error && !next.signingIn) {
          signingIn.current = false;
          usageAction("account/sign_in_failed");
        }
        userId.current = next.userId;
        setStatus((current) => current && current.userId === next.userId && current.email === next.email &&
          current.displayName === next.displayName && current.avatarUrl === next.avatarUrl &&
          current.signingIn === next.signingIn && current.error === next.error ? current : next);
        setError("");
      } catch (e) {
        if (active) {
          setError((e as Error).message);
        }
      } finally {
        if (active) timer = window.setTimeout(check, 2000);
      }
    }
    void check();
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [ready, busy, refresh]);

  const signingIn = useRef(false);
  const perform = async (operation: () => Promise<unknown>) => {
    if (busy) return;
    setBusy(true);
    try {
      await operation();
    } finally {
      setBusy(false);
    }
  };
  return {
    status,
    error,
    busy,
    signIn: (action: Parameters<DesktopAPI["loomxSignIn"]>[0]) => perform(async () => {
      if (action === "start") { signingIn.current = true; usageAction("account/sign_in_started"); }
      const desktop = getDesktop();
      if (!desktop) throw Error("Open Yobo desktop to sign in to LoomX");
      const result = await desktop.loomxSignIn(action).catch(() => {
        if (action === "start") { signingIn.current = false; usageAction("account/sign_in_failed"); }
        throw Error("Could not start LoomX sign-in.");
      });
      if (result.error) {
        if (action === "start") { signingIn.current = false; usageAction("account/sign_in_failed"); }
        throw Error(result.error);
      }
      if (action === "start") setStatus({ userId: "", email: "", signingIn: true });
    }),
    cancelSignIn: () => perform(async () => {
      await api("/account/login/cancel", {});
      signingIn.current = false;
      usageAction("account/sign_in_cancelled");
      setStatus((current) => current?.userId ? current : { userId: "", email: "", signingIn: false });
    }),
    signOut: () => perform(async () => {
      usageAction("account/sign_out_started");
      await api("/account/logout", {}).catch(error => { usageAction("account/sign_out_failed"); throw error; });
      usageAction("account/sign_out_ok");
      setStatus({ userId: "", email: "", signingIn: false });
    }),
  };
}

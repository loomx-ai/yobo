import { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import logo from "../../../../../assets/brand/yobo-logo.png";
import { Modal } from "../../components/modal";
import { useErrorT, useT } from "../../i18n";
import type { useLoomxAccount } from "./use-loomx-account";
import "./sign-in-modal.css";

export function SignInModal({ account, onClose }: {
  account: ReturnType<typeof useLoomxAccount>;
  onClose: () => void;
}) {
  const t = useT();
  const errorT = useErrorT();
  const started = useRef(false);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);

  const browserAction = (action: Parameters<typeof account.signIn>[0]) => {
    started.current = true;
    setError("");
    setCopied(false);
    void account.signIn(action).then(() => {
      if (action === "copy") setCopied(true);
    }).catch((e: Error) => setError(e.message));
  };

  useEffect(() => {
    if (started.current || account.busy || !account.status || account.error) return;
    browserAction(account.status?.signingIn ? "reopen" : "start");
  });

  const cancel = () => {
    if (account.busy) return;
    void account.cancelSignIn().then(onClose).catch((e: Error) => setError(e.message));
  };
  const pending = account.status?.signingIn;
  const waiting = account.busy || pending || (!started.current && !account.error);
  const problem = error || account.error || account.status?.error;
  return (
    <Modal title={t("Sign in to LoomX")} onClose={cancel} headerless className="sign-in-screen" closeOnBackdrop={false}>
      <div className="sign-in-drag" aria-hidden="true" />
      <div className="sign-in-content">
        <h1><img src={logo} alt="" />{t("Yobo")}</h1>
        <p className="sign-in-caption">{t("Sign in to LoomX")}</p>
        {waiting && !problem && (
          <p className="sign-in-status" role="status">
            <LoaderCircle className="spin" size={16} aria-hidden="true" />
            {t(pending ? "Continue in browser" : "Opening your browser…")}
          </p>
        )}
        {problem && <p className="error-text" role="alert">{errorT(problem)}</p>}
        <div className="sign-in-actions">
          {pending ? <>
            <button disabled={account.busy} onClick={() => browserAction("reopen")}>{t("Reopen link")}</button>
            <button disabled={account.busy} onClick={() => browserAction("copy")}>{t(copied ? "Copied" : "Copy link")}</button>
          </> : !waiting && <button onClick={() => browserAction("start")}>{t("Retry")}</button>}
          <button className="sign-in-cancel" disabled={account.busy} onClick={cancel}>{t("Cancel")}</button>
        </div>
      </div>
    </Modal>
  );
}

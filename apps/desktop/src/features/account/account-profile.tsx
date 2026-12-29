import { useState } from "react";
import { User } from "lucide-react";
import type { LoomxAccountStatus } from "../../../../shared/schema";
import { useT } from "../../i18n";
import "./account-profile.css";

export function useAccountName(account?: LoomxAccountStatus) {
  const t = useT();
  return account?.displayName?.trim() || account?.email.split("@", 1)[0] || t("Signed in to LoomX");
}

export function AccountAvatar({ url }: { url?: string }) {
  const [failed, setFailed] = useState<string>();
  return <span className="account-avatar" aria-hidden="true">
    {url && failed !== url
      ? <img src={url} alt="" referrerPolicy="no-referrer" onError={() => setFailed(url)} />
      : <User size={18} />}
  </span>;
}

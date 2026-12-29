import { useState } from "react";
import type { LoomxAccountStatus } from "../../../../shared/schema";
import { CopyButton } from "../../components/copy-button";
import { useT } from "../../i18n";
import { AccountAvatar, useAccountName } from "../account/account-profile";

export function AccountSettings({ account, busy, onSignOut }: {
  account: LoomxAccountStatus;
  busy: boolean;
  onSignOut: () => void;
}) {
  const t = useT();
  const name = useAccountName(account);
  const [error, setError] = useState("");

  return (
    <section className="settings-section" aria-labelledby="account-heading">
      <h4 id="account-heading">{t("Account")}</h4>
      <div className="section-card settings-group setting-account">
        <div className="setting-account-identity">
          <AccountAvatar url={account.avatarUrl} />
          <div className="setting-account-details">
            <div className="setting-account-name">{name}</div>
            {account.email && (
              <div className="setting-account-email">
                <span>{account.email}</span>
                <CopyButton text={account.email} label={t("Copy email address")} compact
                  onError={() => setError(t("Could not copy. Please try again."))} />
              </div>
            )}
          </div>
        </div>
        <button className="secondary setting-account-sign-out" disabled={busy} onClick={onSignOut}>
          {t("Sign out")}
        </button>
        {error && <div className="setting-account-error" role="alert">{error}</div>}
      </div>
    </section>
  );
}

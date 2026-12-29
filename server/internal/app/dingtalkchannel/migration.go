package dingtalkchannel

import (
	"context"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func activeDingTalkAccounts(st *state.State) []dingtalk.Account {
	accounts := make([]dingtalk.Account, 0, len(st.DingTalkAccounts))
	for _, a := range st.DingTalkAccounts {
		if st.DingTalkAvailable(&a) {
			accounts = append(accounts, a)
		}
	}
	return accounts
}

func (s *Service) MigrationCredential(robot state.MigrationDingTalk) (string, error) {
	st, _ := s.store.ReadOnly()
	account := Account(&st, robot.Account)
	if !st.DingTalkAvailable(account) || account.ClientID != robot.ClientID {
		return "", state.ErrMigrationDingTalkCredentials
	}
	secret, err := s.secret(*account)
	if err != nil || secret == "" {
		return "", state.ErrMigrationDingTalkCredentials
	}
	return secret, nil
}

func (s *Service) StageMigrationCredential(ctx context.Context, a dingtalk.Account, migration, secret string) error {
	if err := s.client.VerifyCredentials(ctx, dingtalk.Credentials{ClientID: a.ClientID, Secret: secret}); err != nil {
		return state.ErrMigrationDingTalkCredentials
	}
	a.CredentialVersion = migration
	if err := s.secrets.Set(dingTalkCredentialKey(a), secret); err != nil {
		return state.ErrMigrationDingTalkCredentials
	}
	return nil
}

func (s *Service) HasMigrationCredential(account, migration string) bool {
	secret, err := s.secret(dingtalk.Account{ID: account, CredentialVersion: migration})
	return err == nil && secret != ""
}

func (s *Service) DropMigrationCredential(account, migration string) error {
	return s.secrets.Delete(dingTalkCredentialKey(dingtalk.Account{ID: account, CredentialVersion: migration}))
}

func (s *Service) StopMigratedRobot(ctx context.Context, m state.Migration) error {
	st, _ := s.store.ReadOnly()
	owner := st.Sync.MigrationOwners[m.Source.Bot]
	account := Account(&st, m.DingTalk.Account)
	if st.Sync.DataEpoch != m.SourceEpoch || owner.Phase != "retired" || owner.MigrationID != m.ID ||
		owner.Proof != m.Decision || st.DingTalkAvailable(account) {
		return state.ErrMigrationLocked
	}
	if err := s.listeners.StopAndWait(ctx, m.DingTalk.Account); err != nil {
		return err
	}
	if account != nil && s.secrets.Delete(dingTalkCredentialKey(*account)) != nil {
		return state.ErrMigrationDingTalkCredentials
	}
	return nil
}

func (s *Service) MigratedRobotStatus(m state.Migration, account string) string {
	st, _ := s.store.ReadOnly()
	o := st.Sync.MigrationOwners[m.Target.Bot]
	a := Account(&st, account)
	if st.Sync.DataEpoch != m.TargetEpoch || o.Phase != "active" || o.MigrationID != m.ID || o.Proof != m.Decision ||
		!st.DingTalkAvailable(a) || a.ClientID != m.DingTalk.ClientID {
		return ""
	}
	return s.listeners.ConnectionStatus(a.ID, a.CredentialVersion)
}

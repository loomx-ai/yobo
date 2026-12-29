package state

import (
	"errors"
	"slices"

	"yobo/server/internal/dingtalk"
)

var (
	ErrMigrationDingTalkShared       = errors.New("migration_dingtalk_shared")
	ErrMigrationDingTalkCredentials  = errors.New("migration_dingtalk_credentials")
	ErrMigrationDingTalkConflict     = errors.New("migration_dingtalk_conflict")
	ErrMigrationDingTalkConfirmation = errors.New("migration_dingtalk_confirmation")
)

// MigrationDingTalk selects the one enabled robot dedicated to this Bot.
func (st *State) MigrationDingTalk(bot string) (MigrationDingTalk, error) {
	var robot MigrationDingTalk
	for _, a := range st.DingTalkAccounts {
		if !st.DingTalkAvailable(&a) {
			continue
		}
		bound := a.DefaultBot == bot || slices.ContainsFunc(a.Rules, func(r dingtalk.Rule) bool { return !r.Disabled && r.Bot == bot })
		owner, ownerAccount := st.dingTalkOwner(a.ClientID)
		if ownerAccount != "" && (owner.Address.Bot == bot) != bound {
			return MigrationDingTalk{}, ErrMigrationDingTalkShared
		}
		if !bound {
			continue
		}
		if robot.Account != "" || a.DefaultBot != "" && a.DefaultBot != bot ||
			slices.ContainsFunc(a.Rules, func(r dingtalk.Rule) bool { return !r.Disabled && r.Bot != bot }) ||
			st.assistantUsesDingTalk(a.ID) {
			return MigrationDingTalk{}, ErrMigrationDingTalkShared
		}
		for _, r := range st.Routines {
			if !r.Deleted && r.BotID != bot && slices.Contains(a.NotifyRoutines, r.ID) {
				return MigrationDingTalk{}, ErrMigrationDingTalkShared
			}
		}
		if a.ID == "" || a.ClientID == "" || a.CredentialVersion == "" {
			return MigrationDingTalk{}, ErrMigrationDingTalkCredentials
		}
		robot = MigrationDingTalk{Account: a.ID, ClientID: a.ClientID}
	}
	return robot, nil
}

func (st *State) assistantUsesDingTalk(account string) bool {
	target, observation := st.Assistant.DingTalkTarget, st.Assistant.DingTalkObservation
	return target != nil && target.AccountID == account || observation != nil && observation.AccountID == account
}

func (st *State) migrationDingTalkScope(account string) []any {
	for i := range st.DingTalkAccounts {
		if a := &st.DingTalkAccounts[i]; a.ID == account {
			return []any{a, st.assistantUsesDingTalk(account)}
		}
	}
	return nil
}

func (st *State) DingTalkMigrationFrozen(account string) bool {
	for _, owner := range st.Sync.MigrationOwners {
		if owner.Phase == "frozen" && st.Sync.Migrations[owner.MigrationID].DingTalk.Account == account {
			return true
		}
	}
	return false
}

func (st *State) dingTalkOwner(client string) (MigrationOwner, string) {
	var latest MigrationOwner
	var account string
	for _, owner := range st.Sync.MigrationOwners {
		for _, robot := range owner.DingTalk {
			if robot.ClientID == client && (account == "" || owner.Version > latest.Version) {
				latest, account = owner, robot.Account
			}
		}
	}
	return latest, account
}

func (st *State) DingTalkOwned(a *dingtalk.Account) bool {
	if a == nil {
		return false
	}
	owner, account := st.dingTalkOwner(a.ClientID)
	return account == "" || account == a.ID && owner.Address.Environment == st.Sync.EnvironmentID &&
		(owner.Phase == "active" || owner.Phase == "frozen")
}

func (st *State) DingTalkAvailable(a *dingtalk.Account) bool {
	return a != nil && !a.Disabled && st.DingTalkOwned(a)
}

func (st *State) DingTalkNeedsOwnershipReview(a dingtalk.Account) bool {
	owner, account := st.dingTalkOwner(a.ClientID)
	return account == a.ID && owner.Phase == "recovery" && owner.Address.Environment == st.Sync.EnvironmentID
}

func (st *State) DingTalkRegistrationAllowed(a dingtalk.Account) bool {
	if !st.DingTalkOwned(&a) {
		return false
	}
	for _, m := range st.Sync.Migrations {
		if m.Target.Environment == st.Sync.EnvironmentID && m.TargetEpoch == st.Sync.DataEpoch &&
			(m.Phase == "receiving" || m.Phase == "prepared") && m.DingTalk.ClientID == a.ClientID {
			return false
		}
	}
	return true
}

func (st *State) DingTalkRegistrationID(client string) string {
	owner, account := st.dingTalkOwner(client)
	if owner.Phase == "active" && owner.Address.Environment == st.Sync.EnvironmentID {
		return account
	}
	return ""
}

func (st *State) DingTalkAwaitingOnline(a *dingtalk.Account) bool {
	if a == nil {
		return false
	}
	owner, account := st.dingTalkOwner(a.ClientID)
	return account == a.ID && st.migratedDingTalkAwaitingOnline(owner)
}

func (st *State) migratedDingTalkAwaitingOnline(owner MigrationOwner) bool {
	m := st.Sync.Migrations[owner.MigrationID]
	return m.Target.Environment == st.Sync.EnvironmentID && m.Phase == "published" && m.DingTalk.Account != "" && m.Online == ""
}

func (st *State) CheckMigrationDingTalkTarget(m Migration) error {
	robot := m.DingTalk
	if robot.Account == "" {
		return nil
	}
	owner, historical := st.dingTalkOwner(robot.ClientID)
	if historical != "" && (owner.Phase != "retired" || owner.Identity != m.Identity || owner.Version >= m.Version) {
		return ErrMigrationDingTalkConflict
	}
	for _, a := range st.DingTalkAccounts {
		if a.ClientID == robot.ClientID && (historical == "" || st.DingTalkAvailable(&a)) {
			return ErrMigrationDingTalkConflict
		}
	}
	for _, prior := range st.Sync.Migrations {
		if prior.ID != m.ID && prior.Target.Environment == st.Sync.EnvironmentID && prior.TargetEpoch == st.Sync.DataEpoch &&
			(prior.Phase == "receiving" || prior.Phase == "prepared") && prior.DingTalk.ClientID == robot.ClientID {
			return ErrMigrationDingTalkConflict
		}
	}
	return nil
}

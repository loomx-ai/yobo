package migration

import "yobo/server/internal/state"

// Publish applies a decision verified by the host. Materializing history,
// enabling the owner and recording the receipt are one state transition.
func (r Receiver) Publish(st *state.State, bundle Bundle) error {
	prior, err := r.Inspect(st, "publish")
	if err != nil || prior.Phase == "published" {
		return err
	}
	m := r.Request
	if err := checkSuccessor(st, m); err != nil {
		return err
	}
	if err := bundle.Validate(st, m); err != nil {
		return err
	}
	bundle.publish(st, m.BotGroup)
	if m.Runtime != nil && m.Runtime.SetDefault && !bundle.Bot.ModelNeedsSelection {
		if st.AgentDefaultModels == nil {
			st.AgentDefaultModels = map[string]string{}
		}
		st.AgentDefaultModels[m.Runtime.Engine] = m.Runtime.Model
	}
	owner := state.MigrationOwner{Identity: m.Identity, Version: m.Version, Address: m.Target,
		Phase: "active", MigrationID: m.ID, Proof: m.Decision}
	if a := bundle.DingTalk; a != nil {
		account := *a
		account.CredentialVersion = m.ID
		st.DingTalkAccounts = append(st.DingTalkAccounts, account)
		owner.DingTalk = []state.MigrationDingTalk{{Account: a.ID, ClientID: a.ClientID}}
	}
	st.SetMigrationOwner(m.Target.Bot, owner)
	m.Phase, m.Error = "published", ""
	st.SaveMigration(m)
	return nil
}

package connectors

import "errors"

func (st *LocalState) SaveBotGrant(botID, connID string, connectionRevision int, p ConnectionGrantInput, newID func() string) ([]string, error) {
	current := st.Connection(connID)
	if current == nil || current.Status != "active" || current.Revision != connectionRevision {
		return nil, errors.New("Account changed; refresh first")
	}
	var existing *ConnectionGrant
	for i := range st.ConnectionGrants {
		g := &st.ConnectionGrants[i]
		if g.BotID == botID && g.ConnectionID == connID && g.WorkItemID == "" {
			existing = g
			break
		}
	}
	if existing == nil && p.ExpectedRevision != 0 || existing != nil && existing.Revision != p.ExpectedRevision {
		return nil, errors.New("Permission changed; refresh first")
	}
	for i := range st.ConnectionGrants {
		g := &st.ConnectionGrants[i]
		if g.BotID == botID && g.ConnectionID == connID && g.WorkItemID != "" {
			g.Actions = []string{}
			g.Revision++
		}
	}
	expired := st.ExpireIntents(func(in ConnectorIntent) bool { return in.BotID == botID && in.ConnectionID == connID })
	if existing != nil {
		existing.Actions, existing.Resources, existing.Recipients = p.Actions, p.Resources, p.Recipients
		existing.Revision++
		return expired, nil
	}
	st.ConnectionGrants = append(st.ConnectionGrants, ConnectionGrant{ID: newID(), BotID: botID, ConnectionID: connID, Actions: p.Actions, Resources: p.Resources, Recipients: p.Recipients, Revision: 1})
	return expired, nil
}

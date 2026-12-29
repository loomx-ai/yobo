package connectors

import "slices"

// KeepOwner filters a detached snapshot for the signed-in account.
func (st *LocalState) KeepOwner(userID string) {
	st.ConnectorLinks = slices.DeleteFunc(st.ConnectorLinks, func(l ConnectorLink) bool { return l.OwnerID != userID })
	allowed := map[string]bool{}
	connections := []Connection{}
	for _, c := range st.Connections {
		if c.OwnerID == "" || c.OwnerID == userID {
			allowed[c.ID] = true
			connections = append(connections, c)
		}
	}
	st.Connections = connections
	receipts := []ConnectorReceipt{}
	for _, r := range st.ConnectorReceipts {
		if allowed[r.ConnectionID] {
			receipts = append(receipts, r)
		}
	}
	st.ConnectorReceipts = receipts
	intents := []ConnectorIntent{}
	for _, in := range st.ConnectorIntents {
		if allowed[in.ConnectionID] {
			intents = append(intents, in)
		}
	}
	st.ConnectorIntents = intents
	grants := []ConnectionGrant{}
	for _, g := range st.ConnectionGrants {
		if allowed[g.ConnectionID] {
			grants = append(grants, g)
		}
	}
	st.ConnectionGrants = grants
}

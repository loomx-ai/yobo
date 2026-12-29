package state

import (
	"encoding/json"

	"yobo/server/internal/connectors"
	"yobo/server/internal/routines"
	"yobo/server/internal/work"
)

type EventObject struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Version int    `json:"version"`
}

func changedObjects[T any](before, after []T, kind string, identity func(T) (string, int)) []EventObject {
	prior := map[string]string{}
	for _, v := range before {
		id, _ := identity(v)
		raw, _ := json.Marshal(v)
		prior[id] = string(raw)
	}
	result := []EventObject{}
	for _, v := range after {
		id, version := identity(v)
		raw, _ := json.Marshal(v)
		if prior[id] != string(raw) {
			result = append(result, EventObject{kind, id, version})
		}
	}
	return result
}
func eventObjects(before, after State) []EventObject {
	result := changedObjects(before.Routines, after.Routines, "routine", func(v routines.Routine) (string, int) { return v.ID, v.StateVersion })
	result = append(result, changedObjects(before.Connections, after.Connections, "connection", func(v connectors.Connection) (string, int) { return v.ID, v.Revision })...)
	result = append(result, changedObjects(before.ConnectionGrants, after.ConnectionGrants, "grant", func(v connectors.ConnectionGrant) (string, int) { return v.ID, v.Revision })...)
	result = append(result, changedObjects(before.ConnectorIntents, after.ConnectorIntents, "connector_action", func(v connectors.ConnectorIntent) (string, int) { return v.ID, 1 })...)
	result = append(result, changedObjects(before.WorkItems, after.WorkItems, "work", func(v work.WorkItem) (string, int) { return v.ID, v.ResultVersion })...)
	result = append(result, changedObjects(before.Deliveries, after.Deliveries, "delivery", func(v work.Delivery) (string, int) { return v.ID, v.ResultVersion })...)
	for i := len(before.Occurrences); i < len(after.Occurrences); i++ {
		o := after.Occurrences[i]
		result = append(result, EventObject{"occurrence", o.ID, o.Revision})
	}
	return result
}

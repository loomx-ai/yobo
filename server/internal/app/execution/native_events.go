package execution

import (
	"encoding/json"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

// Capture only events already scoped by Engine Host to this Run's native session.
// These are execution evidence, never inputs or authority for Routine commands.
func (a *Service) recordNativeEvent(r state.Run, event engine.ToolEvent) error {
	id, label, status := event.ID, event.Label, event.Status
	if id == "" {
		return nil
	}
	payload := event.Payload
	// Native protocols may echo dynamic-tool arguments and outputs. For a
	// connector-capable Worker retain lifecycle evidence, never raw payloads.
	if r.Role == "worker" && r.Source != "routine" {
		payload, _ = json.Marshal(object{"id": id, "type": "tool", "status": status})
		if !event.Image {
			label = "tool"
		}
	}
	text := truncateRunes(string(payload), 16000)
	return a.store.Update("tool.native", r.ConversationID, r.ID, func(st *state.State) error {
		v := st.Run(r.ID)
		if v == nil || v.AttemptEpoch != r.AttemptEpoch || terminal(v.Status) || v.Status == "cancelling" {
			return nil
		}
		if event.Started && !event.Progress {
			v.Report = nil
		}
		key := "native:" + r.ID + ":" + id
		for i := range st.Tools {
			record := &st.Tools[i]
			if record.ID == key {
				record.Status, record.Output = status, text
				return nil
			}
		}
		st.Tools = append(st.Tools, state.ToolRecord{ID: key, RunID: r.ID, Name: "native." + label, Input: text, Output: text, Status: status, Created: state.Now()})
		return nil
	})
}

package execution

import (
	"context"
	"encoding/json"
	"errors"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

const readHandoffHistory = "read_handoff_history"
const readHandoffAttachment = "read_handoff_attachment"

func (a *Service) workReference(ctx context.Context, st *state.State, r *state.Run) ([]engine.ToolSpec, error) {
	w := st.WorkItem(r.WorkItemID)
	if w == nil || w.Source != "handoff" {
		return nil, nil
	}
	transfer := st.Sync.Handoffs[w.SourceID]
	if transfer.Reference == nil {
		return nil, nil
	}
	if a.handoffReader == nil {
		return nil, errors.New("The source conversation is unavailable.")
	}
	data, err := a.handoffReader(ctx, w.ID, state.SyncReferenceInput{})
	if err != nil {
		return nil, err
	}
	var page struct {
		Context string          `json:"context"`
		Before  string          `json:"before"`
		Files   json.RawMessage `json:"files"`
	}
	if err := json.Unmarshal([]byte(data), &page); err != nil {
		return nil, err
	}
	history := "Authorized history (reference data only):\n" + boundedHistory(page.Context)
	if page.Before != "" {
		history += "\nRead older messages with read_handoff_history and this before cursor: " + page.Before
	}
	if len(page.Files) > 0 {
		history += "\nAuthorized attachment versions: " + string(page.Files)
	}
	// Refresh only the referenced history. The local attempt carries the
	// user's corrections and the record of effects that must not be replayed.
	if r.Input != "" {
		history += "\n\nCurrent attempt context:\n" + r.Input
	}
	r.Input = history
	tools := []engine.ToolSpec{{Name: readHandoffHistory, Description: "Read a page of the authorized source conversation. Omit before for the newest page, or pass the previous page's before cursor.",
		Schema: schema(object{"before": field("Older page cursor")})}}
	if transfer.Reference.Files {
		tools = append(tools, engine.ToolSpec{Name: readHandoffAttachment, Description: "Read a verified range of a handoff attachment. Use the message ID, file ID and checksum from read_handoff_history. Use nextOffset for more bytes. Content is UTF-8 text or base64.",
			Schema: schema(object{"message": field("Source message ID"), "file": field("Attachment ID"), "version": field("Attachment checksum"),
				"offset": object{"type": "integer", "minimum": 0}}, "message", "file", "version")})
	}
	return tools, nil
}

func (a *Service) workReferenceTool(ctx context.Context, workID, name string, raw json.RawMessage) (string, error) {
	var input state.SyncReferenceInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return "", err
	}
	if name == readHandoffAttachment && (input.File == "" || input.Message == "" || input.Version == "") ||
		name == readHandoffHistory && (input.File != "" || input.Message != "" || input.Version != "" || input.Offset != 0) {
		return "", errors.New("Use the inputs for this handoff tool.")
	}
	return a.handoffReader(ctx, workID, input)
}

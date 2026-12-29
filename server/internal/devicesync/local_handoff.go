package devicesync

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

const localHandoffOwner = "local-owner"

func localHandoffConversation(st *state.State, id string) *chat.Conversation {
	c := st.Conversation(id)
	if c == nil || c.Source != "" || st.Bot(c.BotID) == nil {
		return nil
	}
	if main := st.MainConversation(c.BotID); main == nil || main.ID != id {
		return nil
	}
	return c
}

func (h *Host) localHandoffs(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID                   string             `json:"id"`
		Reference            bool               `json:"reference"`
		Started              *state.SyncReceipt `json:"started,omitempty"`
		RemoteWorkspaceLabel *string            `json:"remoteWorkspaceLabel,omitempty"`
		RecoveryReviewID     string             `json:"recoveryReviewId,omitempty"`
	}
	result := struct {
		Items             []item `json:"items"`
		DataEpoch         string `json:"dataEpoch"`
		WorkspaceRef      string `json:"workspaceRef"`
		WorkspaceLabel    string `json:"workspaceLabel"`
		ExecutionRevision uint64 `json:"executionRevision"`
	}{Items: []item{}}
	err := h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		c := localHandoffConversation(st, r.PathValue("conversation"))
		if c == nil {
			return state.ErrSyncForbidden
		}
		result.DataEpoch = st.Sync.DataEpoch
		if st.EnvironmentHold == "" {
			result.WorkspaceRef, result.WorkspaceLabel = workspaceTarget(st, c)
			result.ExecutionRevision = st.Sync.Revision(c.ID)
		}
		for _, record := range st.Sync.Handoffs {
			if record.BotID == c.BotID {
				entry := item{ID: record.ID, Reference: record.Reference != nil, Started: record.Started, RecoveryReviewID: record.RecoveryReviewID}
				if record.RemoteWorkspace != nil && record.RemoteWorkspace.Epoch == st.Sync.DataEpoch && record.Started == nil {
					_, label := workspacePathTarget(st, record.RemoteWorkspace.Path)
					entry.RemoteWorkspaceLabel = &label
				}
				result.Items = append(result.Items, entry)
			}
		}
		slices.SortFunc(result.Items, func(a, b item) int { return strings.Compare(a.ID, b.ID) })
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func localHandoffRecord(st *state.State, conversation, id string) (state.SyncHandoff, error) {
	c := localHandoffConversation(st, conversation)
	record := st.Sync.Handoffs[id]
	if c == nil || record.ID == "" || record.BotID != c.BotID {
		return state.SyncHandoff{}, state.ErrSyncForbidden
	}
	return record, nil
}

func (h *Host) localReadHandoff(w http.ResponseWriter, r *http.Request) {
	conversation, id := r.PathValue("conversation"), r.PathValue("id")
	var files []referenceFile
	read := func() (record state.SyncHandoff, err error) {
		err = h.store.ReadSync(func(reader state.SyncReader) error {
			record, err = localHandoffRecord(reader.State, conversation, id)
			if err == nil && record.Reference == nil {
				files = copiedHandoffFiles(reader.State, reader.State.Conversation(conversation), record)
			}
			return err
		})
		return
	}
	record, err := read()
	if err != nil {
		commandError(w, err)
		return
	}
	if record.Reference == nil {
		writeJSON(w, 200, referencePage{Context: record.Context, Files: files})
		return
	}
	h.serveHandoff(w, r, record, read, func(record state.SyncHandoff) bool {
		current, err := read()
		return err == nil && current.Reference != nil && *current.Reference == *record.Reference
	})
}

func (h *Host) localHandoffWorkspace(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Path string `json:"path"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || input.Path == "" || len(input.Path) > 4096 {
		writeError(w, 400, "invalid_request")
		return
	}
	var result struct {
		Ref      string `json:"workspaceRef"`
		Label    string `json:"workspaceLabel"`
		Epoch    string `json:"dataEpoch"`
		Revision uint64 `json:"executionRevision"`
	}
	err = h.store.ReadSync(func(reader state.SyncReader) error {
		st := reader.State
		conversation := r.PathValue("conversation")
		record, err := localHandoffRecord(st, conversation, r.PathValue("id"))
		if err != nil {
			return err
		}
		if st.EnvironmentHold != "" {
			return state.ErrSyncContext
		}
		if record.Started != nil {
			return &state.HandoffAlreadyStarted{Receipt: *record.Started}
		}
		result.Ref, result.Label = workspacePathTarget(st, input.Path)
		if result.Ref == "" {
			return state.ErrSyncContext
		}
		result.Epoch, result.Revision = st.Sync.DataEpoch, st.Sync.Revision(conversation)
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *Host) localStartHandoff(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID                 string `json:"commandId"`
		Epoch              string `json:"expectedDataEpoch"`
		WorkspaceRef       string `json:"workspaceRef"`
		Workdir            string `json:"workdir,omitempty"`
		ExecutionRevision  uint64 `json:"executionRevision"`
		Text               string `json:"text"`
		ReviewedRecoveryID string `json:"reviewedRecoveryId,omitempty"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || input.ID == "" || len(input.ID) > 100 || !safeToken(input.ID) ||
		input.Epoch == "" || input.WorkspaceRef == "" || len(input.Workdir) > 4096 || strings.TrimSpace(input.Text) == "" || len(input.Text) > 64000 {
		writeError(w, 400, "invalid_request")
		return
	}
	conversation, id := r.PathValue("conversation"), r.PathValue("id")
	key := digest([]byte("local-handoff\n" + input.Epoch + "\n" + input.ID))
	canonical, _ := json.Marshal(input)
	checksum := digest(append([]byte(conversation+"\n"+id+"\n"), canonical...))
	var record state.SyncHandoff
	guard := state.SyncTransaction{
		Before: func(st *state.State) (bool, error) {
			var err error
			record, err = localHandoffRecord(st, conversation, id)
			if err != nil {
				return false, err
			}
			if input.Epoch != st.Sync.DataEpoch {
				return false, state.ErrSyncEpoch
			}
			if prior, exists := st.Sync.Receipts[key]; exists {
				if prior.Digest != checksum {
					return false, state.ErrSyncConflict
				}
				return false, nil
			}
			if st.EnvironmentHold != "" {
				return false, state.ErrSyncContext
			}
			if record.Started != nil {
				return false, &state.HandoffAlreadyStarted{Receipt: *record.Started}
			}
			if err := record.CheckRecoveryReview(input.ReviewedRecoveryID); err != nil {
				return false, err
			}
			ref, _ := workspaceTarget(st, st.Conversation(conversation))
			if input.Workdir != "" {
				ref, _ = workspacePathTarget(st, input.Workdir)
			}
			if !equalSecret(ref, input.WorkspaceRef) || input.ExecutionRevision != st.Sync.Revision(conversation) {
				return false, state.ErrSyncContext
			}
			return true, nil
		},
		After: func(st *state.State, receipt state.SyncReceipt) error {
			receipt.CommandID, receipt.Digest = input.ID, checksum
			if st.Sync.Receipts == nil {
				st.Sync.Receipts = map[string]state.SyncReceipt{}
			}
			st.Sync.Receipts[key] = receipt
			return nil
		},
	}
	var proceed bool
	err = h.store.ReadSync(func(reader state.SyncReader) error {
		var err error
		proceed, err = guard.Before(reader.State)
		return err
	})
	if err == nil && proceed && record.Reference != nil {
		_, err = h.fetchReferencePage(r.Context(), *record.Reference, "")
	}
	if err == nil && proceed {
		_, err = h.exec.SendSyncedMessage(conversation, chat.SendMessageInput{RequestID: key, Text: input.Text, Workdir: input.Workdir}, guard, id, "", localHandoffOwner)
	}
	if err != nil {
		commandError(w, err)
		return
	}
	var receipt state.SyncReceipt
	err = h.store.ReadSync(func(reader state.SyncReader) error {
		if input.Epoch != reader.State.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		if _, err := localHandoffRecord(reader.State, conversation, id); err != nil {
			return err
		}
		receipt = reader.State.Sync.Receipts[key]
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	receipt.Digest = ""
	writeJSON(w, 200, receipt)
}

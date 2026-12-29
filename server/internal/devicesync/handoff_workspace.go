package devicesync

import (
	"net/http"

	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func currentHandoffWorkspace(st *state.State, record state.SyncHandoff) (ref, label, path string) {
	approved := record.RemoteWorkspace
	if approved == nil || approved.Epoch != st.Sync.DataEpoch {
		return "", "", ""
	}
	identity, label := workspacePathTarget(st, approved.Path)
	if identity == "" || !equalSecret(approved.Identity, identity) {
		return "", "", ""
	}
	return approved.Ref, label, approved.Path
}

func (h *Host) handoffWorkspaces(w http.ResponseWriter, r *http.Request, p principal, _ []byte) {
	type option struct {
		Ref     string `json:"workspaceRef"`
		Label   string `json:"workspaceLabel"`
		Default bool   `json:"default,omitempty"`
	}
	result := struct {
		Options  []option `json:"options"`
		Revision uint64   `json:"executionRevision"`
	}{Options: []option{}}
	err := h.store.ReadSync(func(s state.SyncReader) error {
		st := s.State
		d, ok := p.current(st)
		if !ok {
			return state.ErrSyncForbidden
		}
		record, err := readableHandoff(st, d, r.PathValue("id"))
		if err != nil || !allowedBot(st, d, record.BotID, state.SyncSend) {
			return state.ErrSyncForbidden
		}
		c := st.MainConversation(record.BotID)
		if c == nil || st.EnvironmentHold != "" || record.Started != nil {
			return state.ErrSyncContext
		}
		result.Revision = st.Sync.Revision(c.ID)
		if ref, label := workspaceTarget(st, c); ref != "" {
			result.Options = append(result.Options, option{ref, label, true})
		}
		if ref, label, _ := currentHandoffWorkspace(st, record); ref != "" {
			result.Options = append(result.Options, option{ref, label, false})
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (h *Host) setRemoteHandoffWorkspace(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Epoch string `json:"expectedDataEpoch"`
		Path  string `json:"path"`
		Ref   string `json:"workspaceRef,omitempty"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || input.Epoch == "" || len(input.Path) > 4096 ||
		(input.Path != "") != (input.Ref != "") {
		writeError(w, 400, "invalid_request")
		return
	}
	conversation, id := r.PathValue("conversation"), r.PathValue("id")
	err = h.store.Update("sync.handoff_workspace", conversation, "", func(st *state.State) error {
		record, err := localHandoffRecord(st, conversation, id)
		if err != nil {
			return err
		}
		if input.Epoch != st.Sync.DataEpoch {
			return state.ErrSyncEpoch
		}
		if record.Started != nil || st.EnvironmentHold != "" {
			return state.ErrSyncContext
		}
		if input.Path == "" {
			record.RemoteWorkspace = nil
		} else {
			path, err := workspace.Directory(input.Path)
			if err != nil {
				return state.ErrSyncContext
			}
			identity, _ := workspacePathTarget(st, path)
			if !equalSecret(identity, input.Ref) {
				return state.ErrSyncContext
			}
			if prior := record.RemoteWorkspace; prior == nil || prior.Identity != identity || prior.Epoch != st.Sync.DataEpoch {
				record.RemoteWorkspace = &state.SyncHandoffWorkspace{Path: path, Identity: identity, Epoch: st.Sync.DataEpoch, Ref: state.ID()}
			}
		}
		st.Sync.Handoffs[id] = record
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"updated": true})
}

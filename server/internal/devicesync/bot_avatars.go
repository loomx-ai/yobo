package devicesync

import (
	"net/http"
	"slices"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func (h *Host) botAvatars(w http.ResponseWriter, r *http.Request, p principal, raw []byte) {
	id := r.URL.Query().Get("botId")
	checkAccess := func() error {
		return h.store.ReadSync(func(s state.SyncReader) error {
			d, ok := p.current(s.State)
			if !ok {
				return state.ErrSyncForbidden
			}
			if id == "" {
				if d.PeerGroup == "" || !d.Has("", state.SyncCreate) {
					return state.ErrSyncForbidden
				}
			} else if s.State.Bot(id) == nil || !allowedBot(s.State, d, id, state.SyncConfigure) || s.State.MigrationLocked(id) {
				return state.ErrSyncForbidden
			}
			return nil
		})
	}
	if err := checkAccess(); err != nil {
		commandError(w, err)
		return
	}
	agents := h.groupAgents()
	if r.Method == http.MethodGet {
		writeJSON(w, 200, agents)
		return
	}
	var input engine.AvatarRequest
	if decode(raw, &input) != nil || !slices.Contains(agents, input.Engine) {
		writeError(w, 400, "invalid_request")
		return
	}
	if h.Bots == nil || h.Bots.Engines == nil {
		writeError(w, 503, "avatar_unavailable")
		return
	}
	result, err := h.Bots.Engines.GenerateAvatar(r.Context(), input)
	if accessErr := checkAccess(); accessErr != nil {
		commandError(w, accessErr)
		return
	}
	if err != nil {
		writeError(w, 503, "avatar_unavailable")
		return
	}
	writeJSON(w, 200, result)
}

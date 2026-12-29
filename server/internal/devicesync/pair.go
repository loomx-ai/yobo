package devicesync

import (
	"crypto/ed25519"
	"net/http"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/state"
)

type deviceGrant struct {
	Environment []string            `json:"environmentPermissions"`
	Bots        map[string][]string `json:"bots"`
}

func (h *Host) RegisterLocal(mux *http.ServeMux) {
	mux.HandleFunc("/v1/device-sync/migration-requests/{id}", h.localMigrationRequest)
	mux.HandleFunc("GET /v1/device-sync/conversations/{id}/migration-alias/{environment}/{original}/{message}", h.localMigrationAlias)
	mux.HandleFunc("GET /v1/device-sync/group", h.groupStatus)
	mux.HandleFunc("POST /v1/device-sync/group", h.setGroupEnabled)
	mux.HandleFunc("POST /v1/device-sync/group/pairing", h.startGroupWindow)
	mux.HandleFunc("POST /v1/device-sync/group/join", h.joinGroup)
	mux.HandleFunc("POST /v1/device-sync/group/decision", h.decideGroupPair)
	mux.HandleFunc("DELETE /v1/device-sync/group/members/{id}", h.removeGroupMember)
	mux.HandleFunc("POST /v1/device-sync/group/members/{id}/address", h.changeGroupAddress)
	mux.HandleFunc("GET /v1/device-sync", h.localStatus)
	mux.HandleFunc("GET /v1/device-sync/client/conversations/{conversation}/handoffs", h.localHandoffs)
	mux.HandleFunc("POST /v1/device-sync/client/conversations/{conversation}/handoffs/{id}/workspace", h.localHandoffWorkspace)
	mux.HandleFunc("PUT /v1/device-sync/client/conversations/{conversation}/handoffs/{id}/workspace", h.setRemoteHandoffWorkspace)
	mux.HandleFunc("GET /v1/device-sync/client/conversations/{conversation}/handoffs/{id}", h.localReadHandoff)
	mux.HandleFunc("POST /v1/device-sync/client/conversations/{conversation}/handoffs/{id}/start", h.localStartHandoff)
	mux.HandleFunc("/v1/device-sync/client/cache/{profile}/{id}/{entry...}", h.desktopCache)
	mux.HandleFunc("/v1/device-sync/client/environments/{id}/sync/v1/{path...}", h.desktopRequest)
	mux.HandleFunc("GET /v1/device-sync/lan", h.localLAN)
	mux.HandleFunc("POST /v1/device-sync/lan", h.localLAN)
	mux.HandleFunc("POST /v1/device-sync/handover", h.handover)
	mux.HandleFunc("POST /v1/device-sync/references", h.createReference)
	mux.HandleFunc("DELETE /v1/device-sync/references/{id}", h.revokeReference)
	mux.HandleFunc("POST /v1/device-sync/references/import", h.importReference)
	mux.HandleFunc("POST /v1/device-sync/sharing", h.setShare)
	mux.HandleFunc("POST /v1/device-sync/pairing", h.newPairing)
	mux.HandleFunc("POST /v1/device-sync/https-check", h.startHostCheck)
	mux.HandleFunc("POST /v1/device-sync/devices/{id}", h.grant)
	mux.HandleFunc("DELETE /v1/device-sync/devices/{id}", h.revoke)
}

func (h *Host) handover(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Cancel          bool `json:"cancel"`
		CheckBackground bool `json:"checkBackground"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &in) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	if err := h.exec.PrepareHostHandover(in.Cancel); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	if in.CheckBackground && !in.Cancel {
		writeJSON(w, 200, map[string]any{"ok": true, "backgroundPlan": h.backgroundPlan()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (h *Host) localStatus(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	checked := time.Now().Before(h.checkedUntil)
	lanURL := h.LANURL
	h.mu.Unlock()
	var value map[string]any
	_ = h.store.ReadSync(func(s state.SyncReader) error {
		v := s.State.Sync
		value = map[string]any{"enabled": v.Enabled, "name": v.Name, "environmentId": v.EnvironmentID, "publicKey": v.HostPublicKey,
			"dataEpoch": v.DataEpoch, "sharedBots": v.SharedBots, "devices": v.Devices, "references": v.References,
			"accountSharing": v.OwnerSubject != "", "recoveryId": v.RecoveryID, "hostCheckComplete": checked, "lanURL": lanURL,
			"diagnostics": h.metrics.snapshot(s.State)}
		return nil
	})
	writeJSON(w, 200, value)
}

func (h *Host) setShare(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Enabled bool     `json:"enabled"`
		Name    string   `json:"name"`
		Bots    []string `json:"bots"`
		Account bool     `json:"account,omitempty"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &request) != nil || len(request.Name) > 80 || strings.ContainsAny(request.Name, "\r\n") {
		writeError(w, 400, "invalid_request")
		return
	}
	if request.Enabled && request.Account {
		writeError(w, 503, "identity_unavailable")
		return
	}
	h.mu.Lock()
	err = h.store.Update("sync.sharing", "", "", func(st *state.State) error {
		for _, id := range request.Bots {
			if st.Bot(id) == nil {
				return state.ErrSyncForbidden
			}
		}
		s := &st.Sync
		reapproval := s.DeviceReapproval
		preserveReapproval := !s.Enabled && reapproval != nil &&
			reapproval.OwnerSubject == "" && reapproval.OwnerSession == ""
		s.CloseSharing()
		if !request.Enabled {
			return nil
		}
		key, err := h.hostKey(s.EnvironmentID, s.HostPublicKey == "")
		if err != nil {
			return err
		}
		s.HostPublicKey = encoding.EncodeToString(key.Public().(ed25519.PublicKey))
		s.Enabled, s.Name, s.SharedBots = true, strings.TrimSpace(request.Name), request.Bots
		if preserveReapproval {
			s.DeviceReapproval = reapproval
		}
		return nil
	})
	if err == nil {
		clear(h.pairing)
	}
	h.mu.Unlock()
	if err != nil {
		writeError(w, 400, "sharing_unavailable")
		return
	}
	h.localStatus(w, r)
}

func (h *Host) newPairing(w http.ResponseWriter, _ *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var s state.SyncState
	_ = h.store.ReadSync(func(r state.SyncReader) error { s = r.State.Sync; return nil })
	if !s.Enabled || h.checkedUntil.Before(time.Now()) {
		writeError(w, 409, "https_check_required")
		return
	}
	clear(h.pairing)
	secret := state.ID() + state.ID()
	expiry := time.Now().Add(5 * time.Minute)
	h.pairing[digest([]byte(secret+s.ShareEpoch+s.DataEpoch))] = expiry
	writeJSON(w, 200, map[string]any{"secret": secret, "expiresAt": expiry, "dataEpoch": s.DataEpoch})
}

func (h *Host) pair(w http.ResponseWriter, r *http.Request) {
	raw, err := body(w, r)
	var request struct {
		Secret            string `json:"secret,omitempty"`
		PublicKey         string `json:"publicKey"`
		Name              string `json:"name"`
		ExpectedDataEpoch string `json:"expectedDataEpoch"`
	}
	if err != nil || decode(raw, &request) != nil || len(request.Name) > 80 || strings.TrimSpace(request.Name) == "" {
		writeError(w, 400, "invalid_request")
		return
	}
	if r.Header.Get("Authorization") != "" {
		writeError(w, 403, "access_revoked")
		return
	}
	origin := r.Header.Get("Origin")
	key, err := encoding.DecodeString(request.PublicKey)
	id := digest(key)
	if !validOrigin(origin) || err != nil || len(key) != ed25519.PublicKeySize || id != r.Header.Get("X-Yobo-Device") {
		writeError(w, 400, "invalid_device")
		return
	}
	device := state.SyncDevice{ID: id, PublicKey: request.PublicKey, Name: request.Name, Origin: origin, Pending: true}
	var environment string
	if err := h.store.ReadSync(func(s state.SyncReader) error {
		environment = s.State.Sync.EnvironmentID
		return nil
	}); err != nil {
		commandError(w, err)
		return
	}
	if !h.verifyProof(r, raw, device, environment) {
		writeError(w, 403, "access_revoked")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var consumed string
	err = h.store.Update("sync.device.requested", "", "", func(st *state.State) error {
		s := &st.Sync
		if !s.Enabled || s.EnvironmentID != environment {
			return state.ErrSyncForbidden
		}
		consumed = digest([]byte(request.Secret + s.ShareEpoch + s.DataEpoch))
		if len(request.Secret) != 64 || time.Now().After(h.pairing[consumed]) {
			return state.ErrSyncForbidden
		}
		if request.ExpectedDataEpoch != s.DataEpoch {
			return state.ErrSyncEpoch
		}
		if prior, ok := s.Devices[id]; ok {
			if prior.Subject != device.Subject || prior.Origin != device.Origin {
				return state.ErrSyncForbidden
			}
			if prior.Session == device.Session {
				return nil
			}
			s.AuthorizationVersion++
		}
		if len(s.Devices) >= 60 {
			return state.ErrSyncForbidden
		}
		device.ShareEpoch = s.ShareEpoch
		if s.Devices == nil {
			s.Devices = map[string]state.SyncDevice{}
		}
		s.Devices[id] = device
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	delete(h.pairing, consumed)
	writeJSON(w, 202, map[string]any{"deviceId": id})
}

func validateGrant(st *state.State, grant deviceGrant) error {
	for _, scope := range grant.Environment {
		if scope != state.SyncCreate && scope != state.SyncManageDevices {
			return state.ErrSyncForbidden
		}
	}
	for bot, scopes := range grant.Bots {
		if st.Bot(bot) == nil || !slices.Contains(st.Sync.SharedBots, bot) || len(scopes) > 0 && !slices.Contains(scopes, state.SyncView) {
			return state.ErrSyncForbidden
		}
		for _, scope := range scopes {
			switch scope {
			case state.SyncView, state.SyncSend, state.SyncApprove, state.SyncConfigure, state.SyncManageBot, state.SyncFiles:
			default:
				return state.ErrSyncForbidden
			}
		}
	}
	return nil
}

type managedDevice struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Pending     bool                `json:"pending"`
	Environment *[]string           `json:"environmentPermissions,omitempty"`
	Bots        map[string][]string `json:"bots"`
}

func (h *Host) remoteDevices(w http.ResponseWriter, _ *http.Request, p principal, _ []byte) {
	var version uint64
	devices := []managedDevice{}
	err := h.store.ReadSync(func(r state.SyncReader) error {
		d, ok := p.current(r.State)
		if !ok || !d.Has("", state.SyncManageDevices) {
			return state.ErrSyncForbidden
		}
		version = r.State.Sync.AuthorizationVersion
		for _, other := range r.State.Sync.Devices {
			if other.ID == d.ID || other.ShareEpoch != d.ShareEpoch {
				continue
			}
			entry := managedDevice{ID: other.ID, Name: other.Name, Pending: other.Pending, Bots: map[string][]string{}}
			if holdsDelegatedScopes(d, "", other.Environment) {
				scopes := append([]string{}, other.Environment...)
				entry.Environment = &scopes
			}
			for bot := range d.Bots {
				if allowedBot(r.State, d, bot, state.SyncView) && holdsDelegatedScopes(d, bot, other.Bots[bot]) {
					entry.Bots[bot] = append([]string{}, other.Bots[bot]...)
				}
			}
			devices = append(devices, entry)
		}
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"authorizationVersion": version, "devices": devices})
}

func holdsDelegatedScopes(device state.SyncDevice, bot string, scopes []string) bool {
	return !slices.ContainsFunc(scopes, func(scope string) bool { return !device.Has(bot, scope) })
}

func applyDelegatedGrant(st *state.State, grant deviceGrant, source, target state.SyncDevice) error {
	if err := validateGrant(st, grant); err != nil {
		return err
	}
	if target.Bots == nil {
		target.Bots = map[string][]string{}
	}
	for id, scopes := range grant.Bots {
		if !source.Has(id, state.SyncView) || !holdsDelegatedScopes(source, id, scopes) ||
			!holdsDelegatedScopes(source, id, target.Bots[id]) {
			return state.ErrSyncForbidden
		}
		if len(scopes) == 0 {
			delete(target.Bots, id)
		} else {
			target.Bots[id] = scopes
		}
	}
	if grant.Environment != nil {
		if !holdsDelegatedScopes(source, "", grant.Environment) || !holdsDelegatedScopes(source, "", target.Environment) {
			return state.ErrSyncForbidden
		}
		target.Environment = grant.Environment
	}
	target.Pending = false
	target.ApprovedAt = state.Now()
	st.Sync.SetDeviceGrant(target)
	return nil
}

func (h *Host) grant(w http.ResponseWriter, r *http.Request) {
	var grant deviceGrant
	raw, err := body(w, r)
	if err != nil || decode(raw, &grant) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	err = h.store.Update("sync.device.granted", "", "", func(st *state.State) error {
		d, ok := st.Sync.Devices[r.PathValue("id")]
		if !ok || d.PeerGroup != "" || !st.Sync.Enabled || d.ShareEpoch != st.Sync.ShareEpoch {
			return state.ErrSyncForbidden
		}
		if err := validateGrant(st, grant); err != nil {
			return err
		}
		d.Bots, d.Environment, d.Pending = grant.Bots, grant.Environment, false
		d.ApprovedAt = state.Now()
		st.Sync.SetDeviceGrant(d)
		return nil
	})
	if err != nil {
		commandError(w, err)
		return
	}
	h.localStatus(w, r)
}

func (h *Host) revoke(w http.ResponseWriter, r *http.Request) {
	err := h.store.Update("sync.device.revoked", "", "", func(st *state.State) error {
		id := r.PathValue("id")
		if st.Sync.Devices[id].PeerGroup != "" {
			return state.ErrSyncForbidden
		}
		delete(st.Sync.Devices, id)
		st.Sync.ForgetDeviceReapproval(id)
		st.Sync.AuthorizationVersion++
		return nil
	})
	if err != nil {
		writeError(w, 500, "storage_unavailable")
		return
	}
	h.localStatus(w, r)
}

func (h *Host) startHostCheck(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	route, ca, certificate := h.LANURL, h.lanCA, h.lanCertificate.Load()
	h.checkGeneration++
	generation := h.checkGeneration
	h.checkCode, h.checkExpiry, h.checkedUntil = "", time.Time{}, time.Time{}
	clear(h.pairing)
	h.mu.Unlock()
	if route == "" {
		writeError(w, http.StatusConflict, "lan_https_unavailable")
		return
	}
	var identity state.SyncState
	_ = h.store.ReadSync(func(s state.SyncReader) error { identity = s.State.Sync; return nil })
	if code := checkLANHTTPS(r.Context(), route, ca, identity.EnvironmentID, identity.HostPublicKey); code != "" {
		writeError(w, http.StatusConflict, code)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.LANURL != route || h.lanCertificate.Load() != certificate || h.checkGeneration != generation {
		writeError(w, http.StatusConflict, "lan_https_changed")
		return
	}
	h.checkCode = state.ID()
	h.checkExpiry = time.Now().Add(5 * time.Minute)
	writeJSON(w, 200, map[string]string{"check": h.checkCode})
}

func (h *Host) finishHostCheck(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Check string `json:"check"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &request) != nil {
		writeError(w, 400, "invalid_request")
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	origin := r.Header.Get("Origin")
	if r.TLS == nil || origin != "https://"+r.Host || request.Check == "" || !equalSecret(request.Check, h.checkCode) || time.Now().After(h.checkExpiry) ||
		!strings.EqualFold(strings.TrimSuffix(h.LANURL, ":443"), strings.TrimSuffix(origin, ":443")) {
		writeError(w, 403, "https_check_failed")
		return
	}
	h.checkCode = ""
	h.checkedUntil = time.Now().Add(5 * time.Minute)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

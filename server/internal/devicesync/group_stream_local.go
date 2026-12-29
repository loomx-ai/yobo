package devicesync

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"yobo/server/internal/state"
)

func (p *groupPeerStream) writeEvent(w http.ResponseWriter, controller *http.ResponseController, event string, data []byte) error {
	send := func(name string, value []byte) error {
		if !p.authorized() {
			return state.ErrSyncForbidden
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, value); err != nil {
			return err
		}
		return controller.Flush()
	}
	_ = controller.SetWriteDeadline(time.Now().Add(4 * time.Second))
	defer controller.SetWriteDeadline(time.Time{})
	if len(data) <= maxEventData {
		return send(event, data)
	}
	payload := streamPayload(func(writer streamPayloadWriter) error { return writer.write(data) })
	return payload.writeParts(len(data), func(int) {}, func(part []byte) error { return send(event+"_part", part) })
}

func (h *Host) localGroupStream(w http.ResponseWriter, r *http.Request, id, profile, path string) {
	h.groupStreams.mu.Lock()
	peer := h.groupStreams.peers[id]
	h.groupStreams.mu.Unlock()
	if peer == nil || peer.profile != profile {
		writeError(w, 503, "subscription_unavailable")
		return
	}
	if !peer.authorized() {
		writeError(w, 403, "access_revoked")
		return
	}
	if path == "subscriptions" && r.Method == http.MethodPost {
		peer.subscribeLocal(w, r)
		return
	}
	key := strings.TrimSuffix(strings.TrimPrefix(path, "subscriptions/"), "/events")
	if r.Method != http.MethodGet || path != "subscriptions/"+key+"/events" || !isHexID(key, 16) {
		writeError(w, 400, "invalid_request")
		return
	}
	peer.serveLocal(w, r, key)
}

func (p *groupPeerStream) subscribeLocal(w http.ResponseWriter, r *http.Request) {
	raw, err := body(w, r)
	var input struct{ Scopes []Cursor }
	if err != nil || decode(raw, &input) != nil || len(input.Scopes) == 0 || len(input.Scopes) > groupStreamScopes {
		writeError(w, 400, "invalid_request")
		return
	}
	seen := make(map[string]bool, len(input.Scopes))
	for _, cursor := range input.Scopes {
		if cursor.EnvironmentID != p.id || len(cursor.Scope) > 128 || !safeToken(cursor.Scope) ||
			cursor.DataEpoch == "" || cursor.Sequence < 0 || seen[cursor.Scope] {
			writeError(w, 409, "reset_required")
			return
		}
		seen[cursor.Scope] = true
	}
	required := len(input.Scopes)
	if value := r.URL.Query().Get("required_scopes"); value != "" {
		count, err := strconv.Atoi(value)
		if err != nil || count < 1 || count > required || input.Scopes[0].Scope != "" {
			writeError(w, 400, "invalid_request")
			return
		}
		required = count
	}
	p.mu.Lock()
	now := time.Now()
	for key, pending := range p.pending {
		if now.After(pending.expires) {
			delete(p.pending, key)
		}
	}
	if len(p.pending) >= 100 {
		p.mu.Unlock()
		writeError(w, 429, "too_many_subscriptions")
		return
	}
	key := state.ID()
	p.pending[key] = groupLocalSubscription{input.Scopes, required, now.Add(30 * time.Second)}
	p.mu.Unlock()
	writeJSON(w, 200, map[string]string{"id": key})
}

type groupStreamEvent struct {
	name  string
	value any
}

// Called with the peer locked. Each local reader advances its own cursor.
func (p *groupPeerStream) localEvents(cursors []Cursor, streams []*groupScopeStream, liveRevisions []int64, required int) ([]groupStreamEvent, bool, int) {
	for _, s := range streams[:required] {
		if !s.ready {
			return nil, false, s.failure
		}
	}
	for i, current := range cursors {
		s := streams[i]
		if s == nil || !s.ready {
			continue
		}
		if !sameGroupCursor(current, s.cursor) {
			return []groupStreamEvent{{"reset_required", struct{}{}}}, true, 0
		}
		if current.Sequence < s.base.Sequence {
			return []groupStreamEvent{{"reset_required", map[string]string{"scope": current.Scope}}}, true, 0
		}
	}
	var events []groupStreamEvent
	for i, current := range cursors {
		s := streams[i]
		if s == nil || !s.ready {
			continue
		}
		for _, saved := range s.replay {
			b := saved.batch
			if b.Through.Sequence <= current.Sequence {
				continue
			}
			if b.From.Sequence < current.Sequence {
				b.From = current
				if b.BotGroups != nil && b.BotGroups.Revision <= current.Sequence {
					b.BotGroups = nil
				}
				b.Changes = make([]state.SyncObject, 0, len(saved.Changes))
				for _, change := range saved.Changes {
					if change.Revision > current.Sequence {
						b.Changes = append(b.Changes, change)
					}
				}
			}
			events = append(events, groupStreamEvent{"commit", b})
			current = b.Through
		}
		cursors[i] = current
		if s.live.LiveRevision > liveRevisions[i] {
			events = append(events, groupStreamEvent{"live_snapshot", s.live})
			liveRevisions[i] = s.live.LiveRevision
		}
	}
	return events, true, 0
}

func (p *groupPeerStream) serveLocal(w http.ResponseWriter, r *http.Request, key string) {
	p.mu.Lock()
	sub, ok := p.pending[key]
	delete(p.pending, key)
	if !ok || time.Now().After(sub.expires) {
		p.mu.Unlock()
		writeError(w, 404, "subscription_expired")
		return
	}
	streams := make([]*groupScopeStream, len(sub.cursors))
	attach := func(i int) bool {
		if streams[i] != nil {
			return true
		}
		s := p.demandScope(sub.cursors[i].Scope)
		if s == nil {
			return false
		}
		s.users++
		s.used = time.Now()
		streams[i] = s
		return true
	}
	for i := range sub.required {
		if !attach(i) {
			for _, assigned := range streams[:i] {
				assigned.users--
			}
			p.mu.Unlock()
			writeError(w, 429, "too_many_subscriptions")
			return
		}
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		for _, s := range streams {
			if s != nil {
				s.users--
				s.used = time.Now()
			}
		}
		p.warmBackground()
		p.notify()
		p.mu.Unlock()
	}()

	controller := http.NewResponseController(w)
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	startup := time.NewTimer(15 * time.Second)
	defer startup.Stop()
	opened := false
	var background []string
	liveRevisions := make([]int64, len(streams))
	for p.authorized() && r.Context().Err() == nil {
		p.mu.Lock()
		for i := sub.required; i < len(streams); i++ {
			attach(i)
		}
		events, ready, failure := p.localEvents(sub.cursors, streams, liveRevisions, sub.required)
		if ready && sub.cursors[0].Scope == "" && (!opened || !slices.Equal(background, p.background)) {
			background = p.background
			events = append(events, groupStreamEvent{"background_scopes", background})
		}
		changed := p.changed
		p.mu.Unlock()
		if !ready && opened {
			return
		}
		if !ready && failure != 0 {
			switch failure {
			case 401, 403:
				writeError(w, 403, "access_revoked")
			case 426:
				writeError(w, 426, "update_required")
			default:
				writeError(w, 503, "subscription_unavailable")
			}
			return
		}
		if ready && !opened {
			if !p.authorized() {
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-store")
			if err := p.writeEvent(w, controller, "heartbeat", []byte("{}")); err != nil {
				return
			}
			opened = true
			startup.Stop()
		}
		for _, event := range events {
			if !p.authorized() {
				return
			}
			data, err := json.Marshal(event.value)
			if err != nil || p.writeEvent(w, controller, event.name, data) != nil || event.name == "reset_required" {
				return
			}
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-p.ctx.Done():
			return
		case <-startup.C:
			writeError(w, 503, "subscription_unavailable")
			return
		case <-heartbeat.C:
			if opened && p.writeEvent(w, controller, "heartbeat", []byte("{}")) != nil {
				return
			}
		}
	}
}

package devicesync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/state"
)

const (
	groupStreamScopes = peerclient.StreamScopes
	groupStreamIdle   = 45 * time.Second
	groupReplayBudget = 4 << 20
	groupReplayLimit  = 128
	groupScopeIdle    = 2 * time.Minute
)

type groupStreamHub struct {
	mu      sync.Mutex
	workers sync.WaitGroup
	peers   map[string]*groupPeerStream
}

type groupPeerStream struct {
	host        *Host
	id, profile string
	ctx         context.Context
	cancel      context.CancelFunc
	mu          sync.Mutex
	changed     chan struct{}
	scopes      map[string]*groupScopeStream
	activeBots  map[string]peerclient.Activity
	bots        map[string]state.PeerBot
	background  []string
	pending     map[string]groupLocalSubscription
}

type groupLocalSubscription struct {
	cursors  []Cursor
	required int
	expires  time.Time
}

type groupScopeStream struct {
	cancel  context.CancelFunc
	users   int
	used    time.Time
	ready   bool
	failure int
	base    Cursor
	cursor  Cursor
	replay  []groupBufferedCommit
	bytes   int
	live    liveFrame
	liveSeq int64
}

type groupBufferedCommit struct {
	batch
	size int
}

func (h *Host) refreshGroupStreams(ctx context.Context) {
	hub := &h.groupStreams
	hub.mu.Lock()
	defer hub.mu.Unlock()
	authority := h.group.authority.Load()
	var paired map[string]string
	if authority != nil {
		paired = authority.caches
	}
	for id, peer := range hub.peers {
		if paired[id] != peer.profile {
			peer.mu.Lock()
			peer.cancel()
			peer.mu.Unlock()
			delete(hub.peers, id)
		} else {
			peer.expireIdleScopes()
		}
	}
	if hub.peers == nil {
		hub.peers = make(map[string]*groupPeerStream)
	}
	for id, profile := range paired {
		if hub.peers[id] != nil {
			continue
		}
		peerCtx, cancel := context.WithCancel(ctx)
		peer := &groupPeerStream{host: h, id: id, profile: profile, ctx: peerCtx, cancel: cancel,
			changed: make(chan struct{}), scopes: make(map[string]*groupScopeStream),
			activeBots: make(map[string]peerclient.Activity), pending: make(map[string]groupLocalSubscription)}
		hub.peers[id] = peer
		peer.mu.Lock()
		peer.startScope("")
		peer.mu.Unlock()
	}
}

func (hub *groupStreamHub) stop() {
	hub.mu.Lock()
	for _, peer := range hub.peers {
		peer.mu.Lock()
		peer.cancel()
		peer.mu.Unlock()
	}
	clear(hub.peers)
	hub.mu.Unlock()
	hub.workers.Wait()
}

func (hub *groupStreamHub) online(id, profile string) bool {
	hub.mu.Lock()
	peer := hub.peers[id]
	hub.mu.Unlock()
	if peer == nil || peer.profile != profile || !peer.authorized() {
		return false
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	shell := peer.scopes[""]
	return shell != nil && shell.ready
}

func (p *groupPeerStream) authorized() bool {
	auth := p.host.group.authority.Load()
	return p.ctx.Err() == nil && auth != nil && auth.caches[p.id] == p.profile
}

func (p *groupPeerStream) notify() {
	close(p.changed)
	p.changed = make(chan struct{})
}

// Keep the device's shell stream and any retained conversation streams independent of local viewers.
func (p *groupPeerStream) startScope(scope string) *groupScopeStream {
	if s := p.scopes[scope]; s != nil {
		return s
	}
	if !p.authorized() || len(p.scopes) >= groupStreamScopes {
		return nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	s := &groupScopeStream{cancel: cancel, used: time.Now()}
	p.scopes[scope] = s
	p.host.groupStreams.workers.Go(func() { p.runScope(ctx, scope, s) })
	return s
}

func (p *groupPeerStream) demandScope(scope string) *groupScopeStream {
	if p.scopes[scope] == nil && len(p.scopes) >= groupStreamScopes {
		var oldest *groupScopeStream
		var victim string
		for id, s := range p.scopes {
			if id != "" && s.users == 0 && !slices.Contains(p.background, id) && (oldest == nil || s.used.Before(oldest.used)) {
				oldest, victim = s, id
			}
		}
		if oldest != nil {
			oldest.cancel()
			delete(p.scopes, victim)
		}
	}
	return p.startScope(scope)
}

func (p *groupPeerStream) expireIdleScopes() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, stream := range p.scopes {
		if id == "" || stream.users > 0 || time.Since(stream.used) < groupScopeIdle {
			continue
		}
		if !slices.Contains(p.background, id) {
			stream.cancel()
			delete(p.scopes, id)
		}
	}
	p.warmBackground()
}

func (p *groupPeerStream) warmBackground() {
	for _, scope := range p.background {
		p.demandScope(scope)
	}
}

// PeerBots reads the service-owned shell without starting a connection or
// treating an unavailable peer as an empty device.
func (h *Host) PeerBots(device state.SyncDevice) ([]state.PeerBot, bool) {
	h.groupStreams.mu.Lock()
	p := h.groupStreams.peers[device.PeerEnvironment]
	h.groupStreams.mu.Unlock()
	if p == nil || device.PeerGroup == "" {
		return nil, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if shell := p.scopes[""]; shell == nil || !shell.ready || !p.authorized() || !h.group.authorizes(device) {
		return nil, false
	}
	bots := slices.Collect(maps.Values(p.bots))
	slices.SortFunc(bots, func(a, b state.PeerBot) int { return strings.Compare(a.Position, b.Position) })
	return bots, true
}

func (p *groupPeerStream) updateBots(rows []state.SyncObject) {
	for _, row := range rows {
		if row.Kind != "bot" {
			continue
		}
		var bot struct {
			state.PeerBot
			ActiveRuns, PendingApprovals, PendingQuestions int
		}
		delete(p.activeBots, row.ID)
		delete(p.bots, row.ID)
		if json.Unmarshal(row.Value, &bot) != nil || bot.ID != row.ID || bot.Name == "" {
			continue
		}
		bot.Position = row.Position
		p.bots[row.ID] = bot.PeerBot
		if safeToken(bot.ConversationID) && bot.ConversationID != "" && bot.ActiveRuns+bot.PendingApprovals+bot.PendingQuestions > 0 {
			p.activeBots[row.ID] = peerclient.Activity{Scope: bot.ConversationID, Pending: bot.PendingApprovals + bot.PendingQuestions}
		}
	}
	p.background = peerclient.BackgroundScopes(p.activeBots)
	p.warmBackground()
}

func (p *groupPeerStream) runScope(ctx context.Context, scope string, s *groupScopeStream) {
	delay := 750 * time.Millisecond
	for ctx.Err() == nil && p.authorized() {
		err := p.followScope(ctx, scope, s)
		if ctx.Err() != nil {
			return
		}
		p.mu.Lock()
		if s.ready {
			delay = 750 * time.Millisecond
		}
		s.ready = false
		s.failure = 0
		var rejected groupStreamError
		if errors.As(err, &rejected) {
			s.failure = int(rejected)
		}
		if errors.Is(err, errReset) || s.failure == 409 || s.failure == 403 {
			s.base, s.cursor, s.replay, s.bytes = Cursor{}, Cursor{}, nil, 0
			s.live = liveFrame{}
		}
		p.notify()
		p.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		delay = min(15*time.Second, delay*2)
	}
}

type groupStreamError int

func (e groupStreamError) Error() string { return http.StatusText(int(e)) }

func (p *groupPeerStream) followScope(ctx context.Context, scope string, s *groupScopeStream) error {
	contacts := p.host.groupContacts(p.profile, p.id)
	if len(contacts) != 1 {
		return groupStreamError(403)
	}
	contact := contacts[0]
	connectCtx, stopConnect := context.WithTimeout(ctx, 6*time.Second)
	member := contact.ledger.ByID[contact.grant].Member
	_, certificate, route, err := p.host.connectGroupPeer(connectCtx, contact)
	stopConnect()
	if err != nil {
		return err
	}
	self := groupDevice(contact.ledger, contact.self)
	key, err := p.host.desktopDeviceKey("lan-group:" + self.PeerEnvironment)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != self.PublicKey {
		return errors.New("device_key_unavailable")
	}
	client := peerclient.PinLAN(p.host.groupLAN, certificate)
	defer client.CloseIdleConnections()
	send := func(ctx context.Context, method, path string, value []byte) (*http.Response, error) {
		request, err := http.NewRequestWithContext(ctx, method, route+"/sync/v1/"+path, bytes.NewReader(value))
		if err != nil {
			return nil, err
		}
		if value != nil {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(peerclient.SignRequest(request, member.ID, value, self, key))
		if err == nil && response.StatusCode != 200 {
			response.Body.Close()
			return nil, groupStreamError(response.StatusCode)
		}
		return response, err
	}
	read := func(method, path string, value []byte, result any) error {
		requestCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		response, err := send(requestCtx, method, path, value)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		return json.NewDecoder(io.LimitReader(response.Body, desktopEntryLimit)).Decode(result)
	}
	if s.cursor.EnvironmentID == "" {
		var snapshot struct {
			Cursor    Cursor
			Bots      []state.SyncObject
			NextAfter string
		}
		path := "shell"
		if scope != "" {
			path = "conversations/" + url.PathEscape(scope) + "?text_refs=1"
		}
		if err := read(http.MethodGet, path, nil, &snapshot); err != nil {
			return err
		}
		if snapshot.Cursor.EnvironmentID != p.id || snapshot.Cursor.Scope != scope || snapshot.Cursor.DataEpoch == "" {
			return errReset
		}
		base, bots := snapshot.Cursor, snapshot.Bots
		seenPages := map[string]bool{}
		for after := snapshot.NextAfter; scope == "" && after != ""; after = snapshot.NextAfter {
			if seenPages[after] {
				return errReset
			}
			seenPages[after] = true
			snapshot.Bots, snapshot.NextAfter = nil, ""
			if err := read(http.MethodGet, "shell?after="+url.QueryEscape(after), nil, &snapshot); err != nil {
				return err
			}
			if !sameGroupCursor(base, snapshot.Cursor) || base.Sequence > snapshot.Cursor.Sequence {
				return errReset
			}
			bots = append(bots, snapshot.Bots...)
		}
		p.mu.Lock()
		s.cursor, s.base = base, base
		if scope == "" {
			clear(p.activeBots)
			p.bots = make(map[string]state.PeerBot, len(bots))
			p.updateBots(bots)
		}
		p.mu.Unlock()
	}
	var subscription struct{ ID string }
	raw, _ := json.Marshal(map[string][]Cursor{"scopes": {s.cursor}})
	if err := read(http.MethodPost, "subscriptions?multipart=1&text_refs=1&live_delta=1", raw, &subscription); err != nil {
		return err
	}
	if !isHexID(subscription.ID, 16) {
		return errReset
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	idle := time.AfterFunc(groupStreamIdle, cancel)
	defer idle.Stop()
	response, err := send(streamCtx, http.MethodGet, "subscriptions/"+subscription.ID+"/events", nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		return errReset
	}
	var upstreamLive liveFrame
	return peerclient.ReadEvents(response.Body, func(event string, data []byte) error {
		idle.Reset(groupStreamIdle)
		if !p.authorized() || streamCtx.Err() != nil {
			return context.Canceled
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		switch event {
		case "reset_required":
			return errReset
		case "commit":
			var b batch
			if json.Unmarshal(data, &b) != nil || b.Scope != scope || b.From != s.cursor ||
				!sameGroupCursor(b.From, b.Through) || b.Through.Sequence <= b.From.Sequence {
				return errReset
			}
			s.cursor = b.Through
			s.replay = append(s.replay, groupBufferedCommit{b, len(data)})
			s.bytes += len(data)
			for len(s.replay) > groupReplayLimit || s.bytes > groupReplayBudget {
				s.base = s.replay[0].Through
				s.bytes -= s.replay[0].size
				s.replay[0] = groupBufferedCommit{}
				s.replay = s.replay[1:]
			}
			if scope == "" {
				p.updateBots(b.Changes)
			}
		case "live_snapshot", "live_delta":
			var live liveFrame
			if json.Unmarshal(data, &live) != nil || live.Scope != scope || scope == "" ||
				!peerclient.MergeLive(&upstreamLive, live, event == "live_snapshot") {
				return errReset
			}
			s.liveSeq++
			s.live = liveFrame{Scope: scope, LiveRevision: s.liveSeq, Runs: slices.Clone(upstreamLive.Runs)}
		case "heartbeat":
			if s.ready {
				return nil
			}
		default:
			return errReset
		}
		s.ready, s.failure = true, 0
		p.notify()
		return nil
	})
}

func sameGroupCursor(a, b Cursor) bool {
	a.Sequence, b.Sequence = 0, 0
	return a == b
}

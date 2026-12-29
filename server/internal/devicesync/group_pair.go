package devicesync

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/mendsec/cpace"

	peerclient "yobo/server/internal/devicesync/client"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/state"
)

const groupPairLifetime = 5 * time.Minute

var (
	errInvalidGroupCode = membership.ErrInvalidCode
	errGroupMerge       = errors.New("group_merge_required")
)

type groupPairWindow struct {
	code     string
	expires  time.Time
	attempts map[string]*groupPairAttempt
	sources  map[string][]time.Time
	pending  string
}

type groupPairAttempt struct {
	id       string
	pake     *cpace.Responder
	binding  []byte
	channel  cipher.AEAD
	peer     membership.Member
	joining  []membership.Member
	proposed *membership.Ledger
	group    string
	status   string
}

type groupPairDecision struct {
	attempt *groupPairAttempt
	expires time.Time
}

type groupOutgoingPair struct {
	id, route, status string
	peer              membership.Member
	certificate       []byte
	channel           cipher.AEAD
	expires           time.Time
}

type groupPairFrame struct {
	Phase string `json:"phase,omitempty"`
	ID    string `json:"id,omitempty"`
	Data  []byte `json:"data,omitempty"`
}

func (h *Host) pairIdentityLocked(id, role string, records []membership.Record) (membership.PairIdentity, error) {
	self, hostKey, err := h.selfMemberLocked()
	if err != nil {
		return membership.PairIdentity{}, err
	}
	clientKey, err := h.desktopDeviceKey("lan-group:" + self.ID)
	if err != nil {
		return membership.PairIdentity{}, err
	}
	identity := membership.PairIdentity{Member: self, Records: records}
	if active := h.group.active(); active != nil {
		identity.Group = active.ID
	}
	identity.Sign(id, role, hostKey, clientKey)
	return identity, nil
}

func (h *Host) startGroupWindow(w http.ResponseWriter, _ *http.Request) {
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.disk.Enabled {
		writeError(w, 409, "lan_sync_disabled")
		return
	}
	self, _, err := h.selfMemberLocked()
	if err != nil {
		commandError(w, err)
		return
	}
	random, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		commandError(w, err)
		return
	}
	code, expiry := fmt.Sprintf("%06d", random.Int64()), time.Now().Add(groupPairLifetime)
	g.window = &groupPairWindow{code, expiry, map[string]*groupPairAttempt{}, map[string][]time.Time{}, ""}
	writeJSON(w, 200, map[string]any{"code": code, "expiresAt": expiry, "address": groupPairAddress(self.Route)})
}

func (h *Host) acceptGroupPair(w http.ResponseWriter, r *http.Request) {
	if !localPeerRequest(r) {
		writeError(w, 403, errInvalidGroupCode.Error())
		return
	}
	raw, err := body(w, r)
	var in groupPairFrame
	if err != nil || decode(raw, &in) != nil || !isHexID(in.ID, 16) {
		writeError(w, 400, "invalid_request")
		return
	}
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	if decision := g.decided[in.ID]; g.disk.Enabled && in.Phase == "poll" && decision.attempt != nil && time.Now().Before(decision.expires) {
		attempt := decision.attempt
		result := groupPairResult{Status: attempt.status}
		if attempt.status == "approved" {
			ledger := g.ledgers[attempt.proposed.ID]
			if ledger.Active[attempt.peer.ID] != attempt.proposed.Active[attempt.peer.ID] {
				result.Status = "rejected"
			} else {
				result.Records = ledger.Records
			}
		}
		reply, err := groupPairPoll(in, attempt, result)
		if err != nil {
			writeError(w, 403, errInvalidGroupCode.Error())
		} else {
			writeJSON(w, 200, groupPairFrame{Data: reply})
		}
		return
	}
	window := g.window
	if !g.disk.Enabled || window == nil || !time.Now().Before(window.expires) {
		writeError(w, 403, errInvalidGroupCode.Error())
		return
	}
	reply, err := h.handleGroupPairLocked(r, window, in)
	switch {
	case errors.Is(err, errGroupMerge):
		writeError(w, 409, err.Error())
	case err != nil:
		writeError(w, 403, errInvalidGroupCode.Error())
	default:
		writeJSON(w, 200, groupPairFrame{Data: reply})
	}
}

func (h *Host) handleGroupPairLocked(r *http.Request, window *groupPairWindow, in groupPairFrame) ([]byte, error) {
	g := &h.group
	attempt := window.attempts[in.ID]
	if in.Phase == "begin" {
		ip, now := groupRemoteIP(r), time.Now()
		recent := slices.DeleteFunc(window.sources[ip], func(t time.Time) bool { return now.Sub(t) > 20*time.Second })
		if window.code == "" || attempt != nil || len(window.attempts) >= 8 || len(recent) >= 4 {
			return nil, errInvalidGroupCode
		}
		window.sources[ip] = append(recent, now)
		attempt = &groupPairAttempt{id: in.ID}
		window.attempts[in.ID] = attempt
		binding, err := membership.PairBinding(r.TLS, in.ID)
		if err != nil {
			return nil, err
		}
		attempt.binding = binding
		responder, reply, err := cpace.NewResponder(membership.PairConfig(in.ID, window.code), in.Data)
		attempt.pake = responder
		return reply, err
	}
	if attempt == nil {
		return nil, errInvalidGroupCode
	}
	if in.Phase == "confirm" && window.code != "" && attempt.pake != nil {
		result, err := attempt.pake.Finish(in.Data)
		attempt.pake = nil
		if err != nil {
			return nil, err
		}
		attempt.channel, err = membership.PairChannel(result, attempt.binding)
		attempt.binding = nil
		if err != nil {
			return nil, err
		}
		identity, err := h.pairIdentityLocked(in.ID, "host", nil)
		if err != nil {
			return nil, err
		}
		attempt.group = identity.Group
		return membership.SealPair(attempt.channel, in.ID, "host", identity), nil
	}
	if attempt.channel == nil {
		return nil, errInvalidGroupCode
	}
	switch in.Phase {
	case "request":
		var peer membership.PairIdentity
		if window.code == "" || window.pending != "" || g.outgoing != nil && (g.outgoing.status == "starting" || g.outgoing.status == "waiting") ||
			membership.OpenPair(attempt.channel, in.ID, "request", in.Data, &peer) != nil ||
			!peer.Verified(in.ID, "guest") || peer.Member.ID == g.disk.Environment {
			return nil, errInvalidGroupCode
		}
		active := g.active()
		if active != nil && active.ID != attempt.group || active == nil && attempt.group != "" {
			return nil, errInvalidGroupCode
		}
		if active != nil && peer.Group != "" && peer.Group != active.ID {
			return nil, errGroupMerge
		}
		if active == nil && peer.Group != "" {
			ledger, err := membership.Verify(peer.Records)
			self, _, selfErr := h.selfMemberLocked()
			if err != nil || selfErr != nil || ledger.ID != peer.Group {
				return nil, errInvalidGroupCode
			}
			joined := ledger.ByID[ledger.Active[self.ID]]
			inviter := ledger.ByID[ledger.Active[peer.Member.ID]].Member
			if joined.Kind != "join" || joined.Signer != ledger.Active[peer.Member.ID] || !joined.Member.SameIdentity(self) ||
				inviter == nil || !inviter.SameIdentity(peer.Member) {
				return nil, errInvalidGroupCode
			}
			attempt.proposed = ledger
			active = ledger
		}
		attempt.peer = peer.Member
		attempt.joining = []membership.Member{peer.Member}
		if active != nil {
			for environment, grant := range active.Active {
				if environment != peer.Member.ID && environment != g.disk.Environment {
					attempt.joining = append(attempt.joining, *active.ByID[grant].Member)
				}
			}
		}
		attempt.status, window.pending = "waiting", in.ID
		return membership.SealPair(attempt.channel, in.ID, "waiting", true), nil
	case "poll":
		return groupPairPoll(in, attempt, groupPairResult{Status: attempt.status})
	default:
		return nil, errInvalidGroupCode
	}
}

type groupPairResult struct {
	Status  string              `json:"status"`
	Records []membership.Record `json:"records,omitempty"`
}

func groupPairPoll(in groupPairFrame, attempt *groupPairAttempt, result groupPairResult) ([]byte, error) {
	var marker bool
	if attempt.status == "" || membership.OpenPair(attempt.channel, in.ID, "poll", in.Data, &marker) != nil || !marker {
		return nil, errInvalidGroupCode
	}
	return membership.SealPair(attempt.channel, in.ID, "result", result), nil
}

func (h *Host) decideGroupPair(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID      string `json:"id"`
		Approve bool   `json:"approve"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || input.ID == "" {
		writeError(w, 400, "invalid_request")
		return
	}
	err = func() error {
		g := &h.group
		g.mu.Lock()
		defer g.mu.Unlock()
		window := g.window
		if !g.disk.Enabled || window == nil || window.pending != input.ID || !time.Now().Before(window.expires) {
			return errInvalidGroupCode
		}
		attempt := window.attempts[input.ID]
		if attempt.status != "waiting" {
			return errInvalidGroupCode
		}
		if input.Approve {
			ledger, err := h.approveGroupPairLocked(attempt)
			if err != nil {
				return err
			}
			attempt.proposed, attempt.status = ledger, "approved"
		} else {
			attempt.status = "rejected"
		}
		g.decided[input.ID] = groupPairDecision{attempt, window.expires}
		window.code, window.pending = "", ""
		return nil
	}()
	if err != nil {
		writeError(w, 409, err.Error())
		return
	}
	h.groupStatus(w, r)
}

func (h *Host) approveGroupPairLocked(attempt *groupPairAttempt) (*membership.Ledger, error) {
	g := &h.group
	active := g.active()
	self, key, err := h.selfMemberLocked()
	if err != nil {
		return nil, err
	}
	if active != nil && active.ID != attempt.group || active == nil && attempt.group != "" {
		return nil, errGroupMerge
	}
	if attempt.proposed != nil {
		ledger := attempt.proposed
		if previous := g.ledgers[ledger.ID]; previous != nil {
			ledger, err = mergeGroup(previous, ledger.Records)
			if err != nil || ledger.Active[self.ID] == "" {
				return nil, membership.ErrRecords
			}
		}
		return ledger, h.installLedgerLocked(ledger, true)
	}
	if active == nil {
		root := membership.Record{Group: state.ID(), Kind: "root", Member: &self, Generation: 1}.Signed(key)
		active, err = membership.Verify([]membership.Record{root})
		if err != nil {
			return nil, err
		}
	}
	if prior := active.ByID[active.Active[attempt.peer.ID]].Member; prior != nil {
		if !prior.SameIdentity(attempt.peer) {
			return nil, membership.ErrRecords
		}
	} else {
		active, err = active.Append(active.Add(self.ID, attempt.peer, key))
		if err != nil {
			return nil, err
		}
	}
	return active, h.installLedgerLocked(active, true)
}

func (h *Host) joinGroup(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Address string `json:"address"`
		Code    string `json:"code"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || membership.Route(input.Address) == "" || len(input.Code) != 6 {
		writeError(w, 400, "invalid_request")
		return
	}
	for _, digit := range input.Code {
		if digit < '0' || digit > '9' {
			writeError(w, 400, "invalid_request")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	if err := h.requestGroupPair(ctx, membership.Route(input.Address), input.Code); err != nil {
		writeError(w, 409, err.Error())
		return
	}
	h.groupStatus(w, r)
}

func (h *Host) requestGroupPair(ctx context.Context, route, code string) error {
	g := &h.group
	id := state.ID()
	g.mu.Lock()
	if !g.disk.Enabled || g.outgoing != nil && (g.outgoing.status == "starting" ||
		g.outgoing.status == "waiting" && time.Now().Before(g.outgoing.expires)) ||
		g.window != nil && g.window.pending != "" && time.Now().Before(g.window.expires) {
		g.mu.Unlock()
		return errors.New("lan_sync_disabled")
	}
	g.outgoing = &groupOutgoingPair{id: id, status: "starting"}
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.outgoing != nil && g.outgoing.id == id && g.outgoing.status == "starting" {
			g.outgoing = nil
		}
	}()
	initiator, start, err := cpace.NewInitiator(membership.PairConfig(id, code))
	if err != nil {
		return errInvalidGroupCode
	}
	reply, tlsState, err := groupPairHTTP(ctx, h.groupPairLAN, route, groupPairFrame{"begin", id, start})
	if err != nil {
		return err
	}
	if tlsState == nil || len(tlsState.PeerCertificates) == 0 {
		return errInvalidGroupCode
	}
	binding, err := membership.PairBinding(tlsState, id)
	if err != nil {
		return errInvalidGroupCode
	}
	confirm, result, err := initiator.Finish(reply)
	if err != nil {
		return errInvalidGroupCode
	}
	channel, err := membership.PairChannel(result, binding)
	if err != nil {
		return errInvalidGroupCode
	}
	certificate := tlsState.PeerCertificates[0].Raw
	client := peerclient.PinLAN(h.groupPairLAN, certificate)
	defer client.CloseIdleConnections()
	reply, _, err = groupPairHTTP(ctx, client, route, groupPairFrame{"confirm", id, confirm})
	if err != nil {
		return err
	}
	var host membership.PairIdentity
	if membership.OpenPair(channel, id, "host", reply, &host) != nil || !host.Verified(id, "host") {
		return errInvalidGroupCode
	}
	identity, err := func() (membership.PairIdentity, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if !g.disk.Enabled || host.Member.ID == g.disk.Environment {
			return membership.PairIdentity{}, errInvalidGroupCode
		}
		var records []membership.Record
		if active := g.active(); active != nil {
			if host.Group != "" && active.ID != host.Group {
				return membership.PairIdentity{}, errGroupMerge
			}
			if host.Group == "" {
				key, err := h.hostKey(g.disk.Environment, false)
				if err != nil {
					return membership.PairIdentity{}, err
				}
				member := host.Member
				member.Route = route
				records = append(slices.Clone(active.Records), active.Add(g.disk.Environment, member, key))
			}
		}
		return h.pairIdentityLocked(id, "guest", records)
	}()
	if err != nil {
		return err
	}
	reply, _, err = groupPairHTTP(ctx, client, route, groupPairFrame{"request", id, membership.SealPair(channel, id, "request", identity)})
	var accepted bool
	if err != nil {
		return err
	}
	if membership.OpenPair(channel, id, "waiting", reply, &accepted) != nil || !accepted {
		return errInvalidGroupCode
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.disk.Enabled || g.outgoing == nil || g.outgoing.id != id {
		return errInvalidGroupCode
	}
	g.outgoing = &groupOutgoingPair{id, route, "waiting", host.Member, certificate, channel, time.Now().Add(groupPairLifetime)}
	return nil
}

func groupPairHTTP(ctx context.Context, client *http.Client, route string, in groupPairFrame) ([]byte, *tls.ConnectionState, error) {
	raw, _ := json.Marshal(in)
	r, err := http.NewRequestWithContext(ctx, "POST", route+"/sync/v1/group/pake", bytes.NewReader(raw))
	if err != nil {
		return nil, nil, errInvalidGroupCode
	}
	r.Header.Set("Content-Type", "application/json")
	response, err := client.Do(r)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return nil, nil, errors.New("lan_name_unresolved")
		}
		return nil, nil, errors.New("lan_https_unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		if response.StatusCode == 409 {
			return nil, nil, errGroupMerge
		}
		return nil, nil, errInvalidGroupCode
	}
	var out groupPairFrame
	if json.NewDecoder(io.LimitReader(response.Body, 3<<20)).Decode(&out) != nil {
		return nil, nil, errInvalidGroupCode
	}
	return out.Data, response.TLS, nil
}

func (h *Host) pollGroupPair(ctx context.Context) {
	g := &h.group
	g.mu.Lock()
	if g.window != nil && !time.Now().Before(g.window.expires) {
		g.window = nil
	}
	for id, decision := range g.decided {
		if !time.Now().Before(decision.expires) {
			delete(g.decided, id)
		}
	}
	current := g.outgoing
	if current == nil || current.status != "waiting" {
		g.mu.Unlock()
		return
	}
	if !time.Now().Before(current.expires) {
		current.status = "expired"
		current.channel, current.certificate = nil, nil
		g.mu.Unlock()
		return
	}
	pair := *current
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := peerclient.PinLAN(h.groupPairLAN, pair.certificate)
	defer client.CloseIdleConnections()
	reply, _, err := groupPairHTTP(ctx, client, pair.route, groupPairFrame{"poll", pair.id, membership.SealPair(pair.channel, pair.id, "poll", true)})
	var result groupPairResult
	if err != nil || membership.OpenPair(pair.channel, pair.id, "result", reply, &result) != nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.outgoing != current || !g.disk.Enabled {
		return
	}
	if result.Status == "rejected" {
		current.status = "rejected"
		current.channel, current.certificate = nil, nil
		return
	}
	if result.Status != "approved" {
		return
	}
	ledger, err := membership.Verify(result.Records)
	if err != nil {
		return
	}
	if active := g.active(); active != nil && active.ID != ledger.ID {
		current.status = "conflict"
		return
	}
	if previous := g.ledgers[ledger.ID]; previous != nil {
		ledger, err = mergeGroup(previous, ledger.Records)
		if err != nil {
			return
		}
	}
	self, _, err := h.selfMemberLocked()
	if err != nil {
		return
	}
	host := ledger.ByID[ledger.Active[pair.peer.ID]].Member
	guest := ledger.ByID[ledger.Active[self.ID]].Member
	if host == nil || guest == nil || !host.SameIdentity(pair.peer) || !guest.SameIdentity(self) {
		return
	}
	if h.installLedgerLocked(ledger, true) == nil {
		g.reachable[ledger.Active[host.ID]] = groupReachability{route: pair.route}
		current.status = "approved"
		current.channel, current.certificate = nil, nil
	}
}

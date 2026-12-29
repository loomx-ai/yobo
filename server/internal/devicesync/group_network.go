package devicesync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	peerclient "yobo/server/internal/devicesync/client"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/state"
)

type groupExchange struct {
	Records []membership.Record `json:"records"`
	Route   string              `json:"route,omitempty"`
	Name    string              `json:"name,omitempty"`
}

func (h *Host) groupLANRoute() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.lanBind != "" {
		return "https://" + h.lanBind
	}
	return h.LANURL
}

func groupDevice(ledger *membership.Ledger, grant string) state.SyncDevice {
	member := ledger.ByID[grant].Member
	return state.SyncDevice{ID: digest(publicKey(member.ClientKey)), Name: member.Name, PublicKey: member.ClientKey,
		Origin: groupOrigin, ShareEpoch: grant, PeerGroup: ledger.ID, PeerEnvironment: member.ID}
}

func (h *Host) exchangeGroup(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil {
		writeError(w, 403, "access_revoked")
		return
	}
	raw, err := body(w, r)
	var in groupExchange
	if err != nil || decode(raw, &in) != nil || len(in.Records) == 0 || len(in.Records) > membership.MaxRecords {
		writeError(w, 400, "invalid_request")
		return
	}
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	ledger := g.ledgers[r.Header.Get("X-Yobo-Group")]
	grant := r.Header.Get("X-Yobo-Grant")
	if ledger == nil {
		writeError(w, 403, "access_revoked")
		return
	}
	member := ledger.ByID[grant].Member
	if member == nil {
		for _, record := range in.Records {
			if record.Member != nil && record.ID() == grant {
				member = record.Member
				break
			}
		}
	}
	if member == nil || !member.Valid() || r.Header.Get("X-Yobo-Device") != digest(publicKey(member.ClientKey)) ||
		!h.verifyProof(r, raw, state.SyncDevice{ID: digest(publicKey(member.ClientKey)), PublicKey: member.ClientKey,
			Origin: groupOrigin, PeerGroup: ledger.ID, ShareEpoch: grant}, g.disk.Environment) {
		writeError(w, 403, "access_revoked")
		return
	}
	ledger, err = mergeGroup(ledger, in.Records)
	if err != nil || ledger.ByID[grant].Member == nil || ledger.ByID[grant].Member.ID != member.ID {
		writeError(w, 403, "access_revoked")
		return
	}
	if err := h.installLedgerLocked(ledger, false); err != nil {
		commandError(w, err)
		return
	}
	if ledger.Active[member.ID] == grant {
		previous := g.reachable[grant]
		if g.active() == ledger {
			h.rememberGroupPeerNameLocked(ledger, grant, in.Name)
			if route := membership.Route(in.Route); route != "" && route != g.verifiedRoutes[grant] && route != previous.advertisedRoute {
				previous.advertisedRoute = route
				select {
				case g.peerSyncWake <- struct{}{}:
				default:
				}
			}
		}
		g.reachable[grant] = previous
		writeJSON(w, 200, groupExchange{Records: ledger.Records, Route: h.groupLANRoute(), Name: g.disk.Name})
		return
	}
	cut := map[string]bool{}
	for id, record := range ledger.ByID {
		if record.Kind != "remove" {
			continue
		}
		target := ledger.ByID[record.Target]
		if target.Member.ID == member.ID && target.Generation == ledger.ByID[grant].Generation ||
			ledger.Past[grant][record.Target] && !ledger.Past[id][grant] {
			cut[id] = true
			for ancestor := range ledger.Past[id] {
				cut[ancestor] = true
			}
		}
	}
	if len(cut) == 0 {
		writeError(w, 403, "access_revoked")
		return
	}
	records := slices.DeleteFunc(slices.Clone(ledger.Records), func(record membership.Record) bool { return !cut[record.ID()] })
	writeJSON(w, 200, groupExchange{Records: records})
}

func mergeGroup(ledger *membership.Ledger, incoming []membership.Record) (*membership.Ledger, error) {
	var added []membership.Record
	for _, record := range incoming {
		if _, exists := ledger.ByID[record.ID()]; !exists {
			added = append(added, record)
		}
	}
	if len(added) == 0 {
		return ledger, nil
	}
	return ledger.Append(added...)
}

type groupContact struct {
	ledger *membership.Ledger
	self   string
	grant  string
	routes []string
}

const groupDesktopClientTTL = 30 * time.Second

var errGroupContactChanged = errors.New("group contact changed")

type groupDesktopClient struct {
	client      *http.Client
	profile     string
	hostKey     string
	route       string
	routes      []string
	certificate []byte
	expires     time.Time
}

type groupDesktopClients struct {
	mu    sync.Mutex
	peers map[string]*groupDesktopClient
}

func (h *Host) desktopGroupClient(ctx context.Context, contact groupContact, profile string) (*groupDesktopClient, bool, error) {
	member := contact.ledger.ByID[contact.grant].Member
	cache := &h.groupClients
	cache.mu.Lock()
	authority := h.group.authority.Load()
	for id, peer := range cache.peers {
		if authority == nil || authority.caches[id] != peer.profile || time.Now().After(peer.expires) ||
			id == member.ID && (peer.hostKey != member.HostKey || !slices.Equal(peer.routes, contact.routes)) {
			peer.client.CloseIdleConnections()
			delete(cache.peers, id)
		}
	}
	if authority == nil || authority.caches[member.ID] != profile {
		cache.mu.Unlock()
		return nil, false, state.ErrSyncForbidden
	}
	if peer := cache.peers[member.ID]; peer != nil {
		cache.mu.Unlock()
		return peer, true, nil
	}
	cache.mu.Unlock()

	_, certificate, route, err := h.connectGroupPeer(ctx, contact)
	if err != nil {
		return nil, false, err
	}
	current := h.groupContacts(profile, member.ID)
	if len(current) != 1 {
		return nil, false, state.ErrSyncForbidden
	}
	if !slices.Equal(current[0].routes, contact.routes) {
		return nil, false, errGroupContactChanged
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()
	authority = h.group.authority.Load()
	if authority == nil || authority.caches[member.ID] != profile {
		return nil, false, state.ErrSyncForbidden
	}
	if existing := cache.peers[member.ID]; existing != nil {
		existing.client.CloseIdleConnections()
	}
	client := peerclient.PinLAN(h.groupLAN, certificate)
	client.Transport.(*http.Transport).IdleConnTimeout = groupDesktopClientTTL
	peer := &groupDesktopClient{client: client, profile: profile, hostKey: member.HostKey, route: route, routes: contact.routes,
		certificate: certificate, expires: time.Now().Add(groupDesktopClientTTL)}
	if cache.peers == nil {
		cache.peers = make(map[string]*groupDesktopClient)
	}
	cache.peers[member.ID] = peer
	return peer, false, nil
}

func (cache *groupDesktopClients) discard(id string, peer *groupDesktopClient) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.peers[id] == peer {
		delete(cache.peers, id)
		peer.client.CloseIdleConnections()
	}
}

func (cache *groupDesktopClients) discardChanged(id, route string, certificate []byte) {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if peer := cache.peers[id]; peer != nil && (peer.route != route || !bytes.Equal(peer.certificate, certificate)) {
		delete(cache.peers, id)
		peer.client.CloseIdleConnections()
	}
}

func (h *Host) groupContacts(profile, environment string) []groupContact {
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	var contacts []groupContact
	for _, ledger := range g.ledgers {
		if profile != "" && ledger != g.active() {
			continue
		}
		self := ledger.Active[g.disk.Environment]
		if self == "" && profile == "" {
			for id, record := range ledger.ByID {
				if record.Member != nil && record.Member.ID == g.disk.Environment && (self == "" ||
					record.Generation > ledger.ByID[self].Generation || record.Generation == ledger.ByID[self].Generation && id < self) {
					self = id
				}
			}
		}
		if self == "" {
			continue
		}
		for id, grant := range ledger.Active {
			if id == g.disk.Environment || environment != "" && id != environment ||
				profile != "" && profile != cacheProfile(ledger, self, grant) ||
				ledger.Active[g.disk.Environment] == "" && g.delivered[grant] >= len(ledger.Records) {
				continue
			}
			member := ledger.ByID[grant].Member
			routes := []string{}
			known := g.reachable[grant]
			// Keep unverified addresses out of interactive lookups.
			if profile == "" && known.advertisedRoute != "" {
				routes = append(routes, known.advertisedRoute)
			}
			for _, route := range []string{g.disk.Addresses[id], g.verifiedRoutes[grant], known.route, member.Route} {
				if route != "" && !slices.Contains(routes, route) {
					routes = append(routes, route)
				}
			}
			contacts = append(contacts, groupContact{ledger, self, grant, routes})
		}
	}
	return contacts
}

func (h *Host) syncGroupPeers(ctx context.Context) {
	var workers sync.WaitGroup
	for _, contact := range h.groupContacts("", "") {
		workers.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			member := contact.ledger.ByID[contact.grant].Member
			_, _, route, err := h.connectGroupPeer(ctx, contact)
			if err == nil {
				_ = h.exchangeWithGroupPeer(ctx, contact, member, route)
			}
		})
	}
	workers.Wait()
}

func (h *Host) connectGroupPeer(ctx context.Context, c groupContact) (descriptor, []byte, string, error) {
	member := c.ledger.ByID[c.grant].Member
	routes := slices.Clone(c.routes)
	for _, route := range c.routes {
		u, _ := url.Parse(route)
		if port := u.Port(); port != "" && runtime.GOOS == "darwin" && u.Hostname() != defaultLANName(member.ID) {
			routes = append(routes, "https://"+net.JoinHostPort(defaultLANName(member.ID), port))
			break
		}
	}
	probe := func(route string) (descriptor, []byte, error) {
		if membership.Route(route) != route {
			return descriptor{}, nil, peerclient.ErrHostIdentity
		}
		attempt, cancel := context.WithTimeout(ctx, 850*time.Millisecond)
		defer cancel()
		return peerclient.VerifyLAN(attempt, h.groupLAN, route, member.ID, member.HostKey, publicKey(member.HostKey), state.ID())
	}
	var failure error = errors.New("connection_failed")
	for _, route := range routes {
		value, cert, err := probe(route)
		if err == nil {
			return value, cert, route, nil
		}
		if errors.Is(err, peerclient.ErrHostIdentity) {
			failure = err
		}
	}
	if route := lookupGroupService(ctx, member.ID); route != "" && !slices.Contains(routes, route) {
		if value, cert, err := probe(route); err == nil {
			return value, cert, route, nil
		}
	}
	return descriptor{}, nil, "", failure
}

func lookupGroupService(ctx context.Context, id string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
	defer cancel()
	command := exec.CommandContext(ctx, "/usr/bin/dns-sd", "-L", strings.TrimSuffix(defaultLANName(id), ".local"), "_yobo._tcp", "local.")
	stdout, err := command.StdoutPipe()
	if err != nil || command.Start() != nil {
		return ""
	}
	defer command.Wait()
	defer cancel()
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		_, line, ok := strings.Cut(scanner.Text(), " can be reached at ")
		if !ok {
			continue
		}
		address, _, _ := strings.Cut(line, " ")
		host, port, err := net.SplitHostPort(address)
		if err == nil {
			return membership.Route(net.JoinHostPort(strings.TrimSuffix(host, "."), port))
		}
	}
	return ""
}

func (h *Host) exchangeWithGroupPeer(ctx context.Context, contact groupContact, member *membership.Member, route string) error {
	self := groupDevice(contact.ledger, contact.self)
	key, err := h.desktopDeviceKey("lan-group:" + self.PeerEnvironment)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != self.PublicKey {
		return errors.New("device_key_unavailable")
	}
	descriptor, certificate, err := peerclient.VerifyLAN(ctx, h.groupLAN, route, member.ID, member.HostKey, publicKey(member.HostKey), state.ID())
	if err != nil {
		return err
	}
	client := peerclient.PinLAN(h.groupLAN, certificate)
	defer client.CloseIdleConnections()
	address := h.groupLANRoute()
	h.group.mu.Lock()
	name := h.group.disk.Name
	h.group.mu.Unlock()
	raw, _ := json.Marshal(groupExchange{Records: contact.ledger.Records, Route: address, Name: name})
	r, err := http.NewRequestWithContext(ctx, "POST", route+"/sync/v1/group/records", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	r = peerclient.SignRequest(r, member.ID, raw, self, key)
	response, err := client.Do(r)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return errors.New("group_exchange_rejected")
	}
	var out groupExchange
	if json.NewDecoder(io.LimitReader(response.Body, 3<<20)).Decode(&out) != nil || len(out.Records) > membership.MaxRecords {
		return membership.ErrRecords
	}
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	ledger, err := mergeGroup(g.ledgers[contact.ledger.ID], out.Records)
	if err != nil {
		return err
	}
	if err := h.installLedgerLocked(ledger, false); err != nil {
		return err
	}
	activeContact := g.active() == ledger && ledger.Active[member.ID] == contact.grant &&
		ledger.Active[self.PeerEnvironment] == contact.self
	if activeContact {
		h.rememberGroupPeerNameLocked(ledger, contact.grant, out.Name)
	}
	online := g.reachable[contact.grant]
	online.route, online.at, online.migration = route, time.Now(), descriptor.Migration
	if online.advertisedRoute == route && activeContact {
		var saveErr error
		if membership.Route(out.Route) == route {
			saveErr = h.saveVerifiedGroupRouteLocked(ledger, contact.grant, route)
		}
		if saveErr == nil {
			online.advertisedRoute = ""
		} else {
			slog.Warn("Could not save verified Yobo peer address", "error", saveErr)
		}
	}
	g.reachable[contact.grant] = online
	if contact.ledger.Active[self.PeerEnvironment] == "" {
		g.delivered[contact.grant] = len(contact.ledger.Records)
	}
	return nil
}

func (h *Host) rememberGroupPeerNameLocked(ledger *membership.Ledger, grant, name string) {
	g := &h.group
	if !membership.ValidName(name) || g.peerNames[grant] == name {
		return
	}
	names := make(map[string]string, len(ledger.Active))
	for _, activeGrant := range ledger.Active {
		if saved := g.peerNames[activeGrant]; saved != "" {
			names[activeGrant] = saved
		}
	}
	names[grant] = name
	if err := h.store.Update("sync.group.peer_name", "", "", func(st *state.State) error {
		st.Sync.PeerNames = names
		return nil
	}); err != nil {
		slog.Warn("Could not save Yobo peer name", "error", err)
		return
	}
	g.peerNames = names
}

func (h *Host) saveVerifiedGroupRouteLocked(ledger *membership.Ledger, grant, route string) error {
	g := &h.group
	routes := make(map[string]string, len(ledger.Active))
	for _, activeGrant := range ledger.Active {
		if saved := g.verifiedRoutes[activeGrant]; saved != "" {
			routes[activeGrant] = saved
		}
	}
	routes[grant] = route
	if err := h.store.Update("sync.group.route", "", "", func(st *state.State) error {
		st.Sync.PeerRoutes = routes
		return nil
	}); err != nil {
		return err
	}
	g.verifiedRoutes = routes
	return nil
}

func (h *Host) groupDesktopRequest(w http.ResponseWriter, r *http.Request, id, path, profile string) {
	contacts := h.groupContacts(profile, id)
	if len(contacts) != 1 || path == "pair" || strings.HasPrefix(path, "devices") {
		writeError(w, 403, "access_revoked")
		return
	}
	contact := contacts[0]
	member := contact.ledger.ByID[contact.grant].Member
	if r.Header.Get("X-Yobo-Host-Key") != member.HostKey {
		writeError(w, 409, "host_identity_changed")
		return
	}
	if path == "subscriptions" || strings.HasPrefix(path, "subscriptions/") {
		h.localGroupStream(w, r, id, profile, path)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	if path == "descriptor" {
		challenge := r.URL.Query().Get("challenge")
		if r.Method != http.MethodGet || !isHexID(challenge, 16) {
			writeError(w, 400, "invalid_challenge")
			return
		}
		_, _, route, err := h.connectGroupPeer(ctx, contact)
		if err != nil {
			groupDesktopConnectionError(w, err)
			return
		}
		if err := h.exchangeWithGroupPeer(ctx, contact, member, route); err != nil {
			writeError(w, 502, "connection_failed")
			return
		}
		if len(h.groupContacts(profile, id)) == 0 {
			writeError(w, 403, "access_revoked")
			return
		}
		value, certificate, err := peerclient.VerifyLAN(ctx, h.groupLAN, route, id, member.HostKey, publicKey(member.HostKey), challenge)
		if err != nil {
			writeError(w, 502, "connection_failed")
			return
		}
		h.groupClients.discardChanged(id, route, certificate)
		writeJSON(w, 200, value)
		return
	}
	var raw []byte
	if r.Method != http.MethodGet {
		var err error
		raw, err = body(w, r)
		if err != nil {
			writeError(w, 400, "invalid_request")
			return
		}
	}
	self := groupDevice(contact.ledger, contact.self)
	key, err := h.desktopDeviceKey("lan-group:" + self.PeerEnvironment)
	if err != nil || encoding.EncodeToString(key.Public().(ed25519.PublicKey)) != self.PublicKey {
		writeError(w, 503, "device_key_unavailable")
		return
	}
	target := "/sync/v1/" + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	for attempt := 0; attempt < 2; attempt++ {
		peer, reused, err := h.desktopGroupClient(ctx, contact, profile)
		if err != nil && !errors.Is(err, errGroupContactChanged) {
			groupDesktopConnectionError(w, err)
			return
		}
		if err == nil {
			if err = peerclient.Forward(w, r, peer.client, peer.route, target, id, raw, self, key); err == nil {
				return
			}
			if r.Context().Err() != nil {
				return
			}
			h.groupClients.discard(id, peer)
			if errors.Is(err, peerclient.ErrHostCertificate) {
				h.groupLAN.CloseIdleConnections()
			}
			// Retry before response headers only, and never resubmit a write.
			if !reused || r.Method != http.MethodGet {
				break
			}
		}
		contacts = h.groupContacts(profile, id)
		if len(contacts) != 1 {
			writeError(w, 403, "access_revoked")
			return
		}
		contact = contacts[0]
	}
	writeError(w, 502, "connection_failed")
}

func groupDesktopConnectionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, peerclient.ErrHostIdentity):
		writeError(w, 409, "host_identity_changed")
	case errors.Is(err, state.ErrSyncForbidden):
		writeError(w, 403, "access_revoked")
	default:
		writeError(w, 502, "connection_failed")
	}
}

func groupRemoteIP(r *http.Request) string {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	return ip
}

func groupPairAddress(route string) string {
	if u, err := url.Parse(route); err == nil {
		port, _ := strconv.Atoi(u.Port())
		if port > 0 {
			return u.Host
		}
	}
	return strings.TrimPrefix(route, "https://")
}

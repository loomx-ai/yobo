package devicesync

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	peerclient "yobo/server/internal/devicesync/client"
	membership "yobo/server/internal/devicesync/group"
	"yobo/server/internal/state"
)

const groupOrigin = "https://yobo-device.local"

type groupDisk struct {
	Environment string                         `json:"environment"`
	Enabled     bool                           `json:"enabled"`
	Name        string                         `json:"name"`
	Current     string                         `json:"current,omitempty"`
	Journals    map[string][]membership.Record `json:"journals"`
	Addresses   map[string]string              `json:"addresses,omitempty"`
}

type groupHost struct {
	mu             sync.Mutex
	disk           groupDisk
	ledgers        map[string]*membership.Ledger
	window         *groupPairWindow
	outgoing       *groupOutgoingPair
	decided        map[string]groupPairDecision
	reachable      map[string]groupReachability
	peerNames      map[string]string
	verifiedRoutes map[string]string
	peerSyncWake   chan struct{}
	delivered      map[string]int
	authority      atomic.Pointer[groupAuthority]
}

type groupAuthority struct {
	grants map[string]state.SyncDevice
	caches map[string]string
	self   string
}

func (g *groupHost) authorizes(device state.SyncDevice) bool {
	current := g.authority.Load()
	if current == nil {
		return false
	}
	grant := current.grants[device.ID]
	return grant.PeerGroup == device.PeerGroup && grant.ShareEpoch == device.ShareEpoch
}

type groupReachability struct {
	route           string
	advertisedRoute string
	at              time.Time
	migration       bool
}

type groupPeer struct {
	membership.Member
	Profile   string `json:"profile"`
	Online    bool   `json:"online"`
	Migration bool   `json:"migration"`
}

func (h *Host) InitGroup() error {
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ledgers != nil {
		return nil
	}
	var environment string
	if err := h.store.ReadSync(func(r state.SyncReader) error {
		environment = r.State.Sync.EnvironmentID
		g.peerNames = r.State.Sync.PeerNames
		g.verifiedRoutes = r.State.Sync.PeerRoutes
		return nil
	}); err != nil {
		return err
	}
	name, _ := os.Hostname()
	name = strings.TrimSuffix(name, ".local")
	if len(name) > 80 || name == "" {
		name = "Yobo"
	}
	disk := groupDisk{Environment: environment, Name: name, Journals: map[string][]membership.Record{}}
	if h.DataDir != "" {
		raw, err := os.ReadFile(h.groupPath())
		if err == nil {
			var saved groupDisk
			anchor, anchorErr := h.vault.Get(groupAnchor(environment))
			if anchorErr == nil && equalSecret(anchor, digest(raw)) && decode(raw, &saved) == nil &&
				saved.Journals != nil && saved.Environment == environment {
				disk = saved
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	g.ledgers = map[string]*membership.Ledger{}
	g.reachable = map[string]groupReachability{}
	g.peerSyncWake = make(chan struct{}, 1)
	g.delivered = map[string]int{}
	g.decided = map[string]groupPairDecision{}
	for id, records := range disk.Journals {
		ledger, err := membership.Verify(records)
		if err != nil || id != ledger.ID {
			g.ledgers = nil
			return membership.ErrRecords
		}
		g.ledgers[id] = ledger
	}
	if disk.Current != "" && g.ledgers[disk.Current] == nil {
		g.ledgers = nil
		return membership.ErrRecords
	}
	g.disk = disk
	if err := h.projectGroupLocked(); err != nil {
		g.ledgers = nil
		return err
	}
	return nil
}

func (h *Host) groupPath() string { return filepath.Join(h.DataDir, "lan-device-group.json") }

func groupAnchor(environment string) string { return "sync-group-anchor:" + environment }

func (h *Host) saveGroupLocked(disk groupDisk) error {
	raw, err := json.Marshal(disk)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(h.DataDir, ".lan-device-group-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if _, err := file.Write(raw); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// A file restored without the latest credential-store anchor has to pair again.
	if err := h.vault.Set(groupAnchor(disk.Environment), digest(raw)); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), h.groupPath()); err != nil {
		return err
	}
	h.group.disk = disk
	return nil
}

func (g *groupHost) active() *membership.Ledger {
	ledger := g.ledgers[g.disk.Current]
	if g.disk.Enabled && ledger != nil && ledger.Active[g.disk.Environment] != "" {
		return ledger
	}
	return nil
}

func cacheProfile(ledger *membership.Ledger, self, peer string) string {
	return "peer-" + digest([]byte(ledger.ID+"\n"+self+"\n"+peer))
}

func (h *Host) projectGroupLocked() error {
	g := &h.group
	var groupID, hostPublic, self string
	grants := map[string]state.SyncDevice{}
	caches := map[string]string{}
	if g.disk.Enabled {
		key, err := h.hostKey(g.disk.Environment, true)
		if err != nil {
			return err
		}
		hostPublic = encoding.EncodeToString(key.Public().(ed25519.PublicKey))
	}
	if active := g.active(); active != nil {
		groupID = active.ID
		self = active.Active[g.disk.Environment]
		for environment, id := range active.Active {
			if environment == g.disk.Environment {
				if active.ByID[id].Member.HostKey != hostPublic {
					return membership.ErrRecords
				}
				continue
			}
			peer := active.ByID[id].Member
			caches[environment] = cacheProfile(active, active.Active[g.disk.Environment], id)
			device := digest(publicKey(peer.ClientKey))
			grants[device] = state.SyncDevice{ID: device, Name: peer.Name, Origin: groupOrigin,
				PublicKey: peer.ClientKey, ShareEpoch: id, PeerGroup: active.ID, PeerEnvironment: environment,
				Environment: []string{state.SyncCreate}}
		}
	}
	var purge []state.SyncDevice
	g.authority.Store(&groupAuthority{grants: grants, caches: caches, self: self})
	err := h.store.Update("sync.group.changed", "", "", func(st *state.State) error {
		s := &st.Sync
		if s.OwnerSubject != "" {
			s.CloseSharing()
		}
		if s.Devices == nil {
			s.Devices = map[string]state.SyncDevice{}
		}
		for id, current := range s.Devices {
			if current.PeerGroup == "" && current.Origin == desktopOrigin {
				delete(s.Devices, id)
				s.ForgetDeviceReapproval(id)
				s.AuthorizationVersion++
				continue
			}
			if current.PeerGroup != "" && (current.PeerGroup != groupID || current.ShareEpoch != grants[id].ShareEpoch) {
				delete(s.Devices, id)
				s.AuthorizationVersion++
				purge = append(purge, current)
			}
		}
		if hostPublic != "" {
			s.HostPublicKey = hostPublic
		}
		s.PeerEnabled, s.PeerGroupID, s.PeerName = g.disk.Enabled, groupID, g.disk.Name
		for id, device := range grants {
			if _, exists := s.Devices[id]; !exists {
				device.ApprovedAt = state.Now()
				s.SetDeviceGrant(device)
			}
		}
		return nil
	})
	if err == nil {
		for _, former := range purge {
			h.clearGroupPeerCache(g.ledgers[former.PeerGroup], former)
		}
	}
	return err
}

func (h *Host) clearGroupPeerCache(ledger *membership.Ledger, former state.SyncDevice) {
	if ledger == nil {
		return
	}
	h.desktopCacheMu.Lock()
	defer h.desktopCacheMu.Unlock()
	for id, r := range ledger.ByID {
		if r.Member == nil || r.Member.ID != h.group.disk.Environment {
			continue
		}
		profile := digest([]byte(cacheProfile(ledger, id, former.ShareEpoch)))
		directory := filepath.Join(h.DataDir, "device-cache", profile, former.PeerEnvironment)
		if peerclient.DeleteCache(directory, directory, "") == nil {
			_ = h.vault.Delete("sync-desktop-cache:" + profile + ":" + former.PeerEnvironment)
		}
	}
}

func (h *Host) installLedgerLocked(ledger *membership.Ledger, join bool) error {
	g := &h.group
	previous := g.ledgers[ledger.ID]
	if !join && previous != nil && len(ledger.Records) == len(previous.Records) {
		return nil
	}
	disk := g.disk
	disk.Journals = make(map[string][]membership.Record, len(g.disk.Journals)+1)
	for id, records := range g.disk.Journals {
		disk.Journals[id] = records
	}
	disk.Journals[ledger.ID] = ledger.Records
	if join {
		disk.Current = ledger.ID
	}
	if err := h.saveGroupLocked(disk); err != nil {
		return err
	}
	g.ledgers[ledger.ID] = ledger
	return h.projectGroupLocked()
}

func (h *Host) selfMemberLocked() (membership.Member, ed25519.PrivateKey, error) {
	disk := &h.group.disk
	hostKey, err := h.hostKey(disk.Environment, false)
	if err != nil {
		return membership.Member{}, nil, err
	}
	key, err := h.desktopDeviceKey("lan-group:" + disk.Environment)
	if err != nil {
		return membership.Member{}, nil, err
	}
	member := membership.Member{ID: disk.Environment, Name: disk.Name, Route: h.groupLANRoute(),
		HostKey:   encoding.EncodeToString(hostKey.Public().(ed25519.PublicKey)),
		ClientKey: encoding.EncodeToString(key.Public().(ed25519.PublicKey))}
	if !member.Valid() {
		return membership.Member{}, nil, errors.New("lan_https_unavailable")
	}
	return member, hostKey, nil
}

func (h *Host) groupStatus(w http.ResponseWriter, _ *http.Request) {
	g := &h.group
	g.mu.Lock()
	defer g.mu.Unlock()
	h.mu.Lock()
	route, localAddress := h.LANURL, h.lanBind
	h.mu.Unlock()
	peers := []groupPeer{}
	if active := g.active(); active != nil {
		for id, grant := range active.Active {
			if id == g.disk.Environment {
				continue
			}
			member := *active.ByID[grant].Member
			reachable := g.reachable[grant]
			if name := g.peerNames[grant]; name != "" {
				member.Name = name
			}
			profile := cacheProfile(active, active.Active[g.disk.Environment], grant)
			online := time.Since(reachable.at) < 9*time.Second || h.groupStreams.online(id, profile)
			if address := g.disk.Addresses[id]; address != "" {
				member.Route = address
			} else if route := g.verifiedRoutes[grant]; route != "" {
				member.Route = route
			} else if reachable.route != "" {
				member.Route = reachable.route
			}
			peers = append(peers, groupPeer{Member: member, Profile: profile, Online: online, Migration: reachable.migration})
		}
	}
	slices.SortFunc(peers, func(a, b groupPeer) int { return strings.Compare(a.ID, b.ID) })
	result := map[string]any{"enabled": g.disk.Enabled, "environmentId": g.disk.Environment,
		"name": g.disk.Name, "route": route, "localAddress": localAddress, "members": peers}
	if window := g.window; window != nil && time.Now().Before(window.expires) && window.pending != "" {
		if attempt := window.attempts[window.pending]; attempt != nil && attempt.status == "waiting" {
			result["incoming"] = map[string]any{"id": attempt.id, "member": attempt.peer, "members": attempt.joining}
		}
	}
	if outgoing := g.outgoing; outgoing != nil {
		result["outgoing"] = map[string]any{"name": outgoing.peer.Name, "status": outgoing.status}
	}
	writeJSON(w, 200, result)
}

func (h *Host) setGroupEnabled(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Enabled *bool  `json:"enabled"`
		Name    string `json:"name,omitempty"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || len(input.Name) > 80 || strings.ContainsAny(input.Name, "\x00\r\n") ||
		(input.Enabled == nil && strings.TrimSpace(input.Name) == "") {
		writeError(w, 400, "invalid_request")
		return
	}
	if err := h.InitGroup(); err != nil {
		commandError(w, err)
		return
	}
	if input.Enabled != nil && *input.Enabled {
		if err := h.ensureGroupLAN(); err != nil {
			writeError(w, 409, "lan_https_unavailable")
			return
		}
	}
	err = func() error {
		g := &h.group
		g.mu.Lock()
		defer g.mu.Unlock()
		disk := g.disk
		if input.Enabled != nil && !*input.Enabled && disk.Enabled {
			if active := g.active(); active != nil {
				if err := h.revokeMemberLocked(active, disk.Environment); err != nil {
					return err
				}
				disk = g.disk
			}
			g.window, g.outgoing = nil, nil
			clear(g.decided)
		}
		if input.Enabled != nil {
			disk.Enabled = *input.Enabled
		}
		if name := strings.TrimSpace(input.Name); name != "" {
			disk.Name = name
		}
		if err := h.saveGroupLocked(disk); err != nil {
			return err
		}
		return h.projectGroupLocked()
	}()
	if err != nil {
		commandError(w, err)
		return
	}
	h.groupStatus(w, r)
}

func (h *Host) removeGroupMember(w http.ResponseWriter, r *http.Request) {
	err := func() error {
		h.group.mu.Lock()
		defer h.group.mu.Unlock()
		return h.revokeMemberLocked(h.group.active(), r.PathValue("id"))
	}()
	if err != nil {
		commandError(w, err)
		return
	}
	h.groupStatus(w, r)
}

func (h *Host) revokeMemberLocked(active *membership.Ledger, target string) error {
	if active == nil || active.Active[target] == "" {
		return state.ErrSyncForbidden
	}
	self := h.group.disk.Environment
	key, err := h.hostKey(self, false)
	if err != nil {
		return err
	}
	updated, err := active.Append(active.Remove(self, target, key))
	if err != nil {
		return err
	}
	return h.installLedgerLocked(updated, false)
}

func (h *Host) changeGroupAddress(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Address string `json:"address"`
	}
	raw, err := body(w, r)
	if err != nil || decode(raw, &input) != nil || membership.Route(input.Address) == "" {
		writeError(w, 400, "invalid_lan_address")
		return
	}
	g := &h.group
	id := r.PathValue("id")
	err = func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		if active := g.active(); active == nil || active.Active[id] == "" || id == g.disk.Environment {
			return state.ErrSyncForbidden
		}
		disk := g.disk
		disk.Addresses = make(map[string]string, len(g.disk.Addresses)+1)
		for key, route := range g.disk.Addresses {
			disk.Addresses[key] = route
		}
		disk.Addresses[id] = membership.Route(input.Address)
		return h.saveGroupLocked(disk)
	}()
	if err != nil {
		commandError(w, err)
		return
	}
	h.groupStatus(w, r)
}

func localPeerRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	local, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return r.TLS != nil && err == nil && ok && !local.IP.IsUnspecified() &&
		lanSource(localLANNetworks(), local.IP, net.ParseIP(host)) != nil
}

func privateLANIP(ip net.IP) bool {
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()
}

func (h *Host) RunGroup(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	defer h.groupStreams.stop()
	for ctx.Err() == nil {
		h.refreshGroupLAN()
		h.refreshGroupStreams(ctx)
		h.syncGroupPeers(ctx)
		h.pollGroupPair(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-h.group.peerSyncWake:
		}
	}
}

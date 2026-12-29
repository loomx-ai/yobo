package devicesync

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestLANGroupRemembersChangedPeerAddress(t *testing.T) {
	const oldAddress, newAddress, wrongAddress = "192.0.2.10:8443", "192.0.2.20:8443", "192.0.2.30:8443"
	target, roaming := newFixture(t), newFixture(t)
	for _, f := range []fixture{target, roaming} {
		f.host.exec = groupTestExecution{f.host.exec}
	}
	stable := httptest.NewTLSServer(target.remote)
	t.Cleanup(stable.Close)
	listener := httptest.NewTLSServer(roaming.remote)
	t.Cleanup(listener.Close)
	target.host.SetLANURL(stable.URL)
	roaming.host.SetLANURL("https://" + oldAddress)

	configureDial := func(h *Host, addresses ...string) {
		transport := h.groupLAN.Transport.(*http.Transport)
		transport.CloseIdleConnections()
		transport.DialContext = func(ctx context.Context, network, dialAddress string) (net.Conn, error) {
			switch {
			case slices.Contains(addresses, dialAddress):
				dialAddress = strings.TrimPrefix(listener.URL, "https://")
			case dialAddress == wrongAddress:
				dialAddress = strings.TrimPrefix(stable.URL, "https://")
			default:
				return nil, &net.DNSError{Name: dialAddress, IsNotFound: true}
			}
			return (&net.Dialer{}).DialContext(ctx, network, dialAddress)
		}
	}
	configureDial(target.host, oldAddress)
	for _, f := range []fixture{target, roaming} {
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), http.StatusOK)
	}
	window := groupLocal(t, target, "POST", "/pairing", nil)
	wantStatus(t, window, http.StatusOK)
	pair := parseResponse[struct{ Code, Address string }](t, window)
	wantStatus(t, groupLocal(t, roaming, "POST", "/join", pair), http.StatusOK)
	requestID := target.host.group.window.pending
	wantStatus(t, groupLocal(t, target, "POST", "/decision", map[string]any{"id": requestID, "approve": true}), http.StatusOK)
	roaming.host.pollGroupPair(t.Context())

	peer := func(f fixture) groupPeer {
		t.Helper()
		status := parseResponse[struct{ Members []groupPeer }](t, groupLocal(t, f, "GET", "", nil))
		if len(status.Members) != 1 {
			t.Fatalf("group has %d peers, want 1", len(status.Members))
		}
		return status.Members[0]
	}
	requestPeer := func(f fixture, path string) *httptest.ResponseRecorder {
		t.Helper()
		member := peer(f)
		request := httptest.NewRequest("GET", "/v1/device-sync/client/environments/"+member.ID+"/sync/v1/"+path, nil)
		request.Header.Set("X-Yobo-Profile", member.Profile)
		request.Header.Set("X-Yobo-Host-Key", member.HostKey)
		return call(f.local, request)
	}
	assertRoute := func(f fixture, address string) {
		t.Helper()
		if actual := peer(f).Route; actual != "https://"+address {
			t.Fatalf("peer route = %q, want https://%s", actual, address)
		}
	}

	wantStatus(t, requestPeer(roaming, "descriptor?challenge="+state.ID()), http.StatusOK)
	target.host.syncGroupPeers(t.Context())
	assertRoute(target, oldAddress)
	configureDial(target.host, newAddress)
	roaming.host.SetLANURL("https://" + newAddress)
	wantStatus(t, requestPeer(roaming, "descriptor?challenge="+state.ID()), http.StatusOK)
	// A delayed advertisement for the saved address arrives before the reverse probe.
	roaming.host.SetLANURL("https://" + oldAddress)
	wantStatus(t, requestPeer(roaming, "descriptor?challenge="+state.ID()), http.StatusOK)
	roaming.host.SetLANURL("https://" + newAddress)
	target.host.syncGroupPeers(t.Context())
	assertRoute(target, newAddress)
	wantStatus(t, requestPeer(target, "shell"), http.StatusOK)

	configureDial(target.host, newAddress, oldAddress)
	roaming.host.SetLANURL("https://" + oldAddress)
	wantStatus(t, requestPeer(roaming, "descriptor?challenge="+state.ID()), http.StatusOK)
	roaming.host.SetLANURL("https://" + newAddress)
	target.host.syncGroupPeers(t.Context())
	assertRoute(target, newAddress)

	roaming.host.SetLANURL("https://" + wrongAddress)
	wantStatus(t, requestPeer(roaming, "descriptor?challenge="+state.ID()), http.StatusOK)
	assertRoute(target, newAddress)
	target.host.syncGroupPeers(t.Context())
	assertRoute(target, newAddress)
	wantStatus(t, requestPeer(target, "shell"), http.StatusOK)

	restarted := New(t.Context(), target.store, target.host.vault, target.host.exec)
	restarted.DataDir = target.dir
	restarted.SetLANURL(stable.URL)
	if err := restarted.InitGroup(); err != nil {
		t.Fatal(err)
	}
	configureDial(restarted, newAddress)
	target.host = restarted
	target.local = http.NewServeMux()
	restarted.RegisterLocal(target.local)
	assertRoute(target, newAddress)
	wantStatus(t, requestPeer(target, "shell"), http.StatusOK)
}

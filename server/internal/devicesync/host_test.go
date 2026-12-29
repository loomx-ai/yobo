package devicesync

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

type testDevice struct {
	id     string
	key    ed25519.PrivateKey
	origin string
}

type liveFixture struct {
	Execution
	sequence int64
}

func (f liveFixture) CaptureSyncLive([]string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	return f.sequence, []state.Run{{ID: "live", ConversationID: "talk", BotID: "bot", Status: "running", AttemptEpoch: "attempt"}},
		map[string]chat.ReplyWindow{"live": {Text: "the last half sentence", Position: chat.StreamPosition{ID: "reply"}}},
		map[string][]chat.ProgressStep{"live": {{ID: "step", Kind: "checking", Status: "running"}}}
}

func newTestDevice() testDevice {
	public, key, _ := ed25519.GenerateKey(nil)
	return testDevice{digest(public), key, "https://device.test"}
}

func (d testDevice) request(method, path, environment string, body any) *http.Request {
	raw := []byte(nil)
	if body != nil {
		if value, ok := body.([]byte); ok {
			raw = value
		} else {
			raw, _ = json.Marshal(body)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Origin", d.origin)
	req.Header.Set("X-Yobo-Device", d.id)
	date, nonce := strconv.FormatInt(time.Now().Unix(), 10), state.ID()
	req.Header.Set("X-Yobo-Time", date)
	req.Header.Set("X-Yobo-Nonce", nonce)
	message := strings.Join([]string{"yobo-sync/1", environment, d.id, d.origin, method, path, digest(raw), date, nonce}, "\n")
	req.Header.Set("X-Yobo-Proof", encoding.EncodeToString(ed25519.Sign(d.key, []byte(message))))
	return req
}

type fixture struct {
	store       *state.Store
	host        *Host
	remote      http.Handler
	local       *http.ServeMux
	dir         string
	environment string
	epoch       string
}

func newFixture(t testing.TB) fixture {
	t.Helper()
	return newFixtureWithSources(t, eventtasks.Sources{})
}

func newFixtureWithSources(t testing.TB, sources eventtasks.Sources) fixture {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	s, err := state.Open(dir, func() state.State {
		return state.State{Bots: []bots.Bot{{ID: "bot", Name: "Same Bot", Engine: "codex"}, {ID: "private", Name: "Private"}},
			Conversations: []chat.Conversation{{ID: "talk", BotID: "bot", Workdir: dir}, {ID: "secret", BotID: "private", Workdir: dir}},
			Messages: []chat.Message{{ID: "first", ConversationID: "talk", Role: "assistant", Text: "hello", Created: state.Now()},
				{ID: "secret-msg", ConversationID: "secret", Role: "assistant", Text: "private text", Created: state.Now()}},
			Settings: settings.Settings{Workdir: dir}}
	}, func(*state.State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	exec := execution.New(t.Context(), dir, s, nil, nil, sources)
	runtimes := engine.NewRuntimes(dir)
	t.Cleanup(runtimes.Close)
	engines, err := engine.New(t.Context(), dir, runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(engines.Close)
	h := New(t.Context(), s, secretstest.NewStore(), exec)
	h.DataDir = dir
	h.Bots = &botconfig.Commands{Store: s, Engines: engines, Introduce: func(st *state.State, b bots.Bot) chat.Conversation { return *st.EnsureBotConversation(b.ID) }, Wake: func() {}}
	local := http.NewServeMux()
	h.RegisterLocal(local)
	result := call(local, httptest.NewRequest("POST", "/v1/device-sync/sharing", strings.NewReader(`{"enabled":true,"name":"A","bots":["bot"]}`)))
	wantStatus(t, result, 200)
	st, _ := s.Snapshot()
	return fixture{s, h, h.RemoteHandler(), local, dir, st.Sync.EnvironmentID, st.Sync.DataEpoch}
}

func call(handler http.Handler, request *http.Request) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	handler.ServeHTTP(out, request)
	return out
}

func wantStatus(t testing.TB, response *httptest.ResponseRecorder, status int) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("HTTP %d, want %d: %s", response.Code, status, response.Body)
	}
}

func parseResponse[T any](t *testing.T, response *httptest.ResponseRecorder) T {
	t.Helper()
	var value T
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err, response.Body.String())
	}
	return value
}

func (f fixture) addDevice(t testing.TB, d testDevice, permissions []string, env ...string) {
	t.Helper()
	err := f.store.Update("test.device", "", "", func(st *state.State) error {
		if st.Sync.Devices == nil {
			st.Sync.Devices = map[string]state.SyncDevice{}
		}
		st.Sync.SetDeviceGrant(state.SyncDevice{ID: d.id, PublicKey: encoding.EncodeToString(d.key.Public().(ed25519.PublicKey)),
			Origin: d.origin, ShareEpoch: st.Sync.ShareEpoch, Bots: map[string][]string{"bot": permissions}, Environment: env})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPairedQuestionSelectionAndExecutionPause(t *testing.T) {
	f := newFixture(t)
	viewer, sender := newTestDevice(), newTestDevice()
	f.addDevice(t, viewer, []string{state.SyncView})
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	if err := f.store.Update("test.questions", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages,
			chat.Message{ID: "question", ConversationID: "talk", Role: "assistant", Question: &chat.Question{Text: "Which option?"}, Created: state.Now()},
			chat.Message{ID: "private-question", ConversationID: "secret", Role: "assistant", Question: &chat.Question{Text: "Private question?"}, Created: state.Now()},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send := func(d testDevice, cmd command) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	selection := envelope(t, f, "question.select", "question", struct{}{})
	wantStatus(t, send(viewer, selection), 403)
	wantStatus(t, send(sender, envelope(t, f, "question.select", "private-question", struct{}{})), 403)
	wantStatus(t, send(sender, selection), 200)
	wantStatus(t, send(sender, selection), 200)
	st, _ := f.store.Snapshot()
	if q := st.Message("question").Question; q.PresentedAt == "" || q.Answer != "" {
		t.Fatalf("the host did not present the selected question: %+v", q)
	}
	if err := f.store.Update("test.pause", "talk", "", func(st *state.State) error {
		st.EnvironmentHold = "Private host diagnostics"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if pause := f.detail(t, viewer)["executionPaused"]; string(pause) != "true" {
		t.Fatalf("execution pause was not projected: %s", pause)
	}
}

func (f fixture) detail(t *testing.T, d testDevice) map[string]json.RawMessage {
	t.Helper()
	response := call(f.remote, d.request("GET", "/sync/v1/conversations/talk", f.environment, nil))
	wantStatus(t, response, 200)
	return parseResponse[map[string]json.RawMessage](t, response)
}

func envelope(t *testing.T, f fixture, commandType, target string, value any) command {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return command{state.ID(), f.environment, f.epoch, commandType, target, raw}
}

func TestLANAddressesIncludeGlobalUnicastOnLocalInterfaces(t *testing.T) {
	var interfaces []net.Addr
	for _, cidr := range []string{"fd00:1::2/64", "127.0.0.1/8", "192.168.1.2/24", "169.254.1.2/16", "203.0.113.2/24", "fe80::1/64", "2001:db8::2/64"} {
		ip, network, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		interfaces = append(interfaces, &net.IPNet{IP: ip, Mask: network.Mask})
	}
	want := []string{"127.0.0.1", "192.168.1.2", "169.254.1.2", "203.0.113.2", "fd00:1::2", "2001:db8::2"}
	if got := lanAddresses(interfaces); !slices.Equal(got, want) {
		t.Fatalf("LAN addresses = %v, want %v", got, want)
	}
}

func TestLANSourceRequiresOnLinkPeerOnBoundAdapter(t *testing.T) {
	ip, subnet, _ := net.ParseCIDR("203.0.113.2/24")
	other, private, _ := net.ParseCIDR("192.168.1.2/24")
	networks := []net.Addr{&net.IPNet{IP: ip, Mask: subnet.Mask}, &net.IPNet{IP: other, Mask: private.Mask}}
	if got := lanSource(networks, ip, net.ParseIP("203.0.113.45")); !ip.Equal(got) {
		t.Fatalf("on-link peer source = %v", got)
	}
	for _, address := range []string{"198.51.100.2", "192.168.1.3", "127.0.0.1"} {
		if got := lanSource(networks, ip, net.ParseIP(address)); got != nil {
			t.Errorf("accepted off-link address %s via %v", address, got)
		}
	}
}

func configureTestLAN(t *testing.T, h *Host) lanConfig {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	config := lanConfig{Address: "127.0.0.1", Port: port}
	if err := h.configureLAN(config); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.StopLAN)
	return config
}

func TestLANListenerOnlyServesDesktopSync(t *testing.T) {
	f, browser, desktop := newFixture(t), newTestDevice(), newTestDevice()
	desktop.origin = desktopOrigin
	f.addDevice(t, browser, []string{state.SyncView})
	f.addDevice(t, desktop, []string{state.SyncView})
	handler := f.host.lanHandler()
	for _, path := range []string{"/", "/devices.html", "/device-sync-sw.js", "/device-sync.webmanifest"} {
		wantStatus(t, call(handler, httptest.NewRequest("GET", path, nil)), http.StatusNotFound)
	}
	wantStatus(t, call(handler, browser.request("GET", "/sync/v1/shell", f.environment, nil)), http.StatusForbidden)
	wantStatus(t, call(handler, desktop.request("GET", "/sync/v1/shell", f.environment, nil)), http.StatusOK)
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/browser/devices/"+browser.id, nil)), http.StatusNotFound)
}

func TestAutomaticLANListenerFallsBackToAnAvailablePort(t *testing.T) {
	f := newFixture(t)
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	port := occupied.Addr().(*net.TCPAddr).Port
	if err := f.host.configureLAN(lanConfig{Address: "127.0.0.1", Name: "fixture.local", Port: port, adapter: "loopback"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.host.StopLAN)
	got := f.host.savedLAN().Port
	if got < 1024 || got == port || f.host.LANURL != "https://fixture.local:"+strconv.Itoa(got) {
		t.Fatalf("wanted a different port recorded in the LAN URL and saved configuration, got %d and %s", got, f.host.LANURL)
	}
	status := call(f.local, httptest.NewRequest("GET", "/v1/device-sync/group", nil))
	wantStatus(t, status, http.StatusOK)
	if address := parseResponse[struct{ LocalAddress string }](t, status).LocalAddress; address != net.JoinHostPort("127.0.0.1", strconv.Itoa(got)) {
		t.Fatalf("local address = %q", address)
	}
}

func TestPairingRequiresHTTPSCheckAndConsumesSecret(t *testing.T) {
	f := newFixture(t)
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil)), 409)
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil)), 409)
	configureTestLAN(t, f.host)
	check := parseResponse[map[string]string](t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil)))
	req := httptest.NewRequest("POST", f.host.LANURL+"/sync/v1/https-check", jsonRequest(t, check))
	req.Header.Set("Origin", f.host.LANURL)
	wantStatus(t, call(f.remote, req), 200)
	pair := parseResponse[map[string]string](t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil)))
	d := newTestDevice()
	request := func() *http.Request {
		return d.request("POST", "/sync/v1/pair", f.environment, map[string]string{"secret": pair["secret"], "expectedDataEpoch": f.epoch,
			"name": "phone", "publicKey": encoding.EncodeToString(d.key.Public().(ed25519.PublicKey))})
	}
	wantStatus(t, call(f.remote, request()), 202)
	wantStatus(t, call(f.remote, request()), 403)
	checkDenied := func(req *http.Request, code string) {
		t.Helper()
		denied := call(f.remote, req)
		wantStatus(t, denied, 403)
		if got := parseResponse[map[string]string](t, denied); len(got) != 1 || got["error"] != code {
			t.Fatalf("denial = %v, want only %s", got, code)
		}
	}
	checkDenied(d.request("GET", "/sync/v1/shell", f.environment, nil), "device_approval_pending")
	checkDenied(d.request("GET", "/sync/v1/conversations/talk", f.environment, nil), "access_revoked")
	wrongProof := newTestDevice()
	wrongProof.id = d.id
	checkDenied(wrongProof.request("GET", "/sync/v1/shell", f.environment, nil), "access_revoked")
	body := `{"bots":{"bot":["view"]},"environmentPermissions":[]}`
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+d.id, strings.NewReader(body))), 200)
	wantStatus(t, call(f.remote, d.request("GET", "/sync/v1/shell", f.environment, nil)), 200)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+d.id, nil)), 200)
	checkDenied(d.request("GET", "/sync/v1/shell", f.environment, nil), "access_revoked")
	checkDenied(d.request("GET", "/sync/v1/conversations/talk", f.environment, nil), "access_revoked")
}

func TestShellPaginatesAuthorizedBotsAndReplaysChangesFromFirstPage(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	if err := f.store.Update("test.bots", "", "", func(st *state.State) error {
		for i := range 36 {
			id := fmt.Sprintf("shared-%02d", i)
			st.Bots = append(st.Bots, bots.Bot{ID: id, Name: id})
			st.Sync.SharedBots = append(st.Sync.SharedBots, id)
			st.Sync.Devices[d.id].Bots[id] = []string{state.SyncView}
		}
		for i := range 40 {
			id := fmt.Sprintf("private-%02d", i)
			st.Bots = append(st.Bots, bots.Bot{ID: id, Name: id})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type page struct {
		Bots      []state.SyncObject
		Cursor    json.RawMessage
		NextAfter string
	}
	read := func(path string) page {
		t.Helper()
		response := call(f.remote, d.request("GET", path, f.environment, nil))
		wantStatus(t, response, 200)
		return parseResponse[page](t, response)
	}
	first := read("/sync/v1/shell")
	if len(first.Bots) != 30 || first.NextAfter != "shared-28" || first.Bots[0].ID != "bot" {
		t.Fatalf("unexpected first page: %d rows, next %q", len(first.Bots), first.NextAfter)
	}
	if err := f.store.Update("test.rename_bot", "", "", func(st *state.State) error {
		st.Bot("bot").Name = "Renamed between pages"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	last := read("/sync/v1/shell?after=" + first.NextAfter)
	if len(last.Bots) != 7 || last.NextAfter != "" || last.Bots[0].ID != "shared-29" || last.Bots[6].ID != "shared-35" {
		t.Fatalf("unexpected last page: %d rows, next %q", len(last.Bots), last.NextAfter)
	}
	for _, row := range append(first.Bots, last.Bots...) {
		if strings.HasPrefix(row.ID, "private") {
			t.Fatalf("private Bot appeared in the shell: %s", row.ID)
		}
	}
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	scanner := streamScanner(t, server, f, d, streamPath(t, f, d, first.Cursor, false))
	commit := streamFrame(t, scanner, "commit")
	if !bytes.Contains(commit, []byte("Renamed between pages")) {
		t.Fatalf("rename was lost between pages: %s", commit)
	}
	resumed := streamScanner(t, server, f, d, streamPath(t, f, d, last.Cursor, false))
	streamFrame(t, resumed, "heartbeat")
}

func TestLANCertificateRenewalKeepsTrustAndHostIdentity(t *testing.T) {
	f := newFixture(t)
	config := configureTestLAN(t, f.host)
	root := f.host.lanCA
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(root)) {
		t.Fatal("invalid CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	get := func(path string) *http.Response {
		t.Helper()
		res, err := client.Get(f.host.LANURL + path)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	path := "/sync/v1/descriptor?challenge=" + state.ID()
	var first, second descriptor
	if err := responseJSON(get(path), &first); err != nil || first.EnvironmentID != f.environment {
		t.Fatal(first, err)
	}
	local := get("/v1/state")
	_ = local.Body.Close()
	if local.StatusCode != 404 {
		t.Fatal("local API exposed on LAN")
	}
	oldSerial := f.host.lanCertificate.Load().Leaf.SerialNumber
	if err := f.host.configureLAN(config); err != nil {
		t.Fatal(err)
	}
	transport.CloseIdleConnections()
	if err := responseJSON(get(path), &second); err != nil || first.PublicKey != second.PublicKey ||
		f.host.lanCA != root || oldSerial.Cmp(f.host.lanCertificate.Load().Leaf.SerialNumber) == 0 {
		t.Fatal("TLS renewal replaced trust or kept the old leaf", err)
	}
}

func TestLANPairingChecksTheServedCertificateAndDropsOldChallenges(t *testing.T) {
	f := newFixture(t)
	config := configureTestLAN(t, f.host)
	route := f.host.LANURL
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(f.host.lanCA)) {
		t.Fatal("invalid CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ClientSessionCache: tls.NewLRUClientSessionCache(1)}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	start := func() *httptest.ResponseRecorder {
		return call(f.local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil))
	}
	inspectCertificate := func() *tls.ConnectionState {
		t.Helper()
		res, err := client.Get(route + "/sync/v1/descriptor?challenge=" + state.ID())
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Fatal(err)
		}
		return res.TLS
	}
	finish := func(check map[string]string, authority string) int {
		t.Helper()
		req, err := http.NewRequest("POST", route+"/sync/v1/https-check", jsonRequest(t, check))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = authority
		req.Header.Set("Origin", "https://"+authority)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if _, err := io.Copy(io.Discard, res.Body); err != nil {
			t.Fatal(err)
		}
		return res.StatusCode
	}
	stale := parseResponse[map[string]string](t, start())
	root, key, err := f.host.lanRoot(f.environment)
	if err != nil {
		t.Fatal(err)
	}
	certificate := f.host.lanCertificate.Load()
	serveWith := func(change func(*x509.Certificate)) {
		t.Helper()
		leaf := *certificate.Leaf
		change(&leaf)
		der, err := x509.CreateCertificate(rand.Reader, &leaf, root, leaf.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		f.host.lanCertificate.Store(&tls.Certificate{Certificate: [][]byte{der, root.Raw}, PrivateKey: certificate.PrivateKey})
	}
	assertFailure := func(code string) {
		t.Helper()
		response := start()
		wantStatus(t, response, http.StatusConflict)
		if got := parseResponse[map[string]string](t, response); got["error"] != code || got["check"] != "" {
			t.Fatalf("wanted %s and no challenge, got %v", code, got)
		}
	}
	serveWith(func(leaf *x509.Certificate) { leaf.IPAddresses = []net.IP{net.ParseIP("127.0.0.2")} })
	assertFailure("lan_certificate_name_mismatch")
	serveWith(func(leaf *x509.Certificate) {
		leaf.NotBefore, leaf.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(-time.Minute)
	})
	assertFailure("lan_certificate_invalid_dates")
	if err := f.host.configureLAN(config); err != nil {
		t.Fatal(err)
	}
	authority := strings.TrimPrefix(route, "https://")
	if got := finish(stale, authority); got != http.StatusForbidden {
		t.Fatalf("expired challenge accepted after renewal: %d", got)
	}
	beforeRenewal := parseResponse[map[string]string](t, start())
	oldTLS := inspectCertificate()
	if err := f.host.configureLAN(config); err != nil {
		t.Fatal(err)
	}
	newTLS := inspectCertificate()
	if newTLS.DidResume || oldTLS.PeerCertificates[0].Equal(newTLS.PeerCertificates[0]) {
		t.Fatal("phone reused the previous TLS handshake after renewal")
	}
	if got := finish(beforeRenewal, authority); got != http.StatusForbidden {
		t.Fatalf("challenge accepted after renewal: %d", got)
	}
	current := parseResponse[map[string]string](t, start())
	if got := finish(current, "localhost:"+strconv.Itoa(config.Port)); got != http.StatusForbidden {
		t.Fatalf("alternate origin accepted: %d", got)
	}
	if got := finish(current, authority); got != http.StatusOK {
		t.Fatalf("normal TLS verification failed after renewal: %d", got)
	}
	wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil)), http.StatusOK)
}

func TestLANOlderProbeCannotReplaceNewerChallenge(t *testing.T) {
	f := newFixture(t)
	firstProbe := make(chan struct{})
	finishFirstProbe := make(chan struct{})
	var requests atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(firstProbe)
			select {
			case <-finishFirstProbe:
			case <-r.Context().Done():
				return
			}
		}
		f.remote.ServeHTTP(w, r)
	}))
	defer listener.Close()
	f.host.LANURL = listener.URL
	f.host.lanCA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: listener.Certificate().Raw}))
	start := func() *httptest.ResponseRecorder {
		return call(f.local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil))
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- start() }()
	defer func() {
		select {
		case <-finishFirstProbe:
		default:
			close(finishFirstProbe)
		}
	}()
	select {
	case <-firstProbe:
	case <-time.After(3 * time.Second):
		t.Fatal("first TLS probe did not reach the listener")
	}
	second := start()
	wantStatus(t, second, http.StatusOK)
	close(finishFirstProbe)
	older := <-first
	wantStatus(t, older, http.StatusConflict)
	if got := parseResponse[map[string]string](t, older); got["error"] != "lan_https_changed" || got["check"] != "" {
		t.Fatalf("older probe issued a challenge: %v", got)
	}
	check := parseResponse[map[string]string](t, second)["check"]
	request, err := http.NewRequest("POST", listener.URL+"/sync/v1/https-check", strings.NewReader(`{"check":"`+check+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", listener.URL)
	response, err := listener.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("newer challenge was lost: %d", response.StatusCode)
	}
}

func TestLANRejectsPreviouslyApprovedAccountDevice(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend})
	if err := f.store.Update("test.account", "", "", func(st *state.State) error {
		st.Sync.OwnerSubject, st.Sync.OwnerSession = "issuer|owner-a", "host-session"
		device := st.Sync.Devices[d.id]
		device.Subject, device.Session = "issuer|owner-a", "phone-session"
		st.Sync.Devices[d.id] = device
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := "/sync/v1/shell"
	wantStatus(t, call(f.remote, d.request("GET", path, f.environment, nil)), 403)
	req := d.request("GET", path, f.environment, nil)
	req.Header.Set("Authorization", "Bearer phone-access")
	wantStatus(t, call(f.remote, req), 403)
}

func TestCommandReceiptAndScope(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend})
	detail := f.detail(t, d)
	if bytes.Contains(detail["messages"], []byte("private text")) || bytes.Contains(detail["messages"], []byte(f.dir)) {
		t.Fatal("private data entered a remote projection")
	}
	wantStatus(t, call(f.remote, d.request("GET", "/sync/v1/conversations/secret", f.environment, nil)), 403)
	args := map[string]any{"text": "first command", "workspaceRef": detail["workspaceRef"]}
	cmd := envelope(t, f, "message.send", "talk", args)
	invoke := func(c command) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, c))
	}
	first := invoke(cmd)
	wantStatus(t, first, 200)
	receipt := parseResponse[state.SyncReceipt](t, first)
	if receipt.CommandID != cmd.ID || receipt.MessageID == "" || receipt.RunID == "" || !receipt.StartedRun || receipt.CommittedCursor == 0 {
		t.Fatal(receipt)
	}
	retry := invoke(cmd)
	wantStatus(t, retry, 200)
	if retry.Body.String() != first.Body.String() {
		t.Fatal("replay changed receipt")
	}
	args["text"] = "different"
	cmd.Payload, _ = json.Marshal(args)
	wantStatus(t, invoke(cmd), 409)
	versioned := envelope(t, f, "message.send", "talk", map[string]any{"text": "old context", "workspaceRef": detail["workspaceRef"],
		"executionRevision": detail["executionRevision"]})
	wantStatus(t, invoke(versioned), 409)
	versioned.Epoch = state.ID()
	stale := invoke(versioned)
	wantStatus(t, stale, 409)
	if !strings.Contains(stale.Body.String(), "data_epoch_changed") {
		t.Fatal(stale.Body)
	}
	st, _ := f.store.Snapshot()
	if len(st.Messages) != 3 || len(st.Runs) != 1 {
		t.Fatal("unaccepted commands changed state")
	}
	status := call(f.local, httptest.NewRequest("GET", "/v1/device-sync", nil))
	wantStatus(t, status, 200)
	readback := parseResponse[struct {
		Diagnostics map[string]uint64 `json:"diagnostics"`
	}](t, status)
	if readback.Diagnostics["commandReplays"] != 1 || readback.Diagnostics["commandConflicts"] != 1 {
		t.Fatalf("unexpected command counters: %v", readback.Diagnostics)
	}
}

func TestHistoryFindsOlderMessageInAuthorizedConversation(t *testing.T) {
	f, d, withFiles := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	f.addDevice(t, withFiles, []string{state.SyncView, state.SyncFiles})
	file, local, err := workspace.WriteAttachment(filepath.Join(f.dir, "files"), state.ID(), "old.txt", strings.NewReader("old attachment"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Update("test.history", "talk", "", func(st *state.State) error {
		file.ConversationID = "talk"
		st.Files = append(st.Files, state.StoredFile{File: file, LocalPath: local})
		st.Message("first").Files = []string{file.ID}
		for i := range 60 {
			st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: "talk", Role: "assistant",
				Text: "newer", Created: time.Now().Add(time.Duration(i+1) * time.Minute).UTC().Format(time.RFC3339Nano)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	latest := f.detail(t, d)
	if strings.Contains(string(latest["messages"]), `"id":"first"`) {
		t.Fatal("target must be outside the latest page")
	}
	history := func(query string) *httptest.ResponseRecorder {
		return call(f.remote, d.request("GET", "/sync/v1/conversations/talk/history"+query, f.environment, nil))
	}
	found := history("?at=first")
	wantStatus(t, found, 200)
	page := parseResponse[struct{ Messages []state.SyncObject }](t, found)
	if len(page.Messages) != 1 || page.Messages[0].ID != "first" {
		t.Fatalf("target page contains %s", found.Body)
	}
	if strings.Contains(found.Body.String(), "old.txt") {
		t.Fatal("view-only device received attachment metadata")
	}
	before := parseResponse[struct {
		Before string `json:"before"`
	}](t, call(f.remote, withFiles.request("GET", "/sync/v1/conversations/talk", f.environment, nil))).Before
	withAttachment := call(f.remote, withFiles.request("GET", "/sync/v1/conversations/talk/history?before="+before, f.environment, nil))
	wantStatus(t, withAttachment, 200)
	older := parseResponse[struct {
		Messages []state.SyncObject `json:"messages"`
		Files    []state.SyncObject `json:"files"`
	}](t, withAttachment)
	if !slices.ContainsFunc(older.Messages, func(row state.SyncObject) bool { return row.ID == "first" }) ||
		len(older.Files) != 1 || older.Files[0].ID != file.ID {
		t.Fatalf("old page lost its attachment: %s", withAttachment.Body)
	}
	download := call(f.remote, withFiles.request("GET", "/sync/v1/files/"+file.ID+"/versions/"+file.Checksum+"?conversation=talk", f.environment, nil))
	wantStatus(t, download, 200)
	if download.Body.String() != "old attachment" {
		t.Fatalf("downloaded attachment = %q", download.Body.String())
	}
	wantStatus(t, history("?at=secret-msg"), 403)
	wantStatus(t, history("?at=unknown"), 403)
	wantStatus(t, history("?at=first&before=anything"), 400)
}

func TestFieldAuthorityRejectsWholePatchAndCreatesPrivateBot(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncConfigure}, state.SyncCreate)
	detail := f.detail(t, d)
	invoke := func(c command) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, c))
	}
	args := map[string]any{"model": "updated-model", "approvalMode": "full", "expectedRevision": detail["executionRevision"]}
	wantStatus(t, invoke(envelope(t, f, "bot.patch", "bot", args)), 403)
	st, _ := f.store.Snapshot()
	if st.Bot("bot").Model != "" || st.Bot("bot").ApprovalMode != "" {
		t.Fatal("mixed request wrote unauthorized fields")
	}
	delete(args, "approvalMode")
	wantStatus(t, invoke(envelope(t, f, "bot.patch", "bot", args)), 200)
	result := invoke(envelope(t, f, "bot.create", "", map[string]string{"name": "New Bot"}))
	wantStatus(t, result, 200)
	receipt := parseResponse[state.SyncReceipt](t, result)
	st, _ = f.store.Snapshot()
	if st.Bot(receipt.BotID) == nil || st.Settings.DefaultEngine != "" || len(st.Sync.Devices[d.id].Bots[receipt.BotID]) != 1 ||
		st.MainConversation(receipt.BotID) == nil || receipt.ConversationID != st.MainConversation(receipt.BotID).ID {
		t.Fatalf("unexpected create: %+v", receipt)
	}
}

type modelCatalogFixture struct{ Execution }

func (modelCatalogFixture) Models(_ context.Context, name string) ([]engine.ModelOption, error) {
	return []engine.ModelOption{{ID: name + "-host-model", Label: "Host model"}}, nil
}

func (modelCatalogFixture) RuntimeInfos() []engine.RuntimeInfo {
	return []engine.RuntimeInfo{{Engine: "qoder", Status: "ready", Path: "/private/qoder"}}
}

func TestRemoteModelCatalogAndSelectionAreScopedToTheBot(t *testing.T) {
	f, configure, viewer := newFixture(t), newTestDevice(), newTestDevice()
	f.host.exec = modelCatalogFixture{f.host.exec}
	f.addDevice(t, configure, []string{state.SyncView, state.SyncConfigure})
	f.addDevice(t, viewer, []string{state.SyncView})
	catalog := func(device testDevice, conversation string) *httptest.ResponseRecorder {
		return call(f.remote, device.request("GET", "/sync/v1/conversations/"+conversation+"/models/qoder", f.environment, nil))
	}
	wantStatus(t, catalog(viewer, "talk"), 403)
	wantStatus(t, catalog(configure, "secret"), 403)
	response := catalog(configure, "talk")
	wantStatus(t, response, 200)
	if strings.Contains(response.Body.String(), "/private/") {
		t.Fatalf("catalog exposed local runtime metadata: %s", response.Body)
	}
	available := parseResponse[struct {
		Models   []engine.ModelOption `json:"models"`
		Runtimes map[string]string    `json:"runtimes"`
	}](t, response)
	if len(available.Models) != 1 || available.Models[0].ID != "qoder-host-model" || available.Runtimes["qoder"] != "ready" {
		t.Fatalf("unexpected host catalog: %+v", available)
	}
	selectModel := func(device testDevice, model string) *httptest.ResponseRecorder {
		args := map[string]any{"expectedEngine": "codex", "engine": "qoder", "model": model, "expectedConfigRevision": 1}
		cmd := envelope(t, f, "bot.model.set", "bot", args)
		return call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	wantStatus(t, selectModel(viewer, "qoder-host-model"), 403)
	wantStatus(t, selectModel(configure, "qoder-host-model"), 200)
	stale := selectModel(configure, "")
	wantStatus(t, stale, 409)
	if !strings.Contains(stale.Body.String(), "command_conflict") {
		t.Fatalf("wrong configuration conflict: %s", stale.Body)
	}
	st, _ := f.store.ReadOnly()
	if bot := st.Bot("bot"); bot.Engine != "qoder" || bot.Model != "qoder-host-model" {
		t.Fatalf("unexpected Bot model: %+v", bot)
	}
}

type unavailableModelCatalog struct{ Execution }

func (unavailableModelCatalog) Models(context.Context, string) ([]engine.ModelOption, error) {
	return nil, errors.New("native model catalog is unavailable")
}

func TestRemoteModelCatalogFailureIncludesRuntimeStatuses(t *testing.T) {
	f, configure := newFixture(t), newTestDevice()
	f.host.exec = unavailableModelCatalog{modelCatalogFixture{f.host.exec}}
	f.addDevice(t, configure, []string{state.SyncView, state.SyncConfigure})
	response := call(f.remote, configure.request("GET", "/sync/v1/conversations/talk/models/codex", f.environment, nil))
	wantStatus(t, response, 503)
	if strings.TrimSpace(response.Body.String()) != `{"current":{"runtimes":{"qoder":"ready"}},"error":"model_catalog_unavailable"}` {
		t.Fatalf("unexpected catalog error: %s", response.Body)
	}
}

func TestRemoteModelSelectionDoesNotQueryTheNativeCatalog(t *testing.T) {
	for _, tc := range []struct{ name, model, effort, tier string }{
		{"codex", "test-model", "high", "priority"},
		{"deepseek", "deepseek-v4-pro", "", ""},
		{"qoder", "model-one", "low", ""},
		{"antigravity", "gemini-4-hydrogen", "low", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, configure, viewer := newFixture(t), newTestDevice(), newTestDevice()
			f.host.exec = unavailableModelCatalog{f.host.exec}
			f.addDevice(t, configure, []string{state.SyncView, state.SyncConfigure})
			f.addDevice(t, viewer, []string{state.SyncView})
			if err := f.store.Update("fixture", "talk", "", func(st *state.State) error {
				st.Runs = append(st.Runs, state.Run{ID: "reply", BotID: "bot", ConversationID: "talk", Engine: "codex", Model: "original", Status: "running"})
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			selectModel := func(device testDevice) *httptest.ResponseRecorder {
				args := map[string]any{
					"expectedEngine": "codex", "engine": tc.name, "model": tc.model,
					"reasoningEffort": tc.effort, "serviceTier": tc.tier, "expectedConfigRevision": 1,
				}
				cmd := envelope(t, f, "bot.model.set", "bot", args)
				return call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd))
			}
			wantStatus(t, selectModel(viewer), 403)
			wantStatus(t, selectModel(configure), 200)
			wantStatus(t, selectModel(configure), 409)
			st, _ := f.store.ReadOnly()
			if r := st.Run("reply"); r.Status != "running" || r.Engine != "codex" || r.Model != "original" {
				t.Fatalf("remote selection affected the current reply: %+v", r)
			}
			if bot := st.Bot("bot"); bot.Engine != tc.name || bot.Model != tc.model || bot.ReasoningEffort != tc.effort || bot.ServiceTier != tc.tier {
				t.Fatalf("unexpected Bot configuration: %+v", bot)
			}
		})
	}
}

func TestApprovalRememberRequiresSeparatePermission(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncApprove})
	if err := f.store.Update("test.approval", "talk", "", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "awaiting", BotID: "bot", ConversationID: "talk", Workdir: f.dir, Status: "waiting_approval"})
		st.Approvals = append(st.Approvals, testFileApproval("awaiting", "frozen"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invoke := func(decision string, remember bool) *httptest.ResponseRecorder {
		cmd := envelope(t, f, "approval.decide", "approval", map[string]any{"decision": decision, "digest": "frozen", "remember": remember})
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	wantStatus(t, invoke("approved", true), 403)
	st, _ := f.store.Snapshot()
	if st.Approval("approval").Status != "pending" || len(st.ConnectionGrants) != 0 {
		t.Fatal("a rejected mixed approval changed the intent")
	}
	wantStatus(t, invoke("approved", false), 200)
	wantStatus(t, invoke("rejected", false), 400)
	st, _ = f.store.Snapshot()
	if st.Approval("approval").Status != "approved" {
		t.Fatal("second decision changed a final result")
	}
}

func TestDeviceManagerCanOnlyDelegateGrantsItHolds(t *testing.T) {
	f, manager, phone := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, manager, []string{state.SyncView}, state.SyncManageDevices)
	f.addDevice(t, phone, nil)
	if err := f.store.Update("test.pending_device", "", "", func(st *state.State) error {
		d := st.Sync.Devices[phone.id]
		d.Pending = true
		st.Sync.Devices[d.ID] = d
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	invoke := func(scopes ...string) *httptest.ResponseRecorder {
		st, _ := f.store.Snapshot()
		cmd := envelope(t, f, "device.grant", phone.id, map[string]any{"authorizationVersion": st.Sync.AuthorizationVersion,
			"bots": map[string][]string{"bot": scopes}})
		return call(f.remote, manager.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	wantStatus(t, invoke(state.SyncView, state.SyncSend), 403)
	wantStatus(t, call(f.remote, phone.request("GET", "/sync/v1/shell", f.environment, nil)), 403)
	wantStatus(t, invoke(state.SyncView), 200)
	wantStatus(t, call(f.remote, phone.request("GET", "/sync/v1/shell", f.environment, nil)), 200)
}

func TestDeviceManagerListsEditableGrantsAndRefreshesAuthorization(t *testing.T) {
	f := newFixture(t)
	manager, recipient, restricted := newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, manager, []string{state.SyncView}, state.SyncManageDevices)
	f.addDevice(t, recipient, []string{state.SyncView})
	f.addDevice(t, restricted, []string{state.SyncView, state.SyncFiles}, state.SyncCreate)

	list := func() (uint64, map[string]managedDevice) {
		t.Helper()
		response := call(f.remote, manager.request("GET", "/sync/v1/devices", f.environment, nil))
		wantStatus(t, response, 200)
		value := parseResponse[struct {
			AuthorizationVersion uint64          `json:"authorizationVersion"`
			Devices              []managedDevice `json:"devices"`
		}](t, response)
		devices := map[string]managedDevice{}
		for _, device := range value.Devices {
			devices[device.ID] = device
		}
		return value.AuthorizationVersion, devices
	}
	version, devices := list()
	if len(devices) != 2 || devices[recipient.id].Environment == nil || len(*devices[recipient.id].Environment) != 0 ||
		!slices.Equal(devices[recipient.id].Bots["bot"], []string{state.SyncView}) ||
		devices[restricted.id].Environment != nil || len(devices[restricted.id].Bots) != 0 {
		t.Fatalf("unexpected editable grants: %+v", devices)
	}

	grant := func(version uint64, environment []string, bots map[string][]string) *httptest.ResponseRecorder {
		t.Helper()
		cmd := envelope(t, f, "device.grant", recipient.id, map[string]any{
			"authorizationVersion": version, "environmentPermissions": environment, "bots": bots,
		})
		return call(f.remote, manager.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	clearBot := map[string][]string{"bot": {}}
	wantStatus(t, grant(version, []string{state.SyncCreate}, clearBot), 403)
	unchangedVersion, unchanged := list()
	if unchangedVersion != version || !slices.Equal(unchanged[recipient.id].Bots["bot"], []string{state.SyncView}) {
		t.Fatal("a rejected mixed grant changed the authorization version or the Bot grant")
	}

	wantStatus(t, grant(version, []string{state.SyncManageDevices}, nil), 200)
	wantStatus(t, grant(version, nil, clearBot), 409)
	newVersion, devices := list()
	if newVersion <= version || devices[recipient.id].Environment == nil ||
		!slices.Equal(*devices[recipient.id].Environment, []string{state.SyncManageDevices}) {
		t.Fatal("the refreshed directory did not return the new environment grant")
	}
	wantStatus(t, grant(newVersion, nil, clearBot), 200)
	_, devices = list()
	if scopes := devices[recipient.id].Bots["bot"]; scopes == nil || len(scopes) != 0 {
		t.Fatal("the cleared Bot grant should remain editable")
	}
	if !slices.Equal(*devices[recipient.id].Environment, []string{state.SyncManageDevices}) {
		t.Fatal("clearing the Bot grant changed the environment grant")
	}
}

func TestDeviceGrantOnlyInvalidatesAffectedDeviceAccess(t *testing.T) {
	f, original, other := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, original, []string{state.SyncView, state.SyncSend, state.SyncFiles}, state.SyncManageDevices)
	initial := f.detail(t, original)
	var cursor Cursor
	if err := json.Unmarshal(initial["cursor"], &cursor); err != nil {
		t.Fatal(err)
	}
	const snapshots = "/sync/v1/conversations/talk/history-snapshots"
	response := call(f.remote, original.request("POST", snapshots, f.environment,
		map[string]any{"expectedDataEpoch": f.epoch, "expectedAuthorizationVersion": cursor.AuthorizationVersion}))
	wantStatus(t, response, 201)
	history := snapshots + "/" + parseResponse[state.SyncHistory](t, response).ID
	subscribe := func() *httptest.ResponseRecorder {
		return call(f.remote, original.request("POST", "/sync/v1/subscriptions", f.environment, map[string]any{"scopes": []Cursor{cursor}}))
	}
	update := func(d testDevice, scopes string) {
		t.Helper()
		payload := strings.NewReader(`{"bots":{"bot":` + scopes + `}}`)
		wantStatus(t, call(f.local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+d.id, payload)), 200)
	}
	f.addDevice(t, other, []string{state.SyncView})
	update(other, `["view","send"]`)
	wantStatus(t, subscribe(), 200)
	wantStatus(t, call(f.remote, original.request("GET", history, f.environment, nil)), 200)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+other.id, nil)), 200)
	wantStatus(t, subscribe(), 200)
	wantStatus(t, call(f.remote, original.request("GET", history, f.environment, nil)), 200)

	update(original, `["view"]`)
	wantStatus(t, subscribe(), 409)
	wantStatus(t, call(f.remote, original.request("GET", history, f.environment, nil)), 410)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+original.id, nil)), 200)
	wantStatus(t, subscribe(), 403)
	f.addDevice(t, original, []string{state.SyncView, state.SyncSend, state.SyncFiles}, state.SyncManageDevices)
	wantStatus(t, subscribe(), 409)
	wantStatus(t, call(f.remote, original.request("GET", history, f.environment, nil)), 410)
}

func TestOfflineExecutionRevisionRejectsWorkspaceRoundTrip(t *testing.T) {
	f, sender, reader := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, reader, []string{state.SyncView})
	before := f.detail(t, sender)
	if string(before["workspaceLabel"]) != strconv.Quote(filepath.Base(f.dir)) || f.detail(t, reader)["workspaceLabel"] != nil {
		t.Fatal("workspace label must show only the directory name, and only to senders")
	}
	second := filepath.Join(t.TempDir(), "second-workspace")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	change := func(path string) {
		t.Helper()
		if err := f.store.Update("test.change_dir", "talk", "", func(st *state.State) error {
			st.Conversation("talk").Workdir = path
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	change(second)
	changed := f.detail(t, sender)
	if bytes.Equal(before["workspaceRef"], changed["workspaceRef"]) || string(changed["workspaceLabel"]) != `"second-workspace"` {
		t.Fatal("directory changed without giving the sender a new reference and label")
	}
	change(f.dir)
	after := f.detail(t, sender)
	if !bytes.Equal(before["workspaceRef"], after["workspaceRef"]) || bytes.Equal(before["executionRevision"], after["executionRevision"]) {
		t.Fatal("returning to the same folder did not fence the earlier context")
	}
	cmd := envelope(t, f, "message.send", "talk", map[string]any{"text": "do not run", "workspaceRef": before["workspaceRef"],
		"executionRevision": before["executionRevision"]})
	res := call(f.remote, sender.request("POST", "/sync/v1/commands", f.environment, cmd))
	wantStatus(t, res, 409)
	if !strings.Contains(res.Body.String(), "execution_context_changed") {
		t.Fatal(res.Body)
	}

	receiptPath := "/sync/v1/commands/" + cmd.ID + "?expectedDataEpoch=" + f.epoch
	wantStatus(t, call(f.remote, sender.request("GET", receiptPath, f.environment, nil)), 404)
	cancel := envelope(t, f, "command.cancel", "talk", map[string]string{"commandId": cmd.ID})
	wantStatus(t, call(f.remote, sender.request("POST", "/sync/v1/commands", f.environment, cancel)), 200)
	res = call(f.remote, sender.request("GET", receiptPath, f.environment, nil))
	wantStatus(t, res, 200)
	if receipt := parseResponse[state.SyncReceipt](t, res); !receipt.Cancelled || receipt.CommandID != cmd.ID {
		t.Fatalf("unexpected cancellation receipt: %+v", receipt)
	}
	wantStatus(t, call(f.remote, sender.request("POST", "/sync/v1/commands", f.environment, cmd)), 409)
	st, _ := f.store.Snapshot()
	if len(st.Runs) != 0 {
		t.Fatal("cancelled command started a Run")
	}
}

func TestConversationStopIsAtomicVersionedAndReplayable(t *testing.T) {
	f := newFixture(t)
	owner, observer := newTestDevice(), newTestDevice()
	f.addDevice(t, owner, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, observer, []string{state.SyncView})
	if err := f.store.Update("fixture", "bot", "talk", func(st *state.State) error {
		st.Runs = []state.Run{
			{ID: "parent", ConversationID: "talk", BotID: "bot", Status: "waiting_dependency", AttemptEpoch: "a"},
			{ID: "child", ParentID: "parent", ConversationID: "talk", BotID: "bot", Phase: "worker", Status: "waiting_approval"},
			{ID: "queued", ConversationID: "talk", BotID: "bot", Status: "queued"},
			{ID: "other", ConversationID: "secret", BotID: "private", Status: "running"},
		}
		st.Approvals = []state.Approval{{ID: "approval", RunID: "child", Status: "pending"}}
		st.Messages = append(st.Messages, chat.Message{ID: "user", Role: "user", ConversationID: "talk", RunID: "parent"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	view := func(d testDevice) state.ConversationView {
		var v state.ConversationView
		if err := json.Unmarshal(f.detail(t, d)["view"], &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := view(observer); v.StopVersion != "" || v.EditMessageID != "" {
		t.Fatalf("read-only controls: %+v", v)
	}
	v := view(owner)
	if !v.EditBlocked || v.EditMessageID != "user" || v.ProgressRunID != "parent" ||
		!v.Progress["child"].Nested || v.Progress["parent"].Status != "waiting_approval" || v.StopVersion == "" {
		t.Fatalf("missing conversation controls: %+v", v)
	}
	post := func(device testDevice, cmd command, code int) *httptest.ResponseRecorder {
		response := call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd))
		wantStatus(t, response, code)
		return response
	}
	stop := func(version string) command {
		return envelope(t, f, "conversation.stop", "talk", state.StopConversationInput{Version: version})
	}
	post(observer, stop(v.StopVersion), 403)
	if err := f.store.Update("fixture", "bot", "talk", func(st *state.State) error {
		st.Run("parent").AttemptEpoch = "b"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	post(owner, stop(v.StopVersion), 409)
	st, _ := f.store.Snapshot()
	if st.Run("queued").Status != "queued" || st.Approvals[0].Status != "pending" {
		t.Fatal("stale stop partially applied")
	}
	cmd := stop(view(owner).StopVersion)
	receipt := parseResponse[state.SyncReceipt](t, post(owner, cmd, 200))
	st, _ = f.store.Snapshot()
	if receipt.ConversationID != "talk" || st.Approvals[0].Status != "expired" || st.Run("other").Status != "running" {
		t.Fatalf("incorrect stop scope: %+v", receipt)
	}
	for _, id := range []string{"parent", "child", "queued"} {
		if st.Run(id).Status != "cancelled" {
			t.Fatalf("%s was not stopped", id)
		}
	}
	if err := f.store.Update("fixture", "bot", "talk", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "later", ConversationID: "talk", BotID: "bot", Status: "queued"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := parseResponse[state.SyncReceipt](t, post(owner, cmd, 200)); got != receipt {
		t.Fatal("lost receipt")
	}
	st, _ = f.store.Snapshot()
	if st.Run("later").Status != "queued" {
		t.Fatal("replay stopped a later turn")
	}
}

func TestOnlineSendsShareQueuedRunAndKeepIndependentReceipts(t *testing.T) {
	f := newFixture(t)
	senders := []testDevice{newTestDevice(), newTestDevice()}
	for _, sender := range senders {
		f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	}
	detail := f.detail(t, senders[0])
	const route = "/sync/v1/commands"
	type submission struct {
		device   testDevice
		command  command
		response *httptest.ResponseRecorder
	}
	start := make(chan struct{})
	done := make(chan submission, len(senders))
	for i, sender := range senders {
		input := envelope(t, f, "message.send", "talk", map[string]any{"text": fmt.Sprintf("input %d", i),
			"workspaceRef": detail["workspaceRef"], "executionRevision": detail["executionRevision"]})
		go func() {
			<-start
			response := call(f.remote, sender.request("POST", route+"?sendMode=online", f.environment, input))
			done <- submission{sender, input, response}
		}()
	}
	close(start)
	var started, appended state.SyncReceipt
	for range senders {
		result := <-done
		wantStatus(t, result.response, 200)
		receipt := parseResponse[state.SyncReceipt](t, result.response)
		if receipt.CommandID != result.command.ID || receipt.MessageID == "" || receipt.RunID == "" {
			t.Fatalf("missing independent receipt: %+v", receipt)
		}
		if receipt.StartedRun {
			started = receipt
		} else {
			appended = receipt
		}
		lookup := call(f.remote, result.device.request("GET", route+"/"+result.command.ID+"?expectedDataEpoch="+f.epoch, f.environment, nil))
		wantStatus(t, lookup, 200)
		if got := parseResponse[state.SyncReceipt](t, lookup); got != receipt {
			t.Fatalf("lookup returned %+v, want %+v", got, receipt)
		}
		replay := call(f.remote, result.device.request("POST", route, f.environment, result.command))
		wantStatus(t, replay, 200)
		if got := parseResponse[state.SyncReceipt](t, replay); got != receipt {
			t.Fatalf("replay returned %+v, want %+v", got, receipt)
		}
	}
	if started.RunID == "" || started.RunID != appended.RunID || appended.InputID == "" ||
		started.MessageID == appended.MessageID || started.CommittedCursor >= appended.CommittedCursor {
		t.Fatalf("expected one Run and an independently committed input: started %+v, appended %+v", started, appended)
	}
	st, _ := f.store.Snapshot()
	if len(st.Runs) != 1 || len(st.Runs[0].Inputs) != 1 || len(st.Messages) != 4 || len(st.Sync.Receipts) != 2 ||
		st.Messages[2].ID != started.MessageID || st.Messages[3].ID != appended.MessageID {
		t.Fatalf("expected both messages in commit order with no duplicate execution: runs=%d messages=%d receipts=%d",
			len(st.Runs), len(st.Messages), len(st.Sync.Receipts))
	}
	deferred := envelope(t, f, "message.send", "talk", map[string]any{"text": "deferred input",
		"workspaceRef": detail["workspaceRef"], "executionRevision": detail["executionRevision"]})
	wantStatus(t, call(f.remote, senders[0].request("POST", route, f.environment, deferred)), 409)
	deferred.Payload = json.RawMessage(`{"text":"wrong workspace","workspaceRef":"invalid"}`)
	wantStatus(t, call(f.remote, senders[0].request("POST", route+"?sendMode=online", f.environment, deferred)), 409)
}

func TestMessageCommandCorrelationIsPrivateToSendingDevice(t *testing.T) {
	f, sender, reader := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, reader, []string{state.SyncView, state.SyncSend})
	detail := f.detail(t, sender)
	devices := []testDevice{sender, reader}
	cursors := map[string]Cursor{}
	for _, device := range devices {
		var from Cursor
		if err := json.Unmarshal(f.detail(t, device)["cursor"], &from); err != nil {
			t.Fatal(err)
		}
		cursors[device.id] = from
	}
	cmd := envelope(t, f, "message.send", "talk", map[string]any{"text": "reconcile this message", "workspaceRef": detail["workspaceRef"]})
	response := call(f.remote, sender.request("POST", "/sync/v1/commands", f.environment, cmd))
	wantStatus(t, response, 200)
	receipt := parseResponse[state.SyncReceipt](t, response)
	if receipt.MessageID == "" || receipt.OriginDeviceID != "" || receipt.Digest != "" {
		t.Fatalf("unexpected public receipt: %+v", receipt)
	}
	lookup := call(f.remote, sender.request("GET", "/sync/v1/commands/"+cmd.ID+"?expectedDataEpoch="+f.epoch, f.environment, nil))
	wantStatus(t, lookup, 200)
	if got := parseResponse[state.SyncReceipt](t, lookup); got != receipt {
		t.Fatalf("recovered receipt = %+v, want %+v", got, receipt)
	}

	st, _ := f.store.Snapshot()
	for _, device := range devices {
		from := cursors[device.id]
		want := ""
		if device.id == sender.id {
			want = cmd.ID
		}
		check := func(rows []state.SyncObject) {
			t.Helper()
			for _, row := range rows {
				if row.Kind == "message" && row.ID == receipt.MessageID {
					if row.CommandID != want {
						t.Fatalf("message correlation = %q, want %q", row.CommandID, want)
					}
					return
				}
			}
			t.Fatal("committed message is absent")
		}
		for _, path := range []string{"/sync/v1/conversations/talk", "/sync/v1/conversations/talk/history?at=" + receipt.MessageID} {
			snapshot := call(f.remote, device.request("GET", path, f.environment, nil))
			wantStatus(t, snapshot, 200)
			check(parseResponse[struct{ Messages []state.SyncObject }](t, snapshot).Messages)
		}
		const path = "/sync/v1/conversations/talk/history-snapshots"
		snapshot := call(f.remote, device.request("POST", path, f.environment, map[string]string{"expectedDataEpoch": f.epoch}))
		wantStatus(t, snapshot, 201)
		id := parseResponse[state.SyncHistory](t, snapshot).ID
		page := call(f.remote, device.request("GET", path+"/"+id, f.environment, nil))
		wantStatus(t, page, 200)
		check(parseResponse[struct{ Items []state.SyncObject }](t, page).Items)

		batches, err := f.host.batches(principal{Device: st.Sync.Devices[device.id], Version: from.AuthorizationVersion}, []Cursor{from}, receipt.CommittedCursor, false)
		if err != nil || len(batches) != 1 {
			t.Fatalf("expected one SSE batch: %v, %d", err, len(batches))
		}
		check(batches[0].Changes)
	}
}

func TestSnapshotStablePagesAndReplay(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	path := "/sync/v1/conversations/talk/history-snapshots"
	result := call(f.remote, d.request("POST", path, f.environment, map[string]any{"expectedDataEpoch": f.epoch}))
	wantStatus(t, result, 201)
	view := parseResponse[state.SyncHistory](t, result)
	err := f.store.Update("history.edited", "talk", "", func(st *state.State) error {
		st.Messages[0].Text = "new version"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	pageRequest := path + "/" + view.ID
	page := call(f.remote, d.request("GET", pageRequest, f.environment, nil))
	wantStatus(t, page, 200)
	if !strings.Contains(page.Body.String(), "hello") || strings.Contains(page.Body.String(), "new version") {
		t.Fatal(page.Body)
	}
	wantStatus(t, call(f.remote, d.request("POST", pageRequest, f.environment, map[string]string{"expectedDataEpoch": f.epoch})), 200)
	changeRequest := pageRequest + "?after=" + strconv.FormatInt(view.Sequence, 10)
	change := call(f.remote, d.request("GET", changeRequest, f.environment, nil))
	wantStatus(t, change, 200)
	if !strings.Contains(change.Body.String(), "new version") {
		t.Fatal(change.Body)
	}
}

func TestSnapshotQuotaReportsAvailableBytesAndTextOnlyFallback(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncFiles})
	if err := f.store.Update("history.file", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, state.StoredFile{File: workspace.File{
			ID: "large-file", ConversationID: "talk", Name: "large.txt", Size: 21 << 20, Checksum: digest([]byte("large")),
		}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	create := func(files bool) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/conversations/talk/history-snapshots", f.environment,
			map[string]any{"expectedDataEpoch": f.epoch, "files": files}))
	}
	response := create(true)
	wantStatus(t, response, 429)
	quota := parseResponse[struct {
		Error string                       `json:"error"`
		Quota state.SyncSnapshotQuotaError `json:"snapshotQuota"`
	}](t, response)
	if quota.Error != "snapshot_quota" || quota.Quota.AvailableBytes != 20<<20 || !quota.Quota.TextOnlyAvailable {
		t.Fatalf("unexpected quota response: %+v", quota)
	}
	wantStatus(t, create(false), 201)
}

func TestStreamReplaysCommitBeforeQuietLiveSnapshotAndClosesOnRevocation(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView})
	detail := f.detail(t, d)
	if err := f.store.Update("test.after_http", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "between", Role: "assistant", ConversationID: "talk", Text: "persisted between reads", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, seq := f.store.Snapshot()
	f.host.exec = liveFixture{f.host.exec, seq}
	result := call(f.remote, d.request("POST", "/sync/v1/subscriptions", f.environment, map[string]any{"scopes": []json.RawMessage{detail["cursor"]}}))
	wantStatus(t, result, 200)
	id := parseResponse[map[string]string](t, result)["id"]
	server := httptest.NewServer(f.remote)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	path := "/sync/v1/subscriptions/" + id + "/events"
	request, _ := http.NewRequestWithContext(ctx, "GET", server.URL+path, nil)
	request.Header = d.request("GET", path, f.environment, nil).Header
	response, err := server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	frame := func(event, contains string) {
		t.Helper()
		if !scanner.Scan() || scanner.Text() != "event: "+event || !scanner.Scan() || !strings.Contains(scanner.Text(), contains) ||
			!scanner.Scan() || scanner.Text() != "" {
			t.Fatalf("expected SSE %s with %q, got %q (%v)", event, contains, scanner.Text(), scanner.Err())
		}
	}
	frame("commit", "persisted between reads")
	frame("live_snapshot", "the last half sentence")
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+d.id, nil)), 200)
	frame("reset_required", "{}")
	if scanner.Scan() {
		t.Fatal("revoked stream stayed open")
	}
}

func TestFileUploadResumeAndEpochFence(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
	id := state.ID()
	text := []byte("abcdef")
	start := map[string]any{"uploadId": id, "expectedDataEpoch": f.epoch, "conversationId": "talk", "name": "test.txt", "size": len(text), "checksum": digest(text)}
	create := func(offset int64) {
		t.Helper()
		response := call(f.remote, d.request("POST", "/sync/v1/uploads", f.environment, start))
		wantStatus(t, response, 200)
		result := parseResponse[struct {
			ID     string `json:"uploadId"`
			Offset *int64 `json:"offset"`
		}](t, response)
		if result.ID != id || result.Offset == nil || *result.Offset != offset {
			t.Fatalf("create = %s, want %q at offset %d", response.Body.String(), id, offset)
		}
	}
	create(0)
	chunk := func(offset string, data []byte) *httptest.ResponseRecorder {
		return call(f.remote, d.request("PATCH", "/sync/v1/uploads/"+id+"?offset="+offset+"&expectedDataEpoch="+f.epoch, f.environment, data))
	}
	wantStatus(t, chunk("0", text[:3]), 200)
	if err := f.host.PruneUploads(time.Now()); err != nil {
		t.Fatal(err)
	}
	create(3)
	wantStatus(t, chunk("0", nil), 200)
	wantStatus(t, chunk("0", text[:3]), 200)
	wantStatus(t, chunk("0", []byte("xxx")), 409)
	wantStatus(t, chunk("3", text[3:]), 200)
	complete := func(epoch string) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/uploads/"+id+"/complete", f.environment, map[string]string{"expectedDataEpoch": epoch}))
	}
	wantStatus(t, complete(state.ID()), 409)
	result := complete(f.epoch)
	wantStatus(t, result, 200)
	create(int64(len(text)))
	replayed := complete(f.epoch)
	wantStatus(t, replayed, 200)
	fileID := parseResponse[map[string]string](t, result)["fileId"]
	if fileID == "" || parseResponse[map[string]string](t, replayed)["fileId"] != fileID {
		t.Fatalf("complete replay = %s, want file %q", replayed.Body.String(), fileID)
	}
	req := d.request("GET", "/sync/v1/files/"+fileID+"/versions/"+digest(text), f.environment, nil)
	req.Header.Set("Range", "bytes=3-5")
	response := call(f.remote, req)
	wantStatus(t, response, 206)
	got, _ := io.ReadAll(response.Body)
	if string(got) != "def" {
		t.Fatal(string(got))
	}
	filePath := "/sync/v1/files/" + fileID + "/versions/"
	download := func(version, query string) *httptest.ResponseRecorder {
		return call(f.remote, d.request("GET", filePath+version+query, f.environment, nil))
	}
	wantStatus(t, download(digest(text), "?conversation=talk"), 200)
	wantStatus(t, download(digest(text), "?conversation=unknown"), 403)
	missing := download(digest([]byte("old version")), "?conversation=talk")
	wantStatus(t, missing, 404)
	if parseResponse[map[string]string](t, missing)["error"] != "file_version_missing" {
		t.Fatal(missing.Body.String())
	}
	wantStatus(t, download(digest([]byte("old version")), ""), 403)
}

func TestExpiredUploadStartsFromZero(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
	id := state.ID()
	create := func(text string) *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", "/sync/v1/uploads", f.environment, map[string]any{
			"uploadId": id, "expectedDataEpoch": f.epoch, "conversationId": "talk", "name": "same.txt", "size": len(text), "checksum": digest([]byte(text)),
		}))
	}
	chunk := func(text string) *httptest.ResponseRecorder {
		return call(f.remote, d.request("PATCH", "/sync/v1/uploads/"+id+"?offset=0&expectedDataEpoch="+f.epoch, f.environment, []byte(text)))
	}
	wantStatus(t, create("old version"), 200)
	wantStatus(t, chunk("old"), 200)
	wantStatus(t, create("new version"), 409)
	if err := f.store.Update("test.expire_upload", "talk", "", func(st *state.State) error {
		upload := st.Sync.Uploads[id]
		upload.Expires = time.Now().Add(-time.Minute).Unix()
		st.Sync.Uploads[id] = upload
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fresh := create("new version")
	wantStatus(t, fresh, 200)
	offset := parseResponse[struct{ Offset *int64 }](t, fresh).Offset
	if offset == nil || *offset != 0 {
		t.Fatalf("re-created upload = %s, want offset zero", fresh.Body.String())
	}
	wantStatus(t, chunk("new version"), 200)
	finished := call(f.remote, d.request("POST", "/sync/v1/uploads/"+id+"/complete", f.environment, map[string]string{"expectedDataEpoch": f.epoch}))
	wantStatus(t, finished, 200)
	fileID := parseResponse[map[string]string](t, finished)["fileId"]
	file := call(f.remote, d.request("GET", "/sync/v1/files/"+fileID+"/versions/"+digest([]byte("new version")), f.environment, nil))
	wantStatus(t, file, 200)
	if file.Body.String() != "new version" {
		t.Fatalf("published %q, want new version", file.Body.String())
	}
}

func TestHandoffCreatesOneNewWorkEvenWithQueuedRun(t *testing.T) {
	f, d, other := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, other, []string{state.SyncView, state.SyncSend})
	if err := f.store.Update("test.handoff", "talk", "", func(st *state.State) error {
		st.Sync.Handoffs = map[string]state.SyncHandoff{"transfer": {ID: "transfer", BotID: "bot", Context: "Selected source history"}}
		st.Runs = append(st.Runs, state.Run{ID: "original", ConversationID: "talk", BotID: "bot", Status: "queued", Workdir: f.dir})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	detail := f.detail(t, d)
	cmd := envelope(t, f, "handoff.start", "talk", map[string]any{
		"text": "Keep working", "workspaceRef": detail["workspaceRef"],
		"handoffId": "transfer", "executionRevision": detail["executionRevision"],
	})
	send := func(d testDevice, cmd command) *httptest.ResponseRecorder {
		return call(f.remote, d.request(http.MethodPost, "/sync/v1/commands", f.environment, cmd))
	}
	accepted := send(d, cmd)
	wantStatus(t, accepted, 200)
	receipt := parseResponse[state.SyncReceipt](t, accepted)
	replay := send(d, cmd)
	wantStatus(t, replay, 200)
	if got := parseResponse[state.SyncReceipt](t, replay); got != receipt {
		t.Fatalf("replayed receipt = %+v, want %+v", got, receipt)
	}
	competing := envelope(t, f, "handoff.start", "talk", map[string]any{
		"text": "A second draft", "workspaceRef": detail["workspaceRef"],
		"handoffId": "transfer", "executionRevision": detail["executionRevision"],
	})
	rejected := send(other, competing)
	wantStatus(t, rejected, 409)
	conflict := parseResponse[struct {
		Error   string            `json:"error"`
		Receipt state.SyncReceipt `json:"receipt"`
	}](t, rejected)
	if conflict.Error != "handoff_already_started" || conflict.Receipt.WorkID != receipt.WorkID ||
		conflict.Receipt.RunID != receipt.RunID || conflict.Receipt.MessageID != receipt.MessageID {
		t.Fatal(rejected.Body.String())
	}
	var handoffs []struct {
		ID    string `json:"id"`
		Value struct {
			Started          bool   `json:"started"`
			StartedMessageID string `json:"startedMessageId"`
		} `json:"value"`
	}
	if err := json.Unmarshal(f.detail(t, other)["handoffs"], &handoffs); err != nil {
		t.Fatal(err)
	}
	if len(handoffs) != 1 || handoffs[0].ID != "transfer" || !handoffs[0].Value.Started || handoffs[0].Value.StartedMessageID != receipt.MessageID {
		t.Fatalf("unexpected handoff projection: %+v", handoffs)
	}
	f.addDevice(t, other, []string{state.SyncView})
	forbidden := send(other, competing)
	wantStatus(t, forbidden, 403)
	if strings.Contains(forbidden.Body.String(), receipt.MessageID) {
		t.Fatal(forbidden.Body.String())
	}
	st, _ := f.store.Snapshot()
	if len(st.WorkItems) != 1 || len(st.Runs) != 2 || len(st.Runs[0].Inputs) != 0 || st.Runs[1].WorkItemID == "" || st.Runs[1].Input != "Selected source history" {
		t.Fatalf("handoff did not create independent work: %+v", st.Runs)
	}
}

func TestHistoryCopyEndpointsAreUnavailable(t *testing.T) {
	f, device := newFixture(t), newTestDevice()
	f.addDevice(t, device, []string{state.SyncView, state.SyncSend, state.SyncFiles, "export_history", "import_history"})
	for _, path := range []string{"/imports", "/exports", "/exports/preview", "/imports/example/complete"} {
		request := device.request(http.MethodPost, "/sync/v1"+path, f.environment, map[string]string{})
		wantStatus(t, call(f.remote, request), http.StatusNotFound)
	}
	for _, path := range []string{"source", "preview", "export"} {
		request := httptest.NewRequest(http.MethodPost, "/v1/device-sync/client/handoff/"+path, nil)
		wantStatus(t, call(f.local, request), http.StatusNotFound)
	}
	for _, method := range []string{http.MethodPost, http.MethodPut} {
		request := httptest.NewRequest(method, "/v1/device-sync/client/conversations/talk/handoff-import", nil)
		wantStatus(t, call(f.local, request), http.StatusNotFound)
	}
	legacyUpload := map[string]any{"uploadId": state.ID(), "expectedDataEpoch": f.epoch, "conversationId": "talk",
		"name": "attachment.txt", "size": 0, "checksum": digest(nil), "importRequestId": state.ID()}
	request := device.request(http.MethodPost, "/sync/v1/uploads", f.environment, legacyUpload)
	wantStatus(t, call(f.remote, request), http.StatusBadRequest)
}

func TestReferenceIsBoundToTheApprovedHostKeyAndRevocation(t *testing.T) {
	source, target := newFixture(t), newFixture(t)
	source.host.LANURL = "https://source.test"
	a, _ := source.store.Snapshot()
	b, _ := target.store.Snapshot()
	raw, _ := json.Marshal(map[string]any{"conversationId": "talk", "targetEnvironmentId": target.environment,
		"targetPublicKey": b.Sync.HostPublicKey, "includeNew": true})
	grant := call(source.local, httptest.NewRequest("POST", "/v1/device-sync/references", bytes.NewReader(raw)))
	wantStatus(t, grant, 201)
	ticket := parseResponse[signedPackage](t, grant)
	var ref state.SyncReference
	if !verified(a.Sync.HostPublicKey, "yobo-reference/1", ticket, &ref) {
		t.Fatal("reference failed signature check")
	}
	raw, _ = json.Marshal(map[string]any{"botId": "bot", "sourcePublicKey": a.Sync.HostPublicKey, "reference": ticket})
	wantStatus(t, call(target.local, httptest.NewRequest("POST", "/v1/device-sync/references/import", bytes.NewReader(raw))), 201)
	key, err := target.host.hostKey(target.environment, false)
	if err != nil {
		t.Fatal(err)
	}
	allowed := testDevice{id: target.environment, key: key, origin: "https://target.test"}
	wrong := newTestDevice()
	wrong.id = allowed.id
	path := "/sync/v1/references/" + ref.ID + "/history"
	request := func(d testDevice) *httptest.ResponseRecorder {
		return call(source.remote, d.request("GET", path, source.environment, nil))
	}
	wantStatus(t, request(wrong), 403)
	result := request(allowed)
	wantStatus(t, result, 200)
	if !strings.Contains(result.Body.String(), "hello") || strings.Contains(result.Body.String(), "private text") {
		t.Fatal(result.Body)
	}
	wantStatus(t, call(source.local, httptest.NewRequest("DELETE", "/v1/device-sync/references/"+ref.ID, nil)), 200)
	wantStatus(t, request(allowed), 403)
}

func TestThreeLargeEnvironmentsKeepShellAndDetailBounded(t *testing.T) {
	var baseline, loaded runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&baseline)
	type environment struct {
		fixture
		device testDevice
		server *httptest.Server
	}
	var environments [3]environment
	for i := range environments {
		f, d := newFixture(t), newTestDevice()
		f.addDevice(t, d, []string{state.SyncView})
		start := time.Now().Add(-10000 * time.Second)
		if err := f.store.Update("test.large_history", "talk", "", func(st *state.State) error {
			for j := range 10000 {
				st.Messages = append(st.Messages, chat.Message{
					ID: fmt.Sprintf("message-%05d", j), ConversationID: "talk", Role: "assistant",
					Text:    fmt.Sprintf("This is historical message %05d in the fixture.", j),
					Created: start.Add(time.Duration(j) * time.Second).UTC().Format(time.RFC3339Nano),
				})
			}
			st.Runs = append(st.Runs, state.Run{ID: "active", BotID: "bot", ConversationID: "talk", Status: "running", AttemptEpoch: "a", Created: state.Now()})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		server := httptest.NewTLSServer(f.remote)
		t.Cleanup(server.Close)
		environments[i] = environment{f, d, server}
	}
	runtime.GC()
	runtime.ReadMemStats(&loaded)
	t.Logf("three live hosts retained heap delta: %+d bytes", int64(loaded.HeapAlloc)-int64(baseline.HeapAlloc))

	t.Run("concurrent_clients", func(t *testing.T) {
		for i, env := range environments {
			t.Run(strconv.Itoa(i+1), func(t *testing.T) {
				t.Parallel()
				f, d, server := env.fixture, env.device, env.server
				get := func(path string) []byte {
					t.Helper()
					request, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+path, nil)
					if err != nil {
						t.Fatal(err)
					}
					request.Header = d.request("GET", path, f.environment, nil).Header
					response, err := server.Client().Do(request)
					if err != nil {
						t.Fatal(err)
					}
					defer response.Body.Close()
					body, err := io.ReadAll(response.Body)
					if err != nil || response.StatusCode != http.StatusOK {
						t.Fatalf("GET %s: %d, %v", path, response.StatusCode, err)
					}
					return body
				}
				start := time.Now()
				shell := get("/sync/v1/shell")
				shellTime := time.Since(start)
				start = time.Now()
				detail := get("/sync/v1/conversations/talk")
				detailTime := time.Since(start)
				var opening struct {
					Cursor   json.RawMessage
					Messages []state.SyncObject
					Runs     []state.SyncObject
				}
				if err := json.Unmarshal(detail, &opening); err != nil {
					t.Fatal(err)
				}
				if len(shell) > 8192 || len(detail) > 256<<10 || len(opening.Messages) != 50 || len(opening.Runs) != 1 ||
					bytes.Contains(shell, []byte("historical message 05000")) || bytes.Contains(detail, []byte("historical message 05000")) {
					t.Fatalf("unbounded response: shell %d bytes, detail %d bytes, %d messages, %d runs", len(shell), len(detail), len(opening.Messages), len(opening.Runs))
				}
				scanner := streamScanner(t, server, f, d, streamPath(t, f, d, opening.Cursor, true))
				streamFrame(t, scanner, "live_snapshot")
				wal := resetTestWAL(t, f.dir)
				message := chat.Message{ID: "incremental", ConversationID: "talk", Role: "assistant", Text: strings.Repeat("a", 1024), Created: state.Now()}
				start = time.Now()
				if err := f.store.Update("test.incremental", "talk", "", func(st *state.State) error {
					st.Messages = append(st.Messages, message)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				commit := streamFrame(t, scanner, "commit")
				latency := time.Since(start)
				var delivered batch
				if err := json.Unmarshal(commit, &delivered); err != nil {
					t.Fatal(err)
				}
				if delivered.Through.EnvironmentID != f.environment || len(commit) > 8192 || !bytes.Contains(commit, []byte(message.Text)) {
					t.Fatalf("incremental commit lost the update or downloaded history: %d bytes, %v", len(commit), delivered.Through)
				}
				info, err := os.Stat(wal)
				if err != nil {
					t.Fatal(err)
				}
				if info.Size() <= 32 {
					t.Fatal("expected the measured transaction to append WAL frames")
				}
				logical, err := json.Marshal(message)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("HTTPS shell %d B in %s, detail %d B in %s, commit %d B in %s, WAL %d B / %d B of logical message (%.1fx)",
					len(shell), shellTime, len(detail), detailTime, len(commit), latency, info.Size(), len(logical), float64(info.Size())/float64(len(logical)))
			})
		}
	})
}

func resetTestWAL(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "yobo.sqlite")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var busy, log, checkpointed int
	if err := db.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &log, &checkpointed); err != nil || busy != 0 {
		t.Fatalf("could not reset fixture WAL before measuring: busy=%d, %v", busy, err)
	}
	return path + "-wal"
}

func TestRemoteEditFencesMessageAndConversationTail(t *testing.T) {
	f, editor, observer := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, editor, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, observer, []string{state.SyncView})
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "edit-original", ConversationID: "talk", Role: "user", Text: "original", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if detail := f.detail(t, observer); len(detail["editBase"]) != 0 {
		t.Fatal("an observer received edit preconditions")
	}
	send := func(detail map[string]json.RawMessage, alter func(map[string]any)) *httptest.ResponseRecorder {
		t.Helper()
		var base editBase
		if err := json.Unmarshal(detail["editBase"], &base); err != nil {
			t.Fatal(err)
		}
		payload := map[string]any{"text": "replacement", "workspaceRef": detail["workspaceRef"], "executionRevision": detail["executionRevision"],
			"editMessageId": base.MessageID, "messageVersion": base.MessageVersion, "tailVersion": base.TailVersion}
		if alter != nil {
			alter(payload)
		}
		cmd := envelope(t, f, "message.send", "talk", payload)
		return call(f.remote, editor.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	opened := f.detail(t, editor)
	wantStatus(t, send(opened, func(payload map[string]any) { delete(payload, "messageVersion") }), 400)
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Message("edit-original").Text = "host edit"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, send(opened, nil), 409)
	opened = f.detail(t, editor)
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "new-answer", ConversationID: "talk", Role: "assistant", Text: "concurrent answer", Created: state.Now(), Unread: true})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, send(opened, nil), 409)
	st, _ := f.store.Snapshot()
	if st.Message("edit-original").Text != "host edit" || st.Message("new-answer").Text != "concurrent answer" {
		t.Fatal("a stale edit rewound committed history")
	}
	opened = f.detail(t, editor)
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Message("new-answer").Unread = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, send(opened, nil), 200)
}

func TestRemoteEditIdentifiesTheOriginalHarness(t *testing.T) {
	f, editor, observer := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, editor, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, observer, []string{state.SyncView})
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Bot("bot").Engine = "codex"
		st.Runs = append(st.Runs, state.Run{ID: "original-run", ConversationID: "talk", BotID: "bot", Engine: "codex", Status: "completed", ChatThread: "private-native-thread"})
		st.Messages = append(st.Messages, chat.Message{ID: "edit-original", ConversationID: "talk", Role: "user", RunID: "original-run", Text: "original", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	makeCommand := func(detail map[string]json.RawMessage) command {
		t.Helper()
		var base editBase
		if err := json.Unmarshal(detail["editBase"], &base); err != nil {
			t.Fatal(err)
		}
		return envelope(t, f, "message.send", "talk", map[string]any{
			"text": "replacement", "workspaceRef": detail["workspaceRef"], "executionRevision": detail["executionRevision"],
			"editMessageId": base.MessageID, "messageVersion": base.MessageVersion, "tailVersion": base.TailVersion,
		})
	}
	editBeforeSwitch := f.detail(t, editor)
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Bot("bot").Engine = "qoder"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	editAfterSwitch := f.detail(t, editor)
	if bytes.Equal(editBeforeSwitch["executionRevision"], editAfterSwitch["executionRevision"]) {
		t.Fatal("switch did not advance the edit execution revision")
	}
	unauthorized := call(f.remote, observer.request("POST", "/sync/v1/commands", f.environment, makeCommand(editAfterSwitch)))
	wantStatus(t, unauthorized, 403)
	if strings.Contains(unauthorized.Body.String(), "codex") {
		t.Fatal("a device without send permission received edit guidance")
	}
	for _, detail := range []map[string]json.RawMessage{editBeforeSwitch, editAfterSwitch} {
		result := call(f.remote, editor.request("POST", "/sync/v1/commands", f.environment, makeCommand(detail)))
		wantStatus(t, result, 409)
		if strings.TrimSpace(result.Body.String()) != `{"current":{"requiredHarness":"codex"},"error":"edit_harness_mismatch"}` {
			t.Fatalf("expected guidance naming only the original Harness, got %s", result.Body)
		}
	}
	if err := f.store.Update("edit_fixture", "talk", "", func(st *state.State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "new-answer", ConversationID: "talk", Role: "assistant", Text: "concurrent answer", Created: state.Now()})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	conflict := call(f.remote, editor.request("POST", "/sync/v1/commands", f.environment, makeCommand(editAfterSwitch)))
	wantStatus(t, conflict, 409)
	if !strings.Contains(conflict.Body.String(), `"error":"command_conflict"`) || strings.Contains(conflict.Body.String(), "requiredHarness") {
		t.Fatalf("edit with a stale tail should receive a revision conflict, got %s", conflict.Body)
	}
	st, _ := f.store.Snapshot()
	if st.Message("edit-original").Text != "original" || len(st.Runs) != 1 || len(st.Sync.Receipts) != 0 {
		t.Fatal("the rejected edit changed history or recorded a successful command")
	}
}

func TestBotPatchSeparatesInstructionsFromExecutionConfig(t *testing.T) {
	f, configure, manage := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, configure, []string{state.SyncView, state.SyncConfigure})
	f.addDevice(t, manage, []string{state.SyncView, state.SyncManageBot})
	invoke := func(d testDevice, args map[string]any) *httptest.ResponseRecorder {
		cmd := envelope(t, f, "bot.patch", "bot", args)
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	base := func(d testDevice) map[string]json.RawMessage {
		t.Helper()
		var config map[string]json.RawMessage
		if err := json.Unmarshal(f.detail(t, d)["botConfig"], &config); err != nil {
			t.Fatal(err)
		}
		return config
	}
	if len(base(configure)["approvalMode"]) != 0 || len(base(manage)["instructions"]) != 0 {
		t.Fatal("bot config contained fields outside authorized scope")
	}
	wantStatus(t, invoke(configure, map[string]any{"instructions": "private instructions", "expectedFields": map[string]int{"instructions": 1}}), 200)
	wantStatus(t, invoke(manage, map[string]any{"approvalMode": "auto", "expectedFields": map[string]int{"execution": 1}}), 200)
	result := invoke(manage, map[string]any{"approvalMode": "full", "expectedFields": map[string]int{"execution": 1}})
	wantStatus(t, result, 409)
	if strings.Contains(result.Body.String(), "private instructions") || !strings.Contains(result.Body.String(), `"approvalMode":"auto"`) {
		t.Fatalf("conflict included wrong visible config: %s", result.Body.String())
	}
	result = invoke(configure, map[string]any{"instructions": "stale replacement", "expectedFields": map[string]int{"instructions": 1}})
	wantStatus(t, result, 409)
	if !strings.Contains(result.Body.String(), "private instructions") || strings.Contains(result.Body.String(), "approvalMode") {
		t.Fatalf("conflict included wrong visible config: %s", result.Body.String())
	}
	st, _ := f.store.Snapshot()
	if bot := st.Bot("bot"); bot.Instructions != "private instructions" || bot.ApprovalMode != "auto" {
		t.Fatalf("wrong final fields: %+v", bot)
	}
}

func TestRemoteRoutineFieldsMergeAndStaleControlsReturnVisibleState(t *testing.T) {
	f, controller, observer := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, controller, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, observer, []string{state.SyncView})
	if err := f.store.Update("routine_fixture", "talk", "", func(st *state.State) error {
		st.Routines = append(st.Routines, routines.Routine{ID: "routine-1", BotID: "bot", ConversationID: "talk", Name: "Original",
			Instructions: "Private routine instructions", Workdir: f.dir, StateVersion: 1, Revision: 1, ScheduleRevision: 1,
			DeliveryPolicy: "always", Created: state.Now(), Schedule: routines.RoutineSchedule{Kind: "interval", TimeZone: "UTC", AnchorAt: state.Now(), EveryMinutes: 60}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(d testDevice) *httptest.ResponseRecorder {
		return call(f.remote, d.request("GET", "/sync/v1/routines/routine-1", f.environment, nil))
	}
	invoke := func(d testDevice, op string, args map[string]any) *httptest.ResponseRecorder {
		cmd := envelope(t, f, op, "routine-1", args)
		return call(f.remote, d.request("POST", "/sync/v1/commands", f.environment, cmd))
	}
	wantStatus(t, read(observer), 403)
	initial := read(controller)
	wantStatus(t, initial, 200)
	if strings.Contains(initial.Body.String(), f.dir) {
		t.Fatal("routine config exposed the host directory")
	}
	opened := parseResponse[routineConfig](t, initial)
	name := map[string]any{"name": "Renamed", "expectedNameRevision": opened.NameRevision}
	wantStatus(t, invoke(observer, "routine.patch", name), 403)
	wantStatus(t, invoke(controller, "routine.patch", name), 200)
	wantStatus(t, invoke(controller, "routine.patch", map[string]any{
		"instructions": "New instructions", "expectedInstructionRevision": opened.InstructionRevision,
	}), 200)
	conflict := invoke(controller, "routine.patch", name)
	wantStatus(t, conflict, 409)
	if !strings.Contains(conflict.Body.String(), "Renamed") || strings.Contains(conflict.Body.String(), f.dir) {
		t.Fatalf("unexpected scoped conflict: %s", conflict.Body.String())
	}
	control := invoke(controller, "routine.control", map[string]any{"action": "resume", "expectedVersion": 1})
	wantStatus(t, control, 409)
	if !strings.Contains(control.Body.String(), `"stateVersion":3`) || strings.Contains(control.Body.String(), "New instructions") {
		t.Fatalf("unexpected scoped control response: %s", control.Body.String())
	}
	wantStatus(t, invoke(controller, "routine.control", map[string]any{"action": "pause", "expectedVersion": 3}), 200)
	paused, _ := f.store.ReadOnly()
	if paused.Routines[0].Enabled {
		t.Fatal("the host did not pause the routine")
	}
	projection := f.detail(t, observer)
	if strings.Contains(string(projection["messages"]), f.dir) {
		t.Fatal("routine receipt exposed the host directory")
	}
	if !strings.Contains(string(projection["routines"]), `"schedule":{"kind":"interval","timeZone":"UTC"`) ||
		strings.Contains(string(projection["routines"]), "New instructions") {
		t.Fatalf("unexpected routine schedule projection: %s", projection["routines"])
	}
	current := parseResponse[routineConfig](t, read(controller))
	if current.Name != "Renamed" || current.Instructions != "New instructions" || current.NameRevision != 2 || current.InstructionRevision != 2 {
		t.Fatalf("independent updates did not merge: %+v", current)
	}
}

func TestContractCommandsRejectAnUnscopedDevice(t *testing.T) {
	f, device, other := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, device, nil)
	f.host.Connections = &connections.Service{}
	data, err := os.ReadFile("../../contracts/sync.openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var contract struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &contract); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		target string
		args   any
	}{
		"message.send":       {"talk", sendInput{WorkspaceRef: "unverified", Text: "hello"}},
		"messages.read":      {"talk", chat.MarkMessagesReadInput{MessageIDs: []string{"first"}}},
		"conversation.stop":  {"talk", state.StopConversationInput{Version: strings.Repeat("a", 64)}},
		"run.stop":           {"run", map[string]string{"attemptEpoch": "attempt"}},
		"question.select":    {"question", map[string]string{}},
		"work.answer":        {"work", map[string]string{"questionId": "question", "text": "answer"}},
		"routine.control":    {"routine", map[string]any{"action": "pause", "expectedVersion": 1}},
		"routine.patch":      {"routine", map[string]any{"name": "New name", "expectedNameRevision": 1}},
		"approval.decide":    {"approval", map[string]string{"digest": "frozen", "decision": "approved"}},
		"connection.decide":  {"approval", map[string]string{"workItemId": "work"}},
		"bot.patch":          {"bot", map[string]any{"model": "current", "expectedRevision": 1}},
		"bot.model.set":      {"bot", map[string]any{"model": "current", "engine": "codex", "expectedEngine": "codex", "expectedConfigRevision": 1}},
		"bot.identity.patch": {"bot", map[string]string{"name": "Renamed"}},
		"bot.sidebar.move":   {"bot", map[string]string{"groupId": ""}},
		"bot.group.create":   {"", map[string]string{"name": "New group"}},
		"bot.group.rename":   {"group", map[string]string{"name": "Renamed"}},
		"bot.create":         {"", map[string]string{"name": "New Bot"}},
		"bot.delete":         {"bot", struct{}{}},
		"device.grant":       {other.id, map[string]any{"environmentPermissions": []string{"create_bot"}, "authorizationVersion": 1}},
		"handoff.start":      {"talk", sendInput{WorkspaceRef: "unverified", HandoffID: "handoff", Text: "hello"}},
		"command.cancel":     {"talk", map[string]string{"commandId": strings.Repeat("a", 32)}},
	}
	commands := contract.Components.Schemas["Command"].Properties["type"].Enum
	if len(commands) != len(cases) {
		t.Fatalf("contract has %d commands and %d authority cases", len(commands), len(cases))
	}
	for _, name := range commands {
		t.Run(name, func(t *testing.T) {
			c, ok := cases[name]
			if !ok {
				t.Fatal("the contract command has no authority case")
			}
			cmd := envelope(t, f, name, c.target, c.args)
			wantStatus(t, call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd)), 403)
		})
	}
}

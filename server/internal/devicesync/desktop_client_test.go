package devicesync

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	peerclient "yobo/server/internal/devicesync/client"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

func TestGroupDesktopAttachmentRangesReuseVerifiedTransport(t *testing.T) {
	host, guest := newFixture(t), newFixture(t)
	host.host.exec = groupTestExecution{host.host.exec}
	const content = "abcdefghijkl"
	file := state.StoredFile{LocalPath: filepath.Join(host.dir, "files", "attachment"), File: workspace.File{
		ID: "attachment", ConversationID: "talk", Name: "attachment", Size: int64(len(content)), Checksum: digest([]byte(content)),
	}}
	if err := os.WriteFile(file.LocalPath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	if err := host.store.Update("test.attachment", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, file)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var descriptors atomic.Int32
	var connections, nonces sync.Map
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sync/v1/descriptor" {
			descriptors.Add(1)
		}
		if strings.HasPrefix(r.URL.Path, "/sync/v1/files/") {
			binding, err := r.TLS.ExportKeyingMaterial(groupRequestExporter, nil, 32)
			if err != nil {
				t.Error(err)
			}
			connections.Store(string(binding), true)
			if nonce := r.Header.Get("X-Yobo-Nonce"); nonce == "" {
				t.Error("file range did not carry a device proof")
			} else if _, reused := nonces.LoadOrStore(nonce, true); reused {
				t.Error("file ranges reused a device proof")
			}
		}
		host.remote.ServeHTTP(w, r)
	}))
	t.Cleanup(upstream.Close)
	host.host.SetLANURL(upstream.URL)
	guest.host.SetLANURL("https://127.0.0.1:8443")
	for _, f := range []fixture{host, guest} {
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), http.StatusOK)
	}
	window := groupLocal(t, host, "POST", "/pairing", nil)
	wantStatus(t, window, http.StatusOK)
	pair := parseResponse[struct{ Code, Address string }](t, window)
	wantStatus(t, groupLocal(t, guest, "POST", "/join", pair), http.StatusOK)
	id := host.host.group.window.pending
	wantStatus(t, groupLocal(t, host, "POST", "/decision", map[string]any{"id": id, "approve": true}), http.StatusOK)
	guest.host.pollGroupPair(t.Context())
	status := parseResponse[struct{ Members []groupPeer }](t, groupLocal(t, guest, "GET", "", nil))
	if len(status.Members) != 1 {
		t.Fatalf("expected a paired host, got %+v", status.Members)
	}
	peer := status.Members[0]
	proxy := func(method, path, hostKey, rangeHeader string, data any) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/v1/device-sync/client/environments/"+peer.ID+"/sync/v1/"+path, jsonRequest(t, data))
		request.Header.Set("Range", rangeHeader)
		request.Header.Set("X-Yobo-Profile", peer.Profile)
		request.Header.Set("X-Yobo-Host-Key", hostKey)
		return call(guest.local, request)
	}
	requestRange := func(hostKey, value string) *httptest.ResponseRecorder {
		return proxy(http.MethodGet, "files/attachment/versions/"+file.Checksum+"?conversation=talk", hostKey, value, nil)
	}
	descriptors.Store(0)
	for index, tc := range []struct{ rangeHeader, content string }{
		{"bytes=0-3", "abcd"}, {"bytes=4-7", "efgh"}, {"bytes=8-11", "ijkl"}, {"bytes=4-7", "efgh"},
	} {
		if index == 1 {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			request := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/device-sync/client/environments/"+peer.ID+"/sync/v1/shell", nil)
			request.Header.Set("X-Yobo-Profile", peer.Profile)
			request.Header.Set("X-Yobo-Host-Key", peer.HostKey)
			call(guest.local, request)
		}
		response := requestRange(peer.HostKey, tc.rangeHeader)
		wantStatus(t, response, http.StatusPartialContent)
		if response.Body.String() != tc.content {
			t.Fatalf("%s returned %q, want %q", tc.rangeHeader, response.Body, tc.content)
		}
	}
	tlsConnections := 0
	connections.Range(func(_, _ any) bool { tlsConnections++; return true })
	if count := descriptors.Load(); count != 1 || tlsConnections != 1 {
		t.Errorf("four ranges used %d descriptor probes and %d file TLS sessions, want one each", count, tlsConnections)
	}
	wantStatus(t, requestRange("wrong-host-key", "bytes=0-3"), http.StatusConflict)

	var movedRequests, commands atomic.Int32
	var certificate atomic.Pointer[tls.Certificate]
	moved := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sync/v1/files/") {
			movedRequests.Add(1)
		}
		if r.URL.Path == "/sync/v1/commands" && r.Method == http.MethodPost {
			commands.Add(1)
			if saved := call(host.remote, r); saved.Code != http.StatusOK {
				t.Errorf("command returned HTTP %d before losing the response: %s", saved.Code, saved.Body)
			}
			connection, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_ = connection.Close()
			return
		}
		host.remote.ServeHTTP(w, r)
	}))
	moved.TLS = &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return certificate.Load(), nil }}
	moved.StartTLS()
	t.Cleanup(moved.Close)
	address := strings.Replace(moved.URL, "127.0.0.1", "localhost", 1)
	wantStatus(t, groupLocal(t, guest, "POST", "/members/"+peer.ID+"/address", map[string]string{"address": address}), http.StatusOK)
	wantStatus(t, requestRange(peer.HostKey, "bytes=0-3"), http.StatusPartialContent)
	if movedRequests.Load() != 1 {
		t.Fatalf("range did not use the updated route: %d requests", movedRequests.Load())
	}
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate.Store(&tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key})
	moved.CloseClientConnections()
	wantStatus(t, requestRange(peer.HostKey, "bytes=4-7"), http.StatusPartialContent)
	if movedRequests.Load() != 2 {
		t.Fatalf("expected one signed request after certificate rotation, got %d total", movedRequests.Load())
	}
	commandID := state.ID()
	create := map[string]any{"commandId": commandID, "environmentId": host.environment, "expectedDataEpoch": host.epoch,
		"type": "bot.create", "target": "", "payload": map[string]string{"name": "Target Bot", "engine": "codex", "color": "teal"}}
	wantStatus(t, proxy(http.MethodPost, "commands", peer.HostKey, "", create), http.StatusBadGateway)
	if commands.Load() != 1 {
		t.Fatalf("write was replayed after a lost response: %d requests", commands.Load())
	}
	receipt := proxy(http.MethodGet, "commands/"+commandID+"?expectedDataEpoch="+host.epoch, peer.HostKey, "", nil)
	wantStatus(t, receipt, http.StatusOK)
	if parseResponse[state.SyncReceipt](t, receipt).BotID == "" {
		t.Fatalf("could not recover the accepted write: %s", receipt.Body)
	}

	wantStatus(t, groupLocal(t, host, "DELETE", "/members/"+guest.environment, nil), http.StatusOK)
	wantStatus(t, requestRange(peer.HostKey, "bytes=4-7"), http.StatusForbidden)
	if movedRequests.Load() != 3 {
		t.Fatalf("the paired host did not enforce the revoked grant")
	}
}

func TestDesktopNativeConnectsToAuthorizedLANHost(t *testing.T) {
	source, client := newFixture(t), newFixture(t)
	var pairCount atomic.Int32
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("LAN profile received an account credential")
		}
		if r.URL.Path == "/sync/v1/pair" {
			pairCount.Add(1)
		}
		source.remote.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	source.host.LANURL = upstream.URL
	source.host.lanCA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))

	check := parseResponse[map[string]string](t, call(source.local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil)))
	request, err := http.NewRequest("POST", upstream.URL+"/sync/v1/https-check", strings.NewReader(`{"check":"`+check["check"]+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", upstream.URL)
	result, err := upstream.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	result.Body.Close()
	if result.StatusCode != http.StatusOK {
		t.Fatalf("HTTPS verification failed: %d", result.StatusCode)
	}
	pair := parseResponse[map[string]string](t, call(source.local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil)))
	stored, _ := source.store.Snapshot()
	key := stored.Sync.HostPublicKey
	proxy := func(method, path, hostKey, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/v1/device-sync/client/environments/"+source.environment+"/sync/v1/"+path, strings.NewReader(body))
		req.Header.Set("X-Yobo-Route", upstream.URL)
		req.Header.Set("X-Yobo-Host-Key", hostKey)
		req.Header.Set("X-Yobo-Profile", "lan")
		return call(client.local, req)
	}
	pairBody := `{"secret":"` + pair["secret"] + `","expectedDataEpoch":"` + source.epoch + `","name":"Native Desktop"}`
	untrusted := newTestDevice()
	wantStatus(t, proxy("POST", "pair", encoding.EncodeToString(untrusted.key.Public().(ed25519.PublicKey)), pairBody), 409)
	if pairCount.Load() != 0 {
		t.Fatal("pairing secret reached the unverified host")
	}
	wantStatus(t, proxy("POST", "pair", key, pairBody), 202)
	wantStatus(t, proxy("GET", "shell", key, ""), 403)
	wantStatus(t, proxy("GET", "descriptor?challenge=00000000000000000000000000000001", key, ""), 200)
	private, err := client.host.desktopDeviceKey("lan")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.host.desktopDeviceKey("owner-id"); err != nil {
		t.Fatal(err)
	}
	repeated, err := client.host.desktopDeviceKey("lan")
	if err != nil || !bytes.Equal(private, repeated) {
		t.Fatalf("device key changed: %v", err)
	}
	deviceID := digest(private.Public().(ed25519.PublicKey))
	wantStatus(t, call(source.local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+deviceID,
		strings.NewReader(`{"bots":{"bot":["view"]}}`))), 200)
	shell := proxy("GET", "shell", key, "")
	wantStatus(t, shell, 200)
	if !strings.Contains(shell.Body.String(), "Same Bot") || strings.Contains(shell.Body.String(), "Private") {
		t.Fatalf("unexpected authorized shell: %s", shell.Body)
	}
	conversation, run := state.ID(), state.ID()
	if err := source.store.Update("test.native.reads", conversation, "", func(st *state.State) error {
		st.Conversations = append(st.Conversations, chat.Conversation{ID: conversation, BotID: "bot"})
		st.Runs = append(st.Runs,
			state.Run{ID: run, ConversationID: conversation, BotID: "bot", Status: "failed", Updated: state.Now()},
			state.Run{ID: "pending-run", ConversationID: conversation, BotID: "bot", WorkItemID: "pending-work"})
		st.WorkItems = append(st.WorkItems, work.WorkItem{ID: "pending-work", ConversationID: conversation, BotID: "bot",
			ActiveRunID: "pending-run", Status: "waiting_connection", ConnectorPending: "access"})
		st.ConnectionRequests = append(st.ConnectionRequests, connectors.ConnectionRequest{ID: "access", BotID: "bot",
			WorkItemID: "pending-work", OriginRunID: "pending-run", Status: "pending", Expires: time.Now().Add(time.Hour).Format(time.RFC3339Nano)})
		st.Routines = append(st.Routines, routines.Routine{ID: "daily", BotID: "bot", ConversationID: conversation, Name: "Daily report"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const noticesPath = "lan-notifications"
	itemPath := "conversations/" + conversation + "/notification-items/" + run
	response := proxy("GET", noticesPath, key, "")
	wantStatus(t, response, http.StatusOK)
	items := parseResponse[[]map[string]string](t, response)
	if len(items) != 1 || items[0]["conversation"] != conversation || items[0]["item"] != run {
		t.Fatalf("unexpected native LAN notification locations: %v", items)
	}
	response = proxy("GET", itemPath, key, "")
	wantStatus(t, response, http.StatusOK)
	if item := parseResponse[notificationItem](t, response); item != (notificationItem{notificationRun, "failed"}) {
		t.Fatalf("unexpected native LAN notification status: %+v", item)
	}
	wantStatus(t, proxy("GET", noticesPath+"/other", key, ""), http.StatusBadRequest)

	for _, path := range []string{"connection-requests/access", "routines/daily"} {
		wantStatus(t, proxy("GET", path, key, ""), http.StatusForbidden)
		wantStatus(t, proxy("POST", path, key, "{}"), http.StatusBadRequest)
	}
	wantStatus(t, call(source.local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+deviceID,
		strings.NewReader(`{"bots":{"bot":["view","send","approve"]}}`))), 200)
	response = proxy("GET", "connection-requests/access", key, "")
	wantStatus(t, response, http.StatusOK)
	if item := parseResponse[map[string]any](t, response); item["status"] != "pending" {
		t.Fatalf("unexpected native connection request: %v", item)
	}
	response = proxy("GET", "routines/daily", key, "")
	wantStatus(t, response, http.StatusOK)
	if routine := parseResponse[routineConfig](t, response); routine.Name != "Daily report" {
		t.Fatalf("unexpected native routine config: %+v", routine)
	}
	wantStatus(t, call(source.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+deviceID, nil)), 200)
	wantStatus(t, proxy("GET", "shell", key, ""), 403)
	wantStatus(t, proxy("GET", noticesPath, key, ""), http.StatusForbidden)
	wantStatus(t, proxy("GET", itemPath, key, ""), http.StatusForbidden)
}

func TestDesktopNativeCachePartitionsAndErasesKeys(t *testing.T) {
	f := newFixture(t)
	profile := digest([]byte("alice"))
	other := digest([]byte("bob"))
	entry := "history/page-1"
	body := []byte("private attachment contents")
	cache := func(method, user, name string, value []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/v1/device-sync/client/cache/"+user+"/"+f.environment+"/"+name, bytes.NewReader(value))
		req.Header.Set("Content-Type", "application/octet-stream")
		return call(f.local, req)
	}
	wantStatus(t, cache("PUT", profile, entry, body), 204)
	read := cache("GET", profile, entry, nil)
	wantStatus(t, read, 200)
	if read.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(read.Body.Bytes(), body) {
		t.Fatalf("file cache changed data or mode: %v %q", read.Header(), read.Body)
	}
	wantStatus(t, cache("GET", other, entry, nil), 404)
	directory := filepath.Join(f.dir, "device-cache", profile, f.environment)
	filename := filepath.Join(directory, entry+".cache")
	ciphertext, err := peerclient.ReadCache(directory, entry)
	if err != nil || bytes.Contains(ciphertext, body) {
		t.Fatalf("disk data was missing or stored in clear text: %v", err)
	}
	wantStatus(t, cache("DELETE", profile, "", nil), 204)
	if _, err := os.Stat(filepath.Join(directory, "cache.sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partition database survived purge: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, ciphertext, 0600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, cache("GET", profile, entry, nil), 404)
}

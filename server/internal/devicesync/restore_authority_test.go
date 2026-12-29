package devicesync

import (
	"crypto/ed25519"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestOfflineRestoreCannotResurrectRevokedAuthorization(t *testing.T) {
	source := newFixture(t)
	configureTestLAN(t, source.host)
	phone, target, newPhone := newTestDevice(), newTestDevice(), newTestDevice()
	awaiting, pending := newTestDevice(), newTestDevice()
	target.id = state.ID()

	newPairing := func(local, remote http.Handler, origin string) string {
		t.Helper()
		check := parseResponse[map[string]string](t, call(local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil)))
		req := httptest.NewRequest("POST", origin+"/sync/v1/https-check", jsonRequest(t, check))
		req.Header.Set("Origin", origin)
		wantStatus(t, call(remote, req), 200)
		result := call(local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil))
		wantStatus(t, result, 200)
		return parseResponse[struct{ Secret string }](t, result).Secret
	}
	pair := func(remote http.Handler, device testDevice, secret, epoch string) *httptest.ResponseRecorder {
		return call(remote, device.request("POST", "/sync/v1/pair", source.environment, map[string]string{
			"secret": secret, "expectedDataEpoch": epoch, "name": "phone", "publicKey": encoding.EncodeToString(device.key.Public().(ed25519.PublicKey)),
		}))
	}
	approve := func(local http.Handler, device testDevice) {
		t.Helper()
		body := strings.NewReader(`{"bots":{"bot":["view"]},"environmentPermissions":[]}`)
		wantStatus(t, call(local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+device.id, body)), 200)
	}
	shell := func(remote http.Handler, device testDevice) *httptest.ResponseRecorder {
		return call(remote, device.request("GET", "/sync/v1/shell", source.environment, nil))
	}
	wantStatus(t, pair(source.remote, phone, newPairing(source.local, source.remote, source.host.LANURL), source.epoch), 202)
	approve(source.local, phone)
	wantStatus(t, shell(source.remote, phone), 200)
	wantStatus(t, pair(source.remote, awaiting, newPairing(source.local, source.remote, source.host.LANURL), source.epoch), 202)
	approve(source.local, awaiting)
	wantStatus(t, pair(source.remote, pending, newPairing(source.local, source.remote, source.host.LANURL), source.epoch), 202)
	oldCode := newPairing(source.local, source.remote, source.host.LANURL)

	refResponse := call(source.local, httptest.NewRequest("POST", "/v1/device-sync/references", jsonRequest(t, map[string]string{
		"conversationId": "talk", "targetEnvironmentId": target.id, "targetPublicKey": encoding.EncodeToString(target.key.Public().(ed25519.PublicKey)),
	})))
	wantStatus(t, refResponse, 201)
	before, _ := source.store.Snapshot()
	var referenceID string
	for id := range before.Sync.References {
		referenceID = id
	}
	readReference := func(remote http.Handler) *httptest.ResponseRecorder {
		return call(remote, target.request("GET", "/sync/v1/references/"+referenceID+"/history", source.environment, nil))
	}
	wantStatus(t, readReference(source.remote), 200)

	backup := filepath.Join(t.TempDir(), "before-revocation.sqlite")
	writeRestoreBackup(t, source.dir, backup)
	wantStatus(t, call(source.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+phone.id, nil)), 200)
	wantStatus(t, call(source.local, httptest.NewRequest("DELETE", "/v1/device-sync/references/"+referenceID, nil)), 200)
	wantStatus(t, shell(source.remote, phone), 403)
	wantStatus(t, readReference(source.remote), 403)
	source.host.StopLAN()
	if err := source.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreDatabase(source.dir, backup); err != nil {
		t.Fatal(err)
	}
	restored, err := state.Open(source.dir, func() state.State { return state.State{} }, func(*state.State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	after, _ := restored.Snapshot()
	if after.Sync.EnvironmentID != source.environment || after.Sync.DataEpoch == source.epoch || after.Sync.RecoveryID == "" {
		t.Fatal("restore did not retain the host and rotate the data epoch")
	}
	host := New(t.Context(), restored, source.host.vault, nil)
	if err := host.StartLAN(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.StopLAN)
	remote, local := host.RemoteHandler(), http.NewServeMux()
	host.RegisterLocal(local)
	wantStatus(t, shell(remote, phone), 403)
	wantStatus(t, readReference(remote), 403)
	wantStatus(t, pair(remote, newPhone, oldCode, source.epoch), 403)

	share := strings.NewReader(`{"enabled":true,"name":"A","bots":["bot"]}`)
	wantStatus(t, call(local, httptest.NewRequest("POST", "/v1/device-sync/sharing", share)), 200)
	freshCode := newPairing(local, remote, host.LANURL)
	wantStatus(t, shell(remote, phone), 403)
	wantStatus(t, shell(remote, pending), 403)
	invalid := awaiting
	invalid.key = newTestDevice().key
	wantStatus(t, shell(remote, invalid), 403)
	denial := shell(remote, awaiting)
	wantStatus(t, denial, 409)
	if got := parseResponse[map[string]string](t, denial)["error"]; got != "device_reapproval_required" {
		t.Fatalf("error = %q", got)
	}
	wantStatus(t, call(local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+awaiting.id, nil)), 200)
	wantStatus(t, shell(remote, awaiting), 403)
	wantStatus(t, readReference(remote), 403)
	wantStatus(t, pair(remote, newPhone, oldCode, after.Sync.DataEpoch), 403)
	wantStatus(t, pair(remote, newPhone, freshCode, after.Sync.DataEpoch), 202)
	wantStatus(t, shell(remote, newPhone), 403)
	approve(local, newPhone)
	wantStatus(t, shell(remote, newPhone), 200)
}

func writeRestoreBackup(t *testing.T, dir, backup string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	_, backupErr := db.Exec("VACUUM INTO ?", backup)
	if err := db.Close(); err != nil || backupErr != nil {
		t.Fatalf("backup=%v close=%v", backupErr, err)
	}
}

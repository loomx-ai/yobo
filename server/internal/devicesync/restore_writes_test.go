package devicesync

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/state"
)

func TestRestoredHostRejectsOriginalWritesAfterDeviceReapproval(t *testing.T) {
	f := newFixture(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	if err := f.host.configureLAN(lanConfig{Address: "127.0.0.1", Port: port}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.host.StopLAN)
	device := newTestDevice()
	device.origin = desktopOrigin
	lanURL := f.host.LANURL
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(f.host.lanCA)) {
		t.Fatal("invalid LAN CA")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	invoke := func(method, path string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		req := device.request(method, path, f.environment, payload)
		req.Host = strings.TrimPrefix(lanURL, "https://")
		req.URL.Scheme, req.URL.Host, req.RequestURI = "https", req.Host, ""
		if path == "/sync/v1/https-check" {
			req.Header = http.Header{"Origin": {lanURL}}
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out := httptest.NewRecorder()
		out.WriteHeader(res.StatusCode)
		if _, err := io.Copy(out, res.Body); err != nil {
			t.Fatal(err)
		}
		return out
	}
	approve := func(local http.Handler, epoch string, pendingStatus int) {
		t.Helper()
		check := parseResponse[map[string]string](t, call(local, httptest.NewRequest("POST", "/v1/device-sync/https-check", nil)))
		wantStatus(t, invoke("POST", "/sync/v1/https-check", check), 200)
		code := call(local, httptest.NewRequest("POST", "/v1/device-sync/pairing", nil))
		wantStatus(t, code, 200)
		secret := parseResponse[struct{ Secret string }](t, code).Secret
		wantStatus(t, invoke("POST", "/sync/v1/pair", map[string]string{
			"secret": secret, "expectedDataEpoch": epoch, "name": "B",
			"publicKey": encoding.EncodeToString(device.key.Public().(ed25519.PublicKey)),
		}), 202)
		wantStatus(t, invoke("GET", "/sync/v1/shell", nil), pendingStatus)
		grant := strings.NewReader(`{"bots":{"bot":["view","send","files"]},"environmentPermissions":[]}`)
		wantStatus(t, call(local, httptest.NewRequest("POST", "/v1/device-sync/devices/"+device.id, grant)), 200)
		wantStatus(t, invoke("GET", "/sync/v1/shell", nil), 200)
	}
	prepareUpload := func(id, epoch string) {
		t.Helper()
		data := []byte("upload bytes")
		wantStatus(t, invoke("POST", "/sync/v1/uploads", map[string]any{
			"uploadId": id, "expectedDataEpoch": epoch, "conversationId": "talk", "name": "attachment.txt", "size": len(data), "checksum": digest(data),
		}), 200)
		wantStatus(t, invoke("PATCH", "/sync/v1/uploads/"+id+"?offset=0&expectedDataEpoch="+epoch, data), 200)
	}
	approve(f.local, f.epoch, 403)
	uploadID := state.ID()
	prepareUpload(uploadID, f.epoch)
	backup := filepath.Join(t.TempDir(), "before-send.sqlite")
	writeRestoreBackup(t, f.dir, backup)

	makeCommand := func(epoch, text string) command {
		t.Helper()
		detail := invoke("GET", "/sync/v1/conversations/talk", nil)
		wantStatus(t, detail, 200)
		view := parseResponse[struct {
			WorkspaceRef      string
			ExecutionRevision uint64
		}](t, detail)
		if view.WorkspaceRef == "" {
			t.Fatal("device did not receive an authorized workspace reference")
		}
		cmd := envelope(t, f, "message.send", "talk", map[string]any{
			"text": text, "workspaceRef": view.WorkspaceRef, "executionRevision": view.ExecutionRevision,
		})
		cmd.Epoch = epoch
		return cmd
	}
	original := makeCommand(f.epoch, "Late message from B")
	originalCompletion := map[string]string{"expectedDataEpoch": f.epoch}
	receiptPath := "/sync/v1/commands/" + original.ID + "?expectedDataEpoch="
	uploadPath := "/sync/v1/uploads/" + uploadID + "/complete"
	wantStatus(t, invoke("GET", receiptPath+f.epoch, nil), 404)

	f.host.StopLAN()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreDatabase(f.dir, backup); err != nil {
		t.Fatal(err)
	}
	restored, err := state.Open(f.dir, func() state.State { return state.State{} }, func(*state.State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	svc := execution.New(t.Context(), f.dir, restored, nil, nil, eventtasks.Sources{})
	host := New(t.Context(), restored, f.host.vault, svc)
	host.DataDir = f.dir
	if err := host.StartLAN(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.StopLAN)
	st, _ := restored.Snapshot()
	epoch := st.Sync.DataEpoch
	if st.Sync.EnvironmentID != f.environment || epoch == f.epoch || host.LANURL != lanURL {
		t.Fatal("restore did not retain the LAN origin and host identity or rotate the data epoch")
	}
	wantStatus(t, invoke("GET", "/sync/v1/shell", nil), 403)
	local := http.NewServeMux()
	host.RegisterLocal(local)
	share := strings.NewReader(`{"enabled":true,"name":"A","bots":["bot"]}`)
	wantStatus(t, call(local, httptest.NewRequest("POST", "/v1/device-sync/sharing", share)), 200)
	assertReapproval := func(res *httptest.ResponseRecorder) {
		t.Helper()
		wantStatus(t, res, 409)
		if got := parseResponse[map[string]string](t, res)["error"]; got != "device_reapproval_required" {
			t.Fatalf("error = %q", got)
		}
	}
	assertReapproval(invoke("GET", "/sync/v1/shell", nil))
	assertReapproval(invoke("POST", "/sync/v1/commands", original))
	assertReapproval(invoke("POST", uploadPath, originalCompletion))
	approve(local, epoch, 409)
	assertEpochConflict := func(res *httptest.ResponseRecorder) {
		t.Helper()
		wantStatus(t, res, 409)
		if got := parseResponse[map[string]string](t, res)["error"]; got != state.ErrSyncEpoch.Error() {
			t.Fatalf("error = %q", got)
		}
	}
	checkStaleWrites := func() {
		t.Helper()
		before, cursor := restored.Snapshot()
		assertEpochConflict(invoke("POST", "/sync/v1/commands", original))
		assertEpochConflict(invoke("POST", uploadPath, originalCompletion))
		wantStatus(t, invoke("GET", receiptPath+epoch, nil), 404)
		svc.DispatchNext()
		after, next := restored.Snapshot()
		published, err := os.ReadDir(filepath.Join(f.dir, "files"))
		if err != nil {
			t.Fatal(err)
		}
		if len(after.Messages) != len(before.Messages) || len(after.Files) != len(before.Files) || len(published) != 0 || len(after.Runs) != len(before.Runs) || next != cursor {
			t.Fatalf("stale writes changed state: %d→%d messages, %d→%d files (%d on disk), %d→%d runs, sequence %d→%d",
				len(before.Messages), len(after.Messages), len(before.Files), len(after.Files), len(published), len(before.Runs), len(after.Runs), cursor, next)
		}
		select {
		case <-svc.Wakeups():
			t.Fatal("stale writes woke the scheduler")
		default:
		}
	}
	checkStaleWrites()

	if err := svc.ClearEnvironmentHold(true, st.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-svc.Wakeups():
	default:
		t.Fatal("acknowledging recovery did not wake the scheduler")
	}
	checkStaleWrites()
	currentUploadID := state.ID()
	prepareUpload(currentUploadID, epoch)
	wantStatus(t, invoke("POST", "/sync/v1/uploads/"+currentUploadID+"/complete", map[string]string{"expectedDataEpoch": epoch}), 200)
	result := invoke("POST", "/sync/v1/commands", makeCommand(epoch, "New message from B"))
	wantStatus(t, result, 200)
	if value := parseResponse[state.SyncReceipt](t, result); !value.StartedRun || value.RunID == "" || value.MessageID == "" {
		t.Fatalf("current command did not create a Run and a message: %+v", value)
	}
	select {
	case <-svc.Wakeups():
	default:
		t.Fatal("current command did not wake the scheduler")
	}
	t.Log("Both original writes returned 409 before and after recovery release. No new messages, published files, Runs, commits, or scheduler wakes. Current writes succeeded.")
}

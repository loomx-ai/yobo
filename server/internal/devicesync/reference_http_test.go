package devicesync

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func TestReferenceAcrossHostsPagesAndDownloadsWithinAuthorization(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	source := httptest.NewTLSServer(a.remote)
	t.Cleanup(source.Close)
	a.host.mu.Lock()
	a.host.LANURL = source.URL
	a.host.lanCA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: source.Certificate().Raw}))
	a.host.mu.Unlock()
	target := httptest.NewServer(b.remote)
	t.Cleanup(target.Close)
	aLocal, bLocal := httptest.NewServer(a.local), httptest.NewServer(b.local)
	t.Cleanup(aLocal.Close)
	t.Cleanup(bLocal.Close)
	device := newTestDevice()
	b.addDevice(t, device, []string{state.SyncView})
	original := []byte("0123456789")
	checksum := digest(original)
	attachment := filepath.Join(a.dir, "note.txt")
	if err := os.WriteFile(attachment, original, 0600); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	when := func(i int) string { return base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano) }
	if err := a.store.Update("test.reference.messages", "talk", "", func(st *state.State) error {
		st.Messages[0].Created = when(-1)
		st.Messages[0].Files = []string{"note"}
		for i := 0; i <= referencePageSize+1; i++ {
			st.Messages = append(st.Messages, chat.Message{ID: fmt.Sprintf("inside-%02d", i), ConversationID: "talk", Role: "user",
				Text: fmt.Sprintf("visible message %02d", i), Created: when(i)})
		}
		st.Messages[len(st.Messages)-2].Files = []string{"note"}
		st.Messages = append(st.Messages, chat.Message{ID: "exchange", ConversationID: "talk", Role: "assistant", Text: "hidden exchange",
			Created: when(45), ExchangeKind: "delegation"})
		st.Files = append(st.Files, state.StoredFile{File: workspace.File{ID: "note", ConversationID: "talk", Name: "note.txt", Size: int64(len(original)),
			Kind: "attachment", Checksum: checksum, Created: when(1)}, LocalPath: attachment})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sourceState, _ := a.store.Snapshot()
	targetState, _ := b.store.Snapshot()
	grant := func(files, includeNew bool, before string) string {
		t.Helper()
		created := referenceHTTPRequest(t, aLocal.URL, httptest.NewRequest("POST", "/v1/device-sync/references",
			jsonRequest(t, map[string]any{"conversationId": "talk", "targetEnvironmentId": b.environment, "targetPublicKey": targetState.Sync.HostPublicKey,
				"from": when(0), "before": before, "includeNew": includeNew, "files": files, "lifetimeSeconds": 3600})))
		wantStatus(t, created, 201)
		ticket := parseResponse[signedPackage](t, created)
		imported := referenceHTTPRequest(t, bLocal.URL, httptest.NewRequest("POST", "/v1/device-sync/references/import",
			jsonRequest(t, map[string]any{"botId": "bot", "sourcePublicKey": sourceState.Sync.HostPublicKey, "reference": ticket})))
		wantStatus(t, imported, 201)
		return parseResponse[map[string]string](t, imported)["handoffId"]
	}
	bounded, withNew := grant(true, false, when(referencePageSize+1)), grant(false, true, "")
	frozen, liveWithFiles := grant(true, false, ""), grant(true, true, "")
	if err := a.store.Update("test.reference.later", "talk", "", func(st *state.State) error {
		st.Message("inside-50").Text = "amended historical message"
		st.Messages = append(st.Messages,
			chat.Message{ID: "new", ConversationID: "talk", Role: "user", Text: "later message", Created: state.Now()},
			chat.Message{ID: "late-reply", ConversationID: "talk", Role: "assistant", Text: "committed after the grant", Created: when(40), Files: []string{"note"}},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func(id string, query url.Values, byteRange string) *httptest.ResponseRecorder {
		t.Helper()
		path := "/sync/v1/handoffs/" + id
		if encoded := query.Encode(); encoded != "" {
			path += "?" + encoded
		}
		req := device.request("GET", path, b.environment, nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		return referenceHTTPRequest(t, target.URL, req)
	}
	page := func(id string, cursor string) referencePage {
		t.Helper()
		response := read(id, url.Values{"before": {cursor}}, "")
		wantStatus(t, response, 200)
		return parseResponse[referencePage](t, response)
	}
	first := page(bounded, "")
	if first.Before == "" || len(strings.Split(first.Context, "\n")) != referencePageSize || len(first.Files) != 0 ||
		strings.Contains(first.Context, "inside-00") || strings.Contains(first.Context, "inside-51") ||
		strings.Contains(first.Context, "private text") || strings.Contains(first.Context, "hidden exchange") || strings.Contains(first.Context, "later message") {
		t.Fatalf("unexpected initial reference page: %+v", first)
	}
	older := page(bounded, first.Before)
	if older.Before != "" || !strings.Contains(older.Context, "inside-00") || strings.Contains(older.Context, "inside-01") || strings.Contains(older.Context, "first") {
		t.Fatalf("unexpected older reference page: %+v", older)
	}
	if !strings.Contains(page(withNew, "").Context, "later message") || strings.Contains(page(frozen, "").Context, "later message") {
		t.Fatal("future message authorization was not enforced")
	}
	if snapshot := page(frozen, ""); strings.Contains(snapshot.Context, "committed after the grant") ||
		!strings.Contains(snapshot.Context, "amended historical message") {
		t.Fatalf("fixed reference did not preserve its committed membership: %+v", snapshot)
	}
	if !strings.Contains(page(liveWithFiles, "").Context, "committed after the grant") {
		t.Fatal("live reference missed the newly committed reply")
	}
	params := url.Values{"file": {"note"}, "message": {"inside-50"}, "version": {checksum}}
	wantStatus(t, read(bounded, params, "bytes=2-5"), 403)
	b.addDevice(t, device, []string{state.SyncView, state.SyncFiles, state.SyncSend})
	lateAttachment := url.Values{"file": {"note"}, "message": {"late-reply"}, "version": {checksum}}
	wantStatus(t, read(frozen, lateAttachment, "bytes=2-5"), 403)
	wantStatus(t, read(liveWithFiles, lateAttachment, "bytes=2-5"), 206)
	if files := page(bounded, "").Files; len(files) != 1 || files[0].Checksum != checksum || files[0].Message != "inside-50" {
		t.Fatalf("unexpected authorized attachments: %+v", files)
	}
	wantStatus(t, read(withNew, params, "bytes=2-5"), 403)
	inaccessible := url.Values{"file": {"note"}, "message": {"first"}, "version": {checksum}}
	wantStatus(t, read(bounded, inaccessible, "bytes=2-5"), 403)
	rangeResult := read(bounded, params, "bytes=2-5")
	wantStatus(t, rangeResult, 206)
	if rangeResult.Body.String() != "2345" || rangeResult.Header().Get("ETag") != `"`+checksum+`"` || rangeResult.Header().Get("Content-Range") != "bytes 2-5/10" {
		t.Fatalf("incompatible byte range: %s %v", rangeResult.Body, rangeResult.Header())
	}
	client := newFixture(t)
	nativeTarget := httptest.NewTLSServer(b.remote)
	t.Cleanup(nativeTarget.Close)
	nativeLocal := httptest.NewServer(client.local)
	t.Cleanup(nativeLocal.Close)
	key, err := client.host.desktopDeviceKey("lan")
	if err != nil {
		t.Fatal(err)
	}
	b.addDevice(t, testDevice{id: digest(key.Public().(ed25519.PublicKey)), key: key, origin: desktopOrigin}, []string{state.SyncView, state.SyncFiles})
	nativeDownload := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/v1/device-sync/client/environments/"+b.environment+"/sync/v1/handoffs/"+bounded+"?"+params.Encode(), nil)
		req.Header.Set("X-Yobo-Route", nativeTarget.URL)
		req.Header.Set("X-Yobo-Host-Key", targetState.Sync.HostPublicKey)
		req.Header.Set("X-Yobo-Profile", "lan")
		req.Header.Set("Range", "bytes=2-5")
		req.Header.Set("If-Range", `"`+checksum+`"`)
		return referenceHTTPRequest(t, nativeLocal.URL, req)
	}
	native := nativeDownload()
	wantStatus(t, native, 206)
	if native.Body.String() != "2345" || native.Header().Get("ETag") != `"`+checksum+`"` {
		t.Fatalf("native attachment did not preserve the authorized range: %s %v", native.Body, native.Header())
	}
	if err := a.store.Update("test.reference.expire", "talk", "", func(st *state.State) error {
		ref := st.Sync.References[frozen]
		ref.Expires = time.Now().Unix() - 1
		st.Sync.References[frozen] = ref
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, read(frozen, nil, ""), 410)
	workspaceRef := b.detail(t, device)["workspaceRef"]
	start := func(command command) *httptest.ResponseRecorder {
		t.Helper()
		return referenceHTTPRequest(t, target.URL, device.request("POST", "/sync/v1/commands", b.environment, command))
	}
	startWork := func(id string) command {
		return envelope(t, b, "handoff.start", "talk", map[string]any{
			"text": "Continue with my latest request", "workspaceRef": workspaceRef, "handoffId": id,
		})
	}
	wantStatus(t, start(startWork(frozen)), 410)
	request := startWork(withNew)
	wantStatus(t, start(request), 200)
	wantStatus(t, start(request), 200)
	wantStatus(t, start(startWork(withNew)), 409)
	started, _ := b.store.Snapshot()
	if len(started.WorkItems) != 1 || len(started.Runs) != 1 || started.Runs[0].Goal != "Continue with my latest request" ||
		started.Runs[0].Input != "" {
		t.Fatalf("the reference did not start a single independent work item without storing the history: %+v", started.Runs)
	}
	newer, err := b.host.ReadWorkReference(t.Context(), started.WorkItems[0].ID, state.SyncReferenceInput{})
	if err != nil || !strings.Contains(newer, "later message") || strings.Contains(newer, "hidden exchange") {
		t.Fatal("execution did not receive the current authorized page", newer, err)
	}
	second := start(startWork(bounded))
	wantStatus(t, second, 200)
	workID := parseResponse[state.SyncReceipt](t, second).WorkID
	olderForWork, err := b.host.ReadWorkReference(t.Context(), workID, state.SyncReferenceInput{Before: first.Before})
	if err != nil || !strings.Contains(olderForWork, "inside-00") || strings.Contains(olderForWork, "inside-01") {
		t.Fatal("execution did not receive the authorized older page", olderForWork, err)
	}
	fileInput := state.SyncReferenceInput{File: "note", Message: "inside-50", Version: checksum, Offset: 2}
	fileForWork, err := b.host.ReadWorkReference(t.Context(), workID, fileInput)
	if err != nil || !strings.Contains(fileForWork, `"content":"23456789"`) {
		t.Fatal("execution did not receive the authorized attachment bytes", fileForWork, err)
	}
	b.addDevice(t, device, []string{state.SyncView, state.SyncSend})
	if _, err := b.host.ReadWorkReference(t.Context(), workID, fileInput); err == nil {
		t.Fatal("execution read an attachment after target permission was withdrawn")
	}
	b.addDevice(t, device, []string{state.SyncView, state.SyncFiles, state.SyncSend})
	localHandoffPath := "/v1/device-sync/client/conversations/talk/handoffs"
	localRead := func(path, byteRange string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", localHandoffPath+path, nil)
		req.Header.Set("Range", byteRange)
		return referenceHTTPRequest(t, bLocal.URL, req)
	}
	localPage := localRead("/"+liveWithFiles, "")
	wantStatus(t, localPage, 200)
	if !strings.Contains(localPage.Body.String(), "later message") {
		t.Fatal(localPage.Body.String())
	}
	localFile := localRead("/"+liveWithFiles+"?"+params.Encode(), "bytes=2-5")
	wantStatus(t, localFile, 206)
	if localFile.Body.String() != "2345" {
		t.Fatal(localFile.Body.String())
	}
	localDetail := parseResponse[map[string]any](t, localRead("", ""))
	localStart := referenceHTTPRequest(t, bLocal.URL, httptest.NewRequest("POST", localHandoffPath+"/"+liveWithFiles+"/start", jsonRequest(t, map[string]any{
		"commandId": "local-reference", "expectedDataEpoch": b.epoch, "workspaceRef": localDetail["workspaceRef"],
		"executionRevision": localDetail["executionRevision"], "text": "Start a local Work from the reference",
	})))
	wantStatus(t, localStart, 200)
	localWork := parseResponse[state.SyncReceipt](t, localStart).WorkID
	if file, err := b.host.ReadWorkReference(t.Context(), localWork, fileInput); err != nil || !strings.Contains(file, `"content":"23456789"`) {
		t.Fatal("local execution did not receive the authorized attachment bytes", file, err)
	}
	if err := os.WriteFile(attachment, []byte("012345ABCD"), 0600); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, read(bounded, params, "bytes=6-9"), 409)
	if _, err := b.host.ReadWorkReference(t.Context(), workID, fileInput); err == nil {
		t.Fatal("execution read a changed file version")
	}
	wantStatus(t, referenceHTTPRequest(t, aLocal.URL, httptest.NewRequest("DELETE", "/v1/device-sync/references/"+bounded, nil)), 200)
	wantStatus(t, read(bounded, params, "bytes=6-9"), 403)
	wantStatus(t, nativeDownload(), 403)
	wantStatus(t, read(bounded, url.Values{"before": {first.Before}}, ""), 403)
	if _, err := b.host.ReadWorkReference(t.Context(), workID, state.SyncReferenceInput{}); err == nil {
		t.Fatal("execution read a revoked reference")
	}
	wantStatus(t, referenceHTTPRequest(t, aLocal.URL, httptest.NewRequest("DELETE", "/v1/device-sync/references/"+liveWithFiles, nil)), 200)
	wantStatus(t, localRead("/"+liveWithFiles, ""), 403)
	if _, err := b.host.ReadWorkReference(t.Context(), localWork, state.SyncReferenceInput{}); err == nil {
		t.Fatal("local execution read a revoked reference")
	}
	source.Close()
	wantStatus(t, read(withNew, nil, ""), 503)
}

func jsonRequest(t *testing.T, data any) *bytes.Reader {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(raw)
}

func referenceHTTPRequest(t *testing.T, base string, input *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), input.Method, base+input.URL.RequestURI(), input.Body)
	if err != nil {
		t.Fatal(err)
	}
	r.Header = input.Header.Clone()
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := httptest.NewRecorder()
	out.HeaderMap = res.Header.Clone()
	out.WriteHeader(res.StatusCode)
	if _, err := io.Copy(out, res.Body); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRestoredHostRequiresReferenceForItsCurrentDataEpoch(t *testing.T) {
	source, target := newFixture(t), newFixture(t)
	listener := httptest.NewTLSServer(source.remote)
	t.Cleanup(listener.Close)
	source.host.mu.Lock()
	source.host.LANURL = listener.URL
	source.host.lanCA = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: listener.Certificate().Raw}))
	source.host.mu.Unlock()
	a, _ := source.store.Snapshot()
	b, _ := target.store.Snapshot()
	grant := func(epoch string) signedPackage {
		t.Helper()
		input := map[string]string{"conversationId": "talk", "targetEnvironmentId": target.environment,
			"targetPublicKey": b.Sync.HostPublicKey, "targetDataEpoch": epoch}
		result := call(source.local, httptest.NewRequest("POST", "/v1/device-sync/references", jsonRequest(t, input)))
		wantStatus(t, result, 201)
		return parseResponse[signedPackage](t, result)
	}
	importGrant := func(parcel signedPackage) *httptest.ResponseRecorder {
		t.Helper()
		input := map[string]any{"botId": "bot", "sourcePublicKey": a.Sync.HostPublicKey, "reference": parcel}
		return call(target.local, httptest.NewRequest("POST", "/v1/device-sync/references/import", jsonRequest(t, input)))
	}
	legacy := grant("")
	previous := grant(target.epoch)
	wantStatus(t, importGrant(previous), 201)
	target = restoreHandoffFixture(t, target)
	share := strings.NewReader(`{"enabled":true,"name":"B","bots":["bot"]}`)
	wantStatus(t, call(target.local, httptest.NewRequest("POST", "/v1/device-sync/sharing", share)), 200)
	for _, parcel := range []signedPackage{legacy, previous} {
		result := importGrant(parcel)
		wantStatus(t, result, 409)
		if errorCode := parseResponse[map[string]string](t, result)["error"]; errorCode != state.ErrSyncEpoch.Error() {
			t.Fatalf("previous package returned %s", errorCode)
		}
	}
	fresh := importGrant(grant(target.epoch))
	wantStatus(t, fresh, 201)
	device := newTestDevice()
	target.addDevice(t, device, []string{state.SyncView})
	id := parseResponse[map[string]string](t, fresh)["handoffId"]
	page := call(target.remote, device.request("GET", "/sync/v1/handoffs/"+id, target.environment, nil))
	wantStatus(t, page, 200)
	if !strings.Contains(parseResponse[referencePage](t, page).Context, "hello") {
		t.Fatal("current read-only reference did not reach the source over TLS")
	}
}

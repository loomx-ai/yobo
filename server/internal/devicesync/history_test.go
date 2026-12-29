package devicesync

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func BenchmarkDownload20MiBAttachmentRanges(b *testing.B) {
	f, d := newFixture(b), newTestDevice()
	f.addDevice(b, d, []string{state.SyncView, state.SyncFiles})
	content := bytes.Repeat([]byte("abcdefghijklmnop"), workspace.MaxAttachmentBytes/16)
	file := state.StoredFile{LocalPath: filepath.Join(f.dir, "files", "attachment"), File: workspace.File{
		ID: "attachment", ConversationID: "talk", Name: "attachment", Size: int64(len(content)), Checksum: digest(content),
	}}
	if err := os.WriteFile(file.LocalPath, content, 0600); err != nil {
		b.Fatal(err)
	}
	if err := f.store.Update("test.attachment_ranges", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, file)
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	path := "/sync/v1/files/attachment/versions/" + file.Checksum + "?conversation=talk"
	b.SetBytes(int64(len(content)))
	modified := time.Now()
	for b.Loop() {
		b.StopTimer()
		modified = modified.Add(time.Second)
		if err := os.Chtimes(file.LocalPath, modified, modified); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		for offset := 0; offset < len(content); offset += 1 << 20 {
			end := offset + (1 << 20)
			request := d.request(http.MethodGet, path, f.environment, nil)
			request.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, end-1))
			response := call(f.remote, request)
			if response.Code != http.StatusPartialContent || !bytes.Equal(response.Body.Bytes(), content[offset:end]) {
				b.Fatalf("range at %d returned HTTP %d and %d bytes", offset, response.Code, response.Body.Len())
			}
		}
	}
}

type snapshotPage struct {
	Before string `json:"before"`
	Items  []struct {
		state.SyncObject
		Unchanged bool `json:"unchanged"`
	} `json:"items"`
}

func TestExpiredHistoryReusesOnlyCurrentRevisionsAndRetainsAuthorizedFileVersions(t *testing.T) {
	f, d, other := newFixture(t), newTestDevice(), newTestDevice()
	for _, device := range []testDevice{d, other} {
		f.addDevice(t, device, []string{state.SyncView, state.SyncFiles})
	}
	path := "/sync/v1/conversations/talk/history-snapshots"
	request := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		return call(f.remote, d.request(method, path, f.environment, body))
	}
	create := func() state.SyncHistory {
		t.Helper()
		res := request("POST", path, map[string]any{"expectedDataEpoch": f.epoch, "files": true})
		wantStatus(t, res, 201)
		return parseResponse[state.SyncHistory](t, res)
	}
	filePath := filepath.Join(f.dir, "files", "mutable.txt")
	file := func(text string) state.StoredFile {
		t.Helper()
		if err := os.WriteFile(filePath, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return state.StoredFile{LocalPath: filePath, File: workspace.File{ID: "attachment", ConversationID: "talk",
			Name: "mutable.txt", Size: int64(len(text)), Checksum: digest([]byte(text)), Created: "2026-01-01T00:01:00Z"}}
	}
	original := file("before")
	if err := f.store.Update("test.history.start", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, original)
		for i := range 51 {
			id := fmt.Sprintf("message-%02d", i)
			st.Messages = append(st.Messages, chat.Message{ID: id, ConversationID: "talk", Text: id,
				Created: time.Date(2026, 1, 1, 0, i+3, 0, 0, time.UTC).Format(time.RFC3339Nano)})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	snapshot := create()
	secondLease := create()
	oldEndpoint := path + "/" + snapshot.ID
	if len(snapshot.ManifestDigest) != 64 || snapshot.ManifestDigest != secondLease.ManifestDigest || snapshot.FirstPageToken == "" {
		t.Fatalf("identical snapshot rows must have the same manifest and return a first page token: %+v %+v", snapshot, secondLease)
	}
	wrongToken := request("GET", oldEndpoint+"?before="+url.QueryEscape(secondLease.FirstPageToken), nil)
	wantStatus(t, wrongToken, 410)
	initial := request("GET", oldEndpoint+"?before="+url.QueryEscape(snapshot.FirstPageToken), nil)
	wantStatus(t, initial, 200)
	first := parseResponse[snapshotPage](t, initial)
	if len(first.Items) != 50 || first.Before == "" || snapshot.Device != d.id {
		t.Fatalf("wrong first page or device: %d %s %s", len(first.Items), first.Before, snapshot.Device)
	}

	replacement := file("after")
	if err := f.store.Update("test.history.edit", "talk", "", func(st *state.State) error {
		st.Files[len(st.Files)-1] = replacement
		for i := range st.Messages {
			if st.Messages[i].ID == "message-47" || st.Messages[i].ID == "message-00" {
				st.Messages[i].Text = "edited " + st.Messages[i].ID
			}
		}
		st.Messages = slices.DeleteFunc(st.Messages, func(message chat.Message) bool { return message.ID == "message-46" })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	second := request("GET", oldEndpoint+"?before="+url.QueryEscape(first.Before), nil)
	wantStatus(t, second, 200)
	if !strings.Contains(second.Body.String(), "message-00") || strings.Contains(second.Body.String(), "edited message-00") {
		t.Fatalf("second page did not remain at its original waterline: %s", second.Body)
	}
	attachment := func(snapshotID, checksum string) string {
		return "/sync/v1/files/attachment/versions/" + checksum + "?snapshot=" + snapshotID + "&conversation=talk"
	}
	oldFile := request("GET", attachment(snapshot.ID, original.Checksum), nil)
	wantStatus(t, oldFile, 200)
	if oldFile.Body.String() != "before" {
		t.Fatal(oldFile.Body)
	}
	partialRequest := d.request("GET", attachment(snapshot.ID, original.Checksum), f.environment, nil)
	partialRequest.Header.Set("Range", "bytes=1-3")
	partial := call(f.remote, partialRequest)
	wantStatus(t, partial, 206)
	if partial.Body.String() != "efo" || partial.Header().Get("Content-Range") != "bytes 1-3/6" {
		t.Fatalf("wrong file range: %q %q", partial.Body, partial.Header().Get("Content-Range"))
	}
	wantStatus(t, call(f.remote, other.request("GET", attachment(snapshot.ID, original.Checksum), f.environment, nil)), 410)
	wantStatus(t, request("GET", "/sync/v1/files/attachment/versions/"+original.Checksum, nil), 403)
	wantStatus(t, request("POST", oldEndpoint, map[string]string{"expectedDataEpoch": f.epoch}), 200)
	changes := request("GET", oldEndpoint+"?after="+strconv.FormatInt(snapshot.Sequence, 10), nil)
	wantStatus(t, changes, 200)
	if !strings.Contains(changes.Body.String(), "edited message-00") || !strings.Contains(changes.Body.String(), replacement.Checksum) {
		t.Fatalf("catch-up missed changes: %s", changes.Body)
	}
	newFile := request("GET", attachment(snapshot.ID, replacement.Checksum), nil)
	wantStatus(t, newFile, 200)
	if newFile.Body.String() != "after" {
		t.Fatal(newFile.Body)
	}

	db, err := sql.Open("sqlite", filepath.Join(f.dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`UPDATE sync_snapshots SET expires=0 WHERE id=?`, snapshot.ID); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, request("GET", oldEndpoint, nil), 410)
	wantStatus(t, request("GET", attachment(snapshot.ID, original.Checksum), nil), 410)
	fresh := create()
	if fresh.ManifestDigest == snapshot.ManifestDigest {
		t.Fatal("message, file and membership changes left the manifest unchanged")
	}
	var retained int
	if err = db.QueryRow(`SELECT COUNT(*) FROM sync_snapshot_file_content WHERE checksum=?`, original.Checksum).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("the remaining snapshot did not keep its version: %d, %v", retained, err)
	}
	wantStatus(t, request("POST", path+"/"+secondLease.ID, map[string]any{"expectedDataEpoch": f.epoch, "release": true}), 200)
	if err = db.QueryRow(`SELECT COUNT(*) FROM sync_snapshot_file_content WHERE checksum=?`, original.Checksum).Scan(&retained); err != nil || retained != 0 {
		t.Fatalf("released file version remained pinned: %d, %v", retained, err)
	}
	var hints []map[string]any
	for _, item := range first.Items {
		hints = append(hints, map[string]any{"kind": item.Kind, "id": item.ID, "revision": item.Revision})
	}
	encoded, err := json.Marshal(hints)
	if err != nil {
		t.Fatal(err)
	}
	stop := path + "/" + fresh.ID
	withHints := stop + "?known=" + url.QueryEscape(string(encoded))
	freshPage := request("GET", withHints, nil)
	wantStatus(t, freshPage, 200)
	freshItems := parseResponse[snapshotPage](t, freshPage)
	plainPage := request("GET", stop, nil)
	wantStatus(t, plainPage, 200)
	plain := parseResponse[snapshotPage](t, plainPage)
	if len(freshItems.Items) != len(plain.Items) || freshItems.Before != plain.Before {
		t.Fatal("reuse changed pagination")
	}
	eligible, edited := false, false
	for i, item := range freshItems.Items {
		if item.ID != plain.Items[i].ID || item.Revision != plain.Items[i].Revision {
			t.Fatal("reuse changed IDs or order")
		}
		switch item.ID {
		case "message-48":
			eligible = item.Unchanged && item.Value == nil
		case "message-47":
			edited = !item.Unchanged && strings.Contains(string(item.Value), "edited message-47")
		case "message-46":
			t.Fatal("deleted message was revived")
		}
	}
	if !eligible || !edited {
		t.Fatalf("missing changed/unchanged evidence: %v %v", edited, eligible)
	}
	tampered := d.request(http.MethodGet, withHints, f.environment, nil)
	tampered.URL.RawQuery += "&before=another-page"
	wantStatus(t, call(f.remote, tampered), 403)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+d.id, nil)), 200)
	wantStatus(t, request("GET", stop, nil), 403)
	wantStatus(t, request("GET", attachment(fresh.ID, replacement.Checksum), nil), 403)
}

func TestEarlierHistoryPagesKeepTheirDeviceScopedView(t *testing.T) {
	f, d, other := newFixture(t), newTestDevice(), newTestDevice()
	for _, device := range []testDevice{d, other} {
		f.addDevice(t, device, []string{state.SyncView, state.SyncFiles})
	}
	if err := f.store.Update("test.history.seed", "talk", "", func(st *state.State) error {
		for i := range 104 {
			id := fmt.Sprintf("browse-%03d", i)
			st.Messages = append(st.Messages, chat.Message{ID: id, ConversationID: "talk", Text: id, Created: state.Now()})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var firstPosition string
	if err := json.Unmarshal(f.detail(t, d)["before"], &firstPosition); err != nil || firstPosition == "" {
		t.Fatalf("missing position for older history: %q %v", firstPosition, err)
	}
	path := "/sync/v1/conversations/talk/history"
	get := func(device testDevice, token string) *httptest.ResponseRecorder {
		return call(f.remote, device.request("GET", path+"?before="+url.QueryEscape(token), f.environment, nil))
	}
	first := get(d, firstPosition)
	wantStatus(t, first, 200)
	type viewPage struct {
		Before   string             `json:"before"`
		Cursor   Cursor             `json:"cursor"`
		Messages []state.SyncObject `json:"messages"`
	}
	page := parseResponse[viewPage](t, first)
	view, _, ok := strings.Cut(strings.TrimPrefix(page.Before, historyViewTokenPrefix), ":")
	if !ok || view == "" || len(page.Messages) != 50 {
		t.Fatalf("missing view or wrong page size: %q %d", page.Before, len(page.Messages))
	}
	for range 15 {
		retry := get(d, firstPosition)
		wantStatus(t, retry, 200)
		if got := parseResponse[viewPage](t, retry); got.Before != page.Before || got.Cursor != page.Cursor {
			t.Fatalf("retry opened another view: %q, want %q", got.Before, page.Before)
		}
	}
	wantStatus(t, get(other, page.Before), 410)
	otherFirst := get(other, firstPosition)
	wantStatus(t, otherFirst, 200)
	if got := parseResponse[viewPage](t, otherFirst); got.Before == page.Before {
		t.Fatal("another device reused the same view")
	}
	wantStatus(t, call(f.remote, d.request("POST", path+"-snapshots/"+view, f.environment,
		map[string]any{"expectedDataEpoch": f.epoch},
	)), 410)
	if err := f.store.Update("test.history.edit", "talk", "", func(st *state.State) error {
		st.Messages[0].Text = "updated after browsing"
		st.Messages = slices.DeleteFunc(st.Messages, func(m chat.Message) bool { return m.ID == "browse-000" })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	second := get(d, page.Before)
	wantStatus(t, second, 200)
	last := parseResponse[viewPage](t, second)
	if last.Before != "" || last.Cursor != page.Cursor || !strings.Contains(second.Body.String(), "hello") ||
		!strings.Contains(second.Body.String(), "browse-000") || strings.Contains(second.Body.String(), "updated after browsing") {
		t.Fatalf("continued page changed from the browsing waterline: %+v %s", last, second.Body)
	}
	db, err := sql.Open("sqlite", filepath.Join(f.dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var tracking bool
	if err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sync_snapshot_file_tracking WHERE snapshot=?)`, view).Scan(&tracking); err != nil || tracking {
		t.Fatalf("browsing pinned files: %t %v", tracking, err)
	}
	if _, err = db.Exec("UPDATE sync_snapshots SET expires=0 WHERE id=?", view); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, get(d, page.Before), 410)
	restarted := get(d, firstPosition)
	wantStatus(t, restarted, 200)
	latest := parseResponse[viewPage](t, restarted)
	if latest.Before == page.Before || latest.Cursor.Sequence <= page.Cursor.Sequence {
		t.Fatalf("retry reused an expired history view: %+v", latest.Cursor)
	}
	latestView, _, ok := strings.Cut(strings.TrimPrefix(latest.Before, historyViewTokenPrefix), ":")
	if !ok {
		t.Fatalf("restart returned no view token: %q", latest.Before)
	}
	if _, err = db.Exec("UPDATE sync_snapshots SET expires=0 WHERE id=?", latestView); err != nil {
		t.Fatal(err)
	}
	unchanged := get(d, firstPosition)
	wantStatus(t, unchanged, 200)
	fresh := parseResponse[viewPage](t, unchanged)
	if fresh.Before == latest.Before || fresh.Cursor != latest.Cursor {
		t.Fatalf("expiry did not create a fresh view at the same cursor: %+v", fresh.Cursor)
	}
	wantStatus(t, get(d, latest.Before), 410)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+d.id, nil)), 200)
	wantStatus(t, get(d, fresh.Before), 403)
}

func TestBrowsingHistoryRotatesIdleViewsWithoutDisplacingDownloads(t *testing.T) {
	f, d, other := newFixture(t), newTestDevice(), newTestDevice()
	for _, device := range []testDevice{d, other} {
		f.addDevice(t, device, []string{state.SyncView})
	}
	if err := f.store.Update("test.history.seed", "talk", "", func(st *state.State) error {
		for range 110 {
			st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: "talk", Text: "recent", Created: state.Now()})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const path = "/sync/v1/conversations/talk/history"
	download := func() *httptest.ResponseRecorder {
		return call(f.remote, d.request("POST", path+"-snapshots", f.environment, map[string]string{"expectedDataEpoch": f.epoch}))
	}
	var pinned string
	for range 12 {
		response := download()
		wantStatus(t, response, 201)
		if pinned == "" {
			pinned = parseResponse[state.SyncHistory](t, response).ID
		}
	}
	get := func(device testDevice, token string) *httptest.ResponseRecorder {
		return call(f.remote, device.request("GET", path+"?before="+url.QueryEscape(token), f.environment, nil))
	}
	var firstPosition string
	if err := json.Unmarshal(f.detail(t, d)["before"], &firstPosition); err != nil || firstPosition == "" {
		t.Fatalf("missing position for older history: %q %v", firstPosition, err)
	}
	open := func() string {
		t.Helper()
		// A commit in an unrelated conversation advances the host cursor.
		if err := f.store.Update("test.history.other", "secret", "", func(st *state.State) error {
			st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: "secret", Text: "other", Created: state.Now()})
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		page := get(d, firstPosition)
		wantStatus(t, page, 200)
		token := parseResponse[struct{ Before string }](t, page).Before
		if !strings.HasPrefix(token, historyViewTokenPrefix) {
			t.Fatalf("missing view token: %q", token)
		}
		return token
	}
	active, idle := open(), open()
	for range 10 {
		open()
	}
	wantStatus(t, get(d, active), 200)
	current := open()
	wantStatus(t, get(d, active), 200)
	wantStatus(t, get(other, current), 410)
	expired := get(d, idle)
	wantStatus(t, expired, 410)
	if parseResponse[struct{ Error string }](t, expired).Error != "snapshot_expired" {
		t.Fatal("the client cannot identify an expired browsing token")
	}
	// The desktop recovers from 410 by requesting the detail page's original position.
	retry := get(d, firstPosition)
	wantStatus(t, retry, 200)
	if token := parseResponse[struct{ Before string }](t, retry).Before; token != current {
		t.Fatalf("recovery returned %q, want the current view %q", token, current)
	}
	wantStatus(t, get(d, current), 200)
	wantStatus(t, call(f.remote, d.request("GET", path+"-snapshots/"+pinned, f.environment, nil)), 200)
	wantStatus(t, download(), 429)
}

func TestDownloadServesTheVerifiedBytesWhenAttachmentChanges(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncFiles})
	filePath := filepath.Join(f.dir, "files", "mutable.txt")
	original, replacement := []byte("original"), []byte("replaced")
	if err := os.WriteFile(filePath, original, 0600); err != nil {
		t.Fatal(err)
	}
	file := state.StoredFile{LocalPath: filePath, File: workspace.File{
		ID: "attachment", ConversationID: "talk", Name: "mutable.txt", Size: int64(len(original)), Checksum: digest(original),
	}}
	if err := f.store.Update("test.download_file", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, file)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	endpoint := "/sync/v1/files/attachment/versions/" + file.Checksum + "?conversation=talk"
	for _, tc := range []struct {
		name, rangeHeader, contentRange, expected string
		status                                    int
	}{
		{name: "full response", expected: "original", status: http.StatusOK},
		{name: "byte range", rangeHeader: "bytes=1-3", contentRange: "bytes 1-3/8", expected: "rig", status: http.StatusPartialContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filePath, original, 0600); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filePath)
			if err != nil {
				t.Fatal(err)
			}
			request := d.request(http.MethodGet, endpoint, f.environment, nil)
			request.Header.Set("Range", tc.rangeHeader)
			response := &beforeHeaderRecorder{ResponseRecorder: httptest.NewRecorder(), beforeHeader: func() {
				// Overwrite the same inode after the host has chosen the response version.
				if err := os.WriteFile(filePath, replacement, 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(filePath, info.ModTime(), info.ModTime()); err != nil {
					t.Fatal(err)
				}
			}}
			f.remote.ServeHTTP(response, request)
			wantStatus(t, response.ResponseRecorder, tc.status)
			if response.Body.String() != tc.expected || response.Header().Get("Content-Range") != tc.contentRange ||
				response.Header().Get("ETag") != strconv.Quote(file.Checksum) {
				t.Fatalf("versioned download returned %q with headers %v", response.Body.String(), response.Header())
			}
			changed := call(f.remote, d.request(http.MethodGet, endpoint, f.environment, nil))
			wantStatus(t, changed, 409)
			if parseResponse[map[string]string](t, changed)["error"] != "file_version_changed" {
				t.Fatal(changed.Body.String())
			}
		})
	}
	if err := os.Remove(filePath); err != nil {
		t.Fatal(err)
	}
	removed := call(f.remote, d.request(http.MethodGet, endpoint, f.environment, nil))
	wantStatus(t, removed, http.StatusNotFound)
	if parseResponse[map[string]string](t, removed)["error"] != "file_version_missing" {
		t.Fatal(removed.Body.String())
	}
}

func TestWarmDownloadChecksAuthorityAndDataEpochBetweenRanges(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		name := "data epoch"
		if revoke {
			name = "revoked grant"
		}
		t.Run(name, func(t *testing.T) {
			f, d := newFixture(t), newTestDevice()
			f.addDevice(t, d, []string{state.SyncView, state.SyncFiles})
			const contents = "cached attachment"
			file := state.StoredFile{LocalPath: filepath.Join(f.dir, "files", "attachment"), File: workspace.File{
				ID: "attachment", ConversationID: "talk", Name: "attachment", Size: int64(len(contents)), Checksum: digest([]byte(contents)),
			}}
			if err := os.WriteFile(file.LocalPath, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			if err := f.store.Update("test.download_authority", "talk", "", func(st *state.State) error {
				st.Files = append(st.Files, file)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			endpoint := "/sync/v1/files/attachment/versions/" + file.Checksum + "?conversation=talk"
			ranged := func(value string) *http.Request {
				request := d.request(http.MethodGet, endpoint, f.environment, nil)
				request.Header.Set("Range", value)
				return request
			}
			first := call(f.remote, ranged("bytes=0-5"))
			wantStatus(t, first, http.StatusPartialContent)
			if first.Body.String() != "cached" {
				t.Fatal(first.Body.String())
			}
			response := &beforeHeaderRecorder{ResponseRecorder: httptest.NewRecorder(), beforeHeader: func() {
				if err := f.store.Update("test.download_authority_changed", "talk", "", func(st *state.State) error {
					if revoke {
						delete(st.Sync.Devices, d.id)
					} else {
						st.Sync.DataEpoch = state.ID()
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}}
			f.remote.ServeHTTP(response, ranged("bytes=7-16"))
			wantStatus(t, response.ResponseRecorder, http.StatusPartialContent)
			if response.Body.Len() != 0 {
				t.Fatalf("in-flight range returned %q after %s changed", response.Body, name)
			}
			resumed := call(f.remote, ranged("bytes=7-16"))
			if revoke {
				wantStatus(t, resumed, http.StatusForbidden)
			} else {
				wantStatus(t, resumed, http.StatusPartialContent)
				if resumed.Body.String() != "attachment" {
					t.Fatal(resumed.Body.String())
				}
			}
		})
	}
}

func TestSlowFileDownloadsLeaveCapacityForCommands(t *testing.T) {
	f, d := newFixture(t), newTestDevice()
	f.addDevice(t, d, []string{state.SyncView, state.SyncSend, state.SyncFiles})
	content := "download content"
	filePath := filepath.Join(f.dir, "files", "download.txt")
	if err := os.WriteFile(filePath, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	file := state.StoredFile{LocalPath: filePath, File: workspace.File{
		ID: "download", ConversationID: "talk", Name: "download.txt", Size: int64(len(content)), Checksum: digest([]byte(content)),
	}}
	if err := f.store.Update("test.file_pressure", "talk", "", func(st *state.State) error {
		st.Files = append(st.Files, file)
		st.Sync.SharedBots = append(st.Sync.SharedBots, "private")
		st.Sync.Devices[d.id].Bots["private"] = []string{state.SyncView, state.SyncApprove}
		st.Runs = append(st.Runs,
			state.Run{ID: "active", BotID: "bot", ConversationID: "talk", Status: "running", AttemptEpoch: "a", Created: state.Now()},
			state.Run{ID: "awaiting", BotID: "private", ConversationID: "secret", Workdir: f.dir, Status: "waiting_approval", Created: state.Now()},
		)
		st.Approvals = append(st.Approvals, testFileApproval("awaiting", "frozen"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	path := "/sync/v1/files/" + file.ID + "/versions/" + file.Checksum + "?conversation=talk"
	const transfers = 4
	entered := make(chan struct{}, transfers)
	resume := make(chan struct{})
	var active sync.WaitGroup
	var resumeOnce sync.Once
	release := func() {
		resumeOnce.Do(func() { close(resume) })
		active.Wait()
	}
	defer release()
	var responses [transfers]*httptest.ResponseRecorder
	for index := range responses {
		responses[index] = httptest.NewRecorder()
		writer := &beforeHeaderRecorder{ResponseRecorder: responses[index], beforeHeader: func() {
			entered <- struct{}{}
			<-resume
		}}
		request := d.request(http.MethodGet, path, f.environment, nil)
		active.Go(func() { f.remote.ServeHTTP(writer, request) })
	}
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for range transfers {
		select {
		case <-entered:
		case <-timeout.C:
			t.Fatal("downloads did not reach the response writer")
		}
	}

	// The relay and LAN each create a RemoteHandler and share the same Host.
	otherTransport := f.host.RemoteHandler()
	busy := call(otherTransport, d.request(http.MethodGet, path, f.environment, nil))
	wantStatus(t, busy, http.StatusTooManyRequests)
	if busy.Header().Get("Retry-After") != "1" || parseResponse[map[string]string](t, busy)["error"] != "file_transfer_busy" {
		t.Fatalf("unexpected download backpressure response: %v %s", busy.Header(), busy.Body.String())
	}
	snapshotPath := "/sync/v1/conversations/talk/history-snapshots"
	withFiles := map[string]any{"expectedDataEpoch": f.epoch, "files": true}
	wantStatus(t, call(otherTransport, d.request(http.MethodPost, snapshotPath, f.environment, withFiles)), http.StatusTooManyRequests)
	textOnly := map[string]string{"expectedDataEpoch": f.epoch}
	wantStatus(t, call(otherTransport, d.request(http.MethodPost, snapshotPath, f.environment, textOnly)), http.StatusCreated)

	stop := envelope(t, f, "run.stop", "active", map[string]string{"attemptEpoch": "a"})
	decide := envelope(t, f, "approval.decide", "approval", map[string]string{"decision": "approved", "digest": "frozen"})
	wantStatus(t, call(f.remote, d.request(http.MethodPost, "/sync/v1/commands", f.environment, stop)), 200)
	wantStatus(t, call(otherTransport, d.request(http.MethodPost, "/sync/v1/commands", f.environment, decide)), 200)
	st, _ := f.store.Snapshot()
	if st.Run("active").Status != "cancelled" || st.Approval("approval").Status != "approved" {
		t.Fatal("stopping the run and approving did not take effect while downloads were stalled")
	}

	release()
	for _, response := range responses {
		wantStatus(t, response, http.StatusOK)
		if response.Body.String() != content {
			t.Fatalf("download returned %q", response.Body.String())
		}
	}
	request := d.request(http.MethodGet, path, f.environment, nil)
	request.Header.Set("Range", "bytes=9-15")
	retried := call(otherTransport, request)
	wantStatus(t, retried, http.StatusPartialContent)
	if retried.Body.String() != "content" {
		t.Fatalf("resumed download returned %q", retried.Body.String())
	}
}

type beforeHeaderRecorder struct {
	*httptest.ResponseRecorder
	beforeHeader func()
}

func (r *beforeHeaderRecorder) WriteHeader(status int) {
	r.beforeHeader()
	r.ResponseRecorder.WriteHeader(status)
}

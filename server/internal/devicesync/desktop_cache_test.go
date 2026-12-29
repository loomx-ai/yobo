package devicesync

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	peerclient "yobo/server/internal/devicesync/client"
)

func TestDesktopNativeCacheAcceptsLargeHistoryAndReadsLegacyEntries(t *testing.T) {
	f := newFixture(t)
	profile := digest([]byte("large-history-owner"))
	base := "/v1/device-sync/client/cache/" + profile + "/" + f.environment + "/"
	// One request body spans the full host history budget before the row envelope.
	body := bytes.Repeat([]byte{'h'}, 65<<20)
	copy(body, `{"messages":[{"value":{"text":"`)
	const suffix = `"}}]}`
	copy(body[len(body)-len(suffix):], suffix)
	put := func(name string) *httptest.ResponseRecorder {
		return call(f.local, httptest.NewRequest(http.MethodPut, base+name, bytes.NewReader(body)))
	}
	wantStatus(t, put("detail/old"), 507)
	wantStatus(t, put("history/talk"), 204)
	result := call(f.local, httptest.NewRequest(http.MethodGet, base+"history/talk", nil))
	wantStatus(t, result, 200)
	if result.Header().Get("Content-Type") != "application/json" || !bytes.Equal(result.Body.Bytes(), body) {
		t.Fatalf("large history cache altered a %d byte body", len(body))
	}

	encodedKey, err := f.host.vault.Get("sync-desktop-cache:" + profile + ":" + f.environment)
	if err != nil {
		t.Fatal(err)
	}
	key, err := encoding.DecodeString(encodedKey)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		t.Fatal(err)
	}
	oldContent := []byte("cached attachment from the prior encoding")
	const file = "file/legacy"
	legacyFile := filepath.Join(f.dir, "device-cache", profile, f.environment, file+".cache")
	if err := os.MkdirAll(filepath.Dir(legacyFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyFile, legacy.Seal(nil, nil, append([]byte{1}, oldContent...), cacheAAD(profile, f.environment, file)), 0600); err != nil {
		t.Fatal(err)
	}
	result = call(f.local, httptest.NewRequest(http.MethodGet, base+file, nil))
	wantStatus(t, result, 200)
	if result.Header().Get("Content-Type") != "application/octet-stream" || !bytes.Equal(result.Body.Bytes(), oldContent) {
		t.Fatalf("legacy attachment changed: %q", result.Body.Bytes())
	}
}

func TestReadDesktopCacheEntryReservesEncryptionSpaceAndBoundsBody(t *testing.T) {
	const limit = 64 << 10
	const prefix, overhead = 13, 16
	plain := bytes.Repeat([]byte{'t'}, limit)
	for _, length := range []int64{-1, limit} {
		buffer, err := readDesktopCacheEntry(bytes.NewReader(plain), length, prefix, overhead, limit)
		if err != nil || !bytes.Equal(buffer[prefix:], plain) || cap(buffer) != len(buffer)+overhead {
			t.Fatalf("entry did not reserve only the required encryption space for length %d: %v", length, err)
		}
	}
	for _, body := range []io.Reader{bytes.NewReader(plain[:len(plain)-1]), bytes.NewReader(append(plain, 't'))} {
		if _, err := readDesktopCacheEntry(body, limit, prefix, overhead, limit); err == nil {
			t.Fatal("accepted a request with mismatching length")
		}
	}
	if _, err := readDesktopCacheEntry(bytes.NewReader(append(plain, 't')), -1, prefix, overhead, limit); err == nil {
		t.Fatal("accepted a chunked entry past the cap")
	}
}

func TestDesktopCacheEpochResetPreservesLocalOutgoingAndClearsOldHistory(t *testing.T) {
	f := newFixture(t)
	profile := digest([]byte("epoch-reset-owner"))
	base := "/v1/device-sync/client/cache/" + profile + "/" + f.environment + "/"
	outgoing := []string{"outbox-index", "outbox/talk", "outbox-files/talk/old-command/file", "draft/talk"}
	history := []string{"shell", "detail/talk", "history/talk", "file/old-file", "history-download/talk/page"}
	for _, name := range append(append([]string{}, outgoing...), history...) {
		wantStatus(t, call(f.local, httptest.NewRequest(http.MethodPut, base+name, bytes.NewBufferString(`{"data":"original"}`))), 204)
	}
	for range 2 {
		wantStatus(t, call(f.local, httptest.NewRequest(http.MethodDelete, base+"?keepOutgoing=true", nil)), 204)
	}
	for _, name := range outgoing {
		res := call(f.local, httptest.NewRequest(http.MethodGet, base+name, nil))
		wantStatus(t, res, 200)
		if res.Body.String() != `{"data":"original"}` {
			t.Fatalf("outgoing entry %s changed: %s", name, res.Body)
		}
	}
	for _, name := range history {
		wantStatus(t, call(f.local, httptest.NewRequest(http.MethodGet, base+name, nil)), 404)
	}
	wantStatus(t, call(f.local, httptest.NewRequest(http.MethodDelete, base, nil)), 204)
	for _, name := range outgoing {
		wantStatus(t, call(f.local, httptest.NewRequest(http.MethodGet, base+name, nil)), 404)
	}
}

func TestDesktopNativeCacheQueuesAndConsumesDraftAtomically(t *testing.T) {
	f := newFixture(t)
	profile := digest([]byte("outgoing-owner"))
	base := "/v1/device-sync/client/cache/" + profile + "/" + f.environment + "/"
	put := func(name, body string, consumeDraft bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, base+name, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if consumeDraft {
			req.Header.Set("X-Yobo-Consume-Draft", "true")
		}
		return call(f.local, req)
	}
	check := func(name, body string) {
		t.Helper()
		result := call(f.local, httptest.NewRequest(http.MethodGet, base+name, nil))
		wantStatus(t, result, 200)
		if result.Body.String() != body {
			t.Fatalf("%s = %q, want %q", name, result.Body.String(), body)
		}
	}
	const draft = "draft/talk"
	const outbox = "outbox/talk"
	const originalDraft = `"Keep this text when storage is full"`
	const pending = `[{"command":{"commandId":"first"}}]`
	const updated = `[{"command":{"commandId":"first"}},{"command":{"commandId":"second"}}]`
	wantStatus(t, put(draft, originalDraft, false), 204)
	wantStatus(t, put(outbox, pending, false), 204)
	wantStatus(t, put("history/talk", `[]`, true), 400)
	db, err := peerclient.OpenCache(filepath.Join(f.dir, "device-cache", profile, f.environment), false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER stop_draft_write BEFORE UPDATE ON entries WHEN NEW.name = 'draft/talk'
		BEGIN SELECT RAISE(ABORT, 'simulated disk failure while clearing draft'); END`); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, put(outbox, updated, true), 507)
	check(outbox, pending)
	check(draft, originalDraft)
	if _, err := db.Exec(`DROP TRIGGER stop_draft_write`); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, put(outbox, updated, true), 204)
	check(outbox, updated)
	check(draft, `""`)
}

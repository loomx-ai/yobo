package execution

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yobo/server/internal/httpapi"
)

func TestPublicSnapshotKeepsFileStoragePrivate(t *testing.T) {
	a := testApp(t)
	file := StoredFile{
		File:      File{ID: ID(), Name: "report.txt", WorkspacePath: "artifacts/report.txt", Size: 12, Kind: "artifact"},
		LocalPath: "/private/yobo/report.txt",
	}
	if err := a.store.Update("file.created", "", "", func(st *State) error {
		st.Files = append(st.Files, file)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:1234/v1/state", nil)
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	a.Handler("secret", "127.0.0.1:1234", "", "").ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("snapshot: %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "localPath") || strings.Contains(w.Body.String(), file.LocalPath) {
		t.Fatalf("storage field in public snapshot: %s", w.Body.String())
	}
	var snapshot httpapi.Snapshot
	decoder := json.NewDecoder(w.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	if len(snapshot.State.Files) != 1 || snapshot.State.Files[0].ID != file.ID ||
		snapshot.State.Files[0].Name != file.Name || snapshot.State.Files[0].WorkspacePath != file.WorkspacePath {
		t.Fatalf("public file metadata was lost: %+v", snapshot.State.Files)
	}
	stored, _ := a.store.Snapshot()
	if stored.Files[0].LocalPath != file.LocalPath {
		t.Fatal("reading the public snapshot changed persisted file metadata")
	}
}

func TestMessageWithoutFilesReturnsArraysIncludingReplayAndSnapshot(t *testing.T) {
	a := workApp(t)
	a.runtimes = newRuntimes(t.TempDir())
	t.Cleanup(a.runtimes.Close)
	st, _ := a.store.Snapshot()
	c := Conversation{ID: ID(), BotID: st.Bots[0].ID, Workdir: st.Settings.Workdir}
	if err := a.store.Update("test", c.ID, "", func(st *State) error {
		st.Conversations = append(st.Conversations, c)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	handler := a.Handler("secret", "127.0.0.1:1234", "", "")
	var runID string
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:1234/v1/conversations/"+c.ID+"/messages", strings.NewReader(`{"requestId":"no-files","text":"hello"}`))
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("message: %d %s", w.Code, w.Body.String())
		}
		var result Run
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Files == nil || result.NativeIDs == nil {
			t.Fatalf("null wire arrays: %s", w.Body.String())
		}
		if i == 0 {
			runID = result.ID
		} else if result.ID != runID {
			t.Fatal("replay created a new Run")
		}
	}
	snapshot := a.snapshot()
	for _, run := range snapshot.State.Runs {
		if run.Files == nil || run.NativeIDs == nil {
			t.Fatal("snapshot contains null Run arrays")
		}
	}
	stored, _ := a.store.Snapshot()
	for _, run := range stored.Runs {
		if run.ID == runID && run.Files != nil {
			t.Fatal("public projection changed storage encoding")
		}
	}
}

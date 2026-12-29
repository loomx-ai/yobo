package execution

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/httpapi"
)

func (a *Service) api() *httpapi.API {
	return httpapi.New(a.ctx, a.store, a, a.EventTasks, a.BotCommands(), a.connectors, a.dingtalk)
}
func (a *Service) Handler(token, host, devOrigin, staticDir string) http.Handler {
	return a.api().Handler(token, host, devOrigin, staticDir)
}
func (a *Service) snapshot() httpapi.Snapshot { return a.api().Snapshot() }

func TestIdleSnapshotRevalidation(t *testing.T) {
	a := workApp(t)
	a.runtimes = engine.NewRuntimes(t.TempDir())
	t.Cleanup(a.runtimes.Close)
	handler := a.Handler("secret", "localhost", "", "")
	read := func(tag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost/v1/state", nil)
		r.Header.Set("Authorization", "Bearer secret")
		r.Header.Set("If-None-Match", tag)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	first := read("")
	tag := first.Header().Get("ETag")
	if first.Code != 200 || tag == "" {
		t.Fatalf("initial snapshot: %d, tag %q", first.Code, tag)
	}
	if w := read(tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatalf("idle poll: %d, %d bytes", w.Code, w.Body.Len())
	}
	a.replies.Append("run", "new text", func() chat.StreamPosition { return chat.StreamPosition{} })
	if w := read(tag); w.Code != 200 || w.Header().Get("ETag") != "" {
		t.Fatalf("live reply with unchanged sequence: %d", w.Code)
	}
	a.replies.Clear("run")
	if err := a.store.Update("test.changed", "", "", func(st *State) error {
		st.Messages = append(st.Messages, chat.Message{ID: ID(), Text: "new message"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w := read(tag); w.Code != 200 || w.Header().Get("ETag") == tag {
		t.Fatalf("committed message: %d, tag %q", w.Code, w.Header().Get("ETag"))
	}
}

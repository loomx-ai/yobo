package execution

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T) *Service {
	t.Helper()
	return configuredTestApp(t, nil)
}

func configuredTestApp(t *testing.T, configure func(*State)) *Service {
	t.Helper()
	dir := t.TempDir()
	// Ordinary regressions must not discover user installations or download
	// runtimes. Real acceptance uses realApp with explicit installed paths.
	s, err := OpenStore(dir, filepath.Join(dir, "work"))
	if err != nil {
		t.Fatal(err)
	}
	err = s.Update("test.configured", "", "", func(st *State) error {
		missing := filepath.Join(dir, "not-installed")
		st.Settings.CodexPath, st.Settings.DeepSeekPath, st.Settings.QoderPath = missing, missing, missing
		st.Settings.OpencodePath, st.Settings.AntigravityPath = missing, missing
		st.Settings.ACPPaths = fixtureACPPaths(missing)
		if configure != nil {
			configure(st)
		}
		return nil
	})
	closeErr := s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	a, closeApp, e := OpenTestApp(dir, filepath.Join(dir, "work"), nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(closeApp)
	return a
}
func seedRun(t *testing.T, a *Service) Run {
	t.Helper()
	st, _ := a.store.Snapshot()
	c := Conversation{ID: ID(), BotID: st.Bots[0].ID, Workdir: st.Settings.Workdir, Created: now()}
	r := Run{ID: ID(), ConversationID: c.ID, BotID: c.BotID, ParentID: "test-parent", Status: "running", Workdir: c.Workdir, Engine: "codex", Created: now()}
	if e := a.store.Update("test", "", "", func(st *State) error {
		st.Conversations = append(st.Conversations, c)
		st.Runs = append(st.Runs, r)
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	return r
}
func pendingApproval(t *testing.T, a *Service) Approval {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := a.store.Snapshot()
		for _, p := range st.Approvals {
			if p.Status == "pending" {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no pending approval")
	return Approval{}
}
func TestPermissionsAndPersistence(t *testing.T) {
	a := testApp(t)
	r := seedRun(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, e := a.tool(ctx, r, "write_file", json.RawMessage(`{"path":"result.txt","content":"hello"}`))
		done <- e
	}()
	p := pendingApproval(t, a)
	if _, e := os.Stat(filepath.Join(r.Workdir, "result.txt")); !os.IsNotExist(e) {
		t.Fatal("wrote before approval")
	}
	if e := a.Resolve(p.ID, p.Digest, "deferred"); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
		t.Fatal("deferred operation continued")
	case <-time.After(40 * time.Millisecond):
	}
	if e := a.Resolve(p.ID, p.Digest, "rejected"); e != nil {
		t.Fatal(e)
	}
	if e := <-done; e == nil {
		t.Fatal("rejection succeeded")
	}
	if _, e := os.Stat(filepath.Join(r.Workdir, "result.txt")); !os.IsNotExist(e) {
		t.Fatal("rejected write touched disk")
	}
	go func() {
		_, e := a.tool(ctx, r, "write_file", json.RawMessage(`{"path":"result.txt","content":"hello"}`))
		done <- e
	}()
	p = pendingApproval(t, a)
	if e := a.Resolve(p.ID, "wrong", "approved"); e == nil {
		t.Fatal("wrong digest accepted")
	}
	if e := a.Resolve(p.ID, p.Digest, "approved"); e != nil {
		t.Fatal(e)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(r.Workdir, "result.txt"))
	if e != nil || string(b) != "hello" {
		t.Fatal("approved result missing", e)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("private"), 0600)
	os.Symlink(outside, filepath.Join(r.Workdir, "escape"))
	if _, e := a.tool(ctx, r, "read_file", json.RawMessage(`{"path":"escape"}`)); e == nil {
		t.Fatal("symlink escaped root")
	}
	if _, e := a.tool(ctx, r, "read_file", json.RawMessage(`{"path":"../yobo.sqlite"}`)); e == nil {
		t.Fatal("relative traversal accepted")
	}
	st, seq := a.store.Snapshot()
	if len(st.Files) != 1 || seq == 0 {
		t.Fatal("missing artifact/events")
	}
	events, e := a.store.Events(seq - 1)
	if e != nil || len(events) != 1 || events[0].Sequence != seq {
		t.Fatal("event replay failed", e)
	}
}
func TestStaleApprovalAndCancellation(t *testing.T) {
	a := testApp(t)
	r := seedRun(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	os.WriteFile(filepath.Join(r.Workdir, "file"), []byte("old"), 0600)
	go func() {
		_, e := a.tool(ctx, r, "write_file", json.RawMessage(`{"path":"file","content":"new"}`))
		done <- e
	}()
	p := pendingApproval(t, a)
	os.WriteFile(filepath.Join(r.Workdir, "file"), []byte("changed"), 0600)
	a.Resolve(p.ID, p.Digest, "approved")
	if e := <-done; e == nil {
		t.Fatal("stale write accepted")
	}
	b, _ := os.ReadFile(filepath.Join(r.Workdir, "file"))
	if string(b) != "changed" {
		t.Fatal("stale write overwrote newer content")
	}
	go func() {
		_, e := a.tool(ctx, r, "write_file", json.RawMessage(`{"path":"file","content":"new"}`))
		done <- e
	}()
	pendingApproval(t, a)
	cancel()
	if e := <-done; e == nil {
		t.Fatal("cancelled operation succeeded")
	}
}
func TestHTTPBoundaryAndIdempotency(t *testing.T) {
	a := testApp(t)
	st, _ := a.store.Snapshot()
	c := Conversation{ID: ID(), BotID: st.Bots[0].ID, Workdir: st.Settings.Workdir}
	a.store.Update("test", "", "", func(st *State) error { st.Conversations = append(st.Conversations, c); return nil })
	handler := a.Handler("secret", "127.0.0.1:1234", "", "")
	call := func(method, path, body, token, origin string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://127.0.0.1:1234"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	if w := call("GET", "/v1/state", "", "", " "); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := call("GET", "/v1/state", "", "", " "); w.Code == 200 {
		t.Fatal("no credential accepted")
	}
	if w := call("GET", "/v1/state", "", "secret", "https://evil.test"); w.Code != 403 {
		t.Fatal("foreign origin accepted")
	}
	a.mu.Lock()
	a.active["block"] = func() {}
	a.mu.Unlock()
	body := `{"requestId":"same","text":"hello","workdir":"` + c.Workdir + `","files":[]}`
	one := call("POST", "/v1/conversations/"+c.ID+"/messages", body, "secret", "")
	two := call("POST", "/v1/conversations/"+c.ID+"/messages", body, "secret", "")
	if one.Code != 200 || two.Code != 200 {
		t.Fatal(one.Body, two.Body)
	}
	var r1, r2 Run
	json.Unmarshal(one.Body.Bytes(), &r1)
	json.Unmarshal(two.Body.Bytes(), &r2)
	if r1.ID != r2.ID {
		t.Fatal("duplicate execution")
	}
	bad := call("POST", "/v1/conversations/"+c.ID+"/messages", strings.Replace(body, "hello", "different", 1), "secret", "")
	if bad.Code == 200 {
		t.Fatal("conflicting key accepted")
	}
	if w := call("GET", "/v1/state", "", "secret", ""); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	a.Cancel(r1.ID)
}
func TestRestartMarksInterrupted(t *testing.T) {
	dir := t.TempDir()
	s, e := OpenStore(dir, dir)
	if e != nil {
		t.Fatal(e)
	}
	s.Update("test", "", "", func(st *State) error {
		st.Runs = append(st.Runs, Run{ID: "running", Status: "running"})
		st.Messages = append(st.Messages, Message{ID: "saved", Text: "persisted"})
		st.Approvals = append(st.Approvals, Approval{ID: "pending", Status: "pending"})
		return nil
	})
	s.Close()
	s, e = OpenStore(dir, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	st, _ := s.Snapshot()
	if st.Runs[0].Status != "interrupted" || st.Messages[0].Text != "persisted" || st.Approvals[0].Status != "expired" {
		t.Fatal("restart recovery wrong")
	}
}

func TestCommandInheritsHostEnvironment(t *testing.T) {
	a := testApp(t)
	st, _ := a.store.Snapshot()
	dir := st.Settings.Workdir
	outside := filepath.Join(t.TempDir(), "private.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := a.command(context.Background(), dir, "printf safe > result.txt && cat result.txt"); e != nil {
		t.Fatal(e)
	}
	if got, e := a.command(context.Background(), dir, "cat '"+outside+"'"); e != nil || got != "secret" {
		t.Fatal("host file access failed", got, e)
	}
	t.Setenv("YOBO_COMMAND_ENV", "inherited")
	if got, e := a.command(context.Background(), dir, `printf '%s:%s' "$YOBO_COMMAND_ENV" "$HOME"`); e != nil || got != "inherited:"+os.Getenv("HOME") {
		t.Fatal("host environment was replaced", got, e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("network-ok")) }))
	defer server.Close()
	if got, e := a.command(context.Background(), dir, "curl --noproxy '*' --fail --silent --max-time 3 "+server.URL); e != nil || got != "network-ok" {
		t.Fatal("host network access failed", got, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, e := a.command(ctx, dir, "sleep 30; printf late > cancelled.txt"); e == nil {
		t.Fatal("cancel did not stop command")
	}
	if _, e := os.Stat(filepath.Join(dir, "cancelled.txt")); !os.IsNotExist(e) {
		t.Fatal("late side effect")
	}
}

func TestCommandSkipsStartWhenContextIsCancelled(t *testing.T) {
	a := testApp(t)
	dir := t.TempDir()
	t.Setenv("SHELL", filepath.Join(dir, "missing-shell"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.command(ctx, dir, ":"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled command attempted to start: %v", err)
	}
}

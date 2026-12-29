package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fakeOpencodeHost(t *testing.T) (*Host, RuntimeInfo, string) {
	t.Helper()
	return fakeHost(t, "opencode")
}

func fakeOpencodeLog(logPath string) string {
	data, _ := os.ReadFile(logPath)
	return string(data)
}

// awaitLog waits for protocol traffic without failing from another goroutine.
func awaitLog(logPath, want string) bool {
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(fakeOpencodeLog(logPath), want) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func requireLog(t *testing.T, logPath string, wants ...string) {
	t.Helper()
	log := fakeOpencodeLog(logPath)
	for _, want := range wants {
		if !strings.Contains(log, want) {
			t.Fatal("missing protocol step", want, "\n"+log)
		}
	}
}

func TestOpencodeExecutionOwnsItsProcessAndDeletesItsSession(t *testing.T) {
	t.Setenv("OPENCODE_DB", "personal.db")
	a, _, logPath := fakeOpencodeHost(t)
	var mu sync.Mutex
	var once sync.Once
	progress, streamed := "", make(chan struct{})
	native := ""
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick", Instructions: "role", SessionTitle: "Yobo · Test",
		Native: func(id string) { native = id },
		Progress: func(text string) {
			mu.Lock()
			progress += text
			done := progress == "quick-result"
			mu.Unlock()
			if done {
				once.Do(func() { close(streamed) })
			}
		}})
	if err != nil || result != "quick-result" || native != "ses_fake" {
		t.Fatal("OpenCode execution", result, err, native)
	}
	select {
	case <-streamed:
	case <-time.After(3 * time.Second):
		t.Fatal("text deltas were not streamed")
	}
	requireLog(t, logPath, "database "+filepath.Join(a.dataDir, "opencode.db"), `"title":"Yobo · Test"`, `"agent":"build"`, `"providerID":"p"`, `"instance":"`+a.opencodeInstance+`"`, "instructions yobo", "prompt quick", "delete")
	if strings.Contains(fakeOpencodeLog(logPath), "unauthorized") {
		t.Fatal("the private password was not sent")
	}
	a.opencodeMu.Lock()
	shared := a.opencodeShared
	a.opencodeMu.Unlock()
	if shared != nil {
		t.Fatal("an execution with an explicit model must not start the utility process")
	}
}

func TestOpencodeApprovalModesBecomeSessionRules(t *testing.T) {
	for _, tt := range []struct{ mode, effect string }{{"ask", "ask"}, {"auto", "ask"}, {"full", "allow"}} {
		a, _, logPath := fakeOpencodeHost(t)
		if _, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick", ApprovalMode: tt.mode}); err != nil {
			t.Fatal(tt.mode, err)
		}
		log := fakeOpencodeLog(logPath)
		if !strings.Contains(log, `"effect":"`+tt.effect+`"`) {
			t.Fatal(tt.mode, "did not produce its rules", log)
		}
		if tt.mode == "full" && strings.Contains(log, `"effect":"ask"`) {
			t.Fatal("full must allow everything", log)
		}
		if tt.mode != "full" && !strings.Contains(log, `"action":"yobo_*"`) || tt.mode != "full" && !strings.Contains(log, `"resource":"*.env"`) {
			t.Fatal("Yobo tools must stay usable and environment files must still ask", log)
		}
	}
}

func TestOpencodeApprovalRepliesOnceOrReject(t *testing.T) {
	for _, tt := range []struct {
		allow            bool
		decision, result string
	}{{true, "once", "approved"}, {false, "reject", "rejected"}} {
		a, _, logPath := fakeOpencodeHost(t)
		var seen string
		result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "approval", Approve: func(ctx context.Context, name string, raw json.RawMessage) error {
			seen = name + string(raw)
			if !tt.allow {
				return errors.New("The user rejected this operation.")
			}
			return nil
		}})
		if err != nil || result != tt.result {
			t.Fatal(tt.decision, result, err)
		}
		if !strings.Contains(seen, "session/request_permission") || !strings.Contains(seen, `"action":"shell"`) {
			t.Fatal("the approval did not reach the host", seen)
		}
		log := fakeOpencodeLog(logPath)
		requireLog(t, logPath, "permission-reply "+tt.decision)
		if strings.Contains(log, "permission-reply always") {
			t.Fatal("Yobo never saves an approval", log)
		}
	}
}

type opencodeEvents struct {
	mu   sync.Mutex
	seen []string
}

func (e *opencodeEvents) add(name string, raw json.RawMessage) {
	update := obj(decode(raw), "update")
	e.mu.Lock()
	e.seen = append(e.seen, name+":"+str(update, "name")+":"+str(update, "status"))
	e.mu.Unlock()
}

func (e *opencodeEvents) await(want string) bool {
	deadline := time.After(5 * time.Second)
	for {
		e.mu.Lock()
		found := false
		for _, value := range e.seen {
			found = found || value == want
		}
		e.mu.Unlock()
		if found {
			return true
		}
		select {
		case <-deadline:
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestOpencodeToolsUseThePrivateBridge(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	events := &opencodeEvents{}
	calls := 0
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "tool", Tools: []ToolSpec{{Name: "shared_tool"}},
		Call: func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
			calls++
			return "tool-ok", nil
		},
		NativeEvent: events.add})
	if err != nil || result != "tool-ok" || calls != 1 {
		t.Fatal("OpenCode tool call", result, err, calls)
	}
	if !events.await("tool_call:yobo_shared_tool:running") || !events.await("tool_call_update:yobo_shared_tool:completed") {
		t.Fatal("tool lifecycle events were not mapped")
	}
	log := fakeOpencodeLog(logPath)
	for _, want := range []string{"PUT /api/experimental/mcp/yobo", `"codemode":false`, `"execution":1800000`, `"Authorization":"Bearer `} {
		if !strings.Contains(log, want) {
			t.Fatal("bridge registration", want, log)
		}
	}
}

func TestOpencodeCancelIsConfirmedByInterrupt(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	ctx, cancel := context.WithCancel(codexTestContext(t))
	done := make(chan error, 1)
	go func() {
		_, err := a.Execute(ctx, Input{Engine: "opencode", Model: "p/m1", Prompt: "hold"})
		done <- err
	}()
	if !awaitLog(logPath, "prompt hold") {
		t.Fatal("the prompt was never sent")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal("cancellation", err)
		}
	case <-time.After(9 * time.Second):
		t.Fatal("OpenCode cancellation was not confirmed")
	}
	requireLog(t, logPath, "interrupt", "delete")
}

func TestOpencodeProcessCrashFailsTheExecution(t *testing.T) {
	a, _, _ := fakeOpencodeHost(t)
	_, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "crash"})
	if err == nil || !strings.Contains(err.Error(), "ended unexpectedly") {
		t.Fatal("a crashed process must fail the execution", err)
	}
}

// A session that disappears mid-run must end the execution promptly as unknown,
// never spin on a session the server no longer knows.
// A fresh process serves its API before its model catalog loads, and lists most
// providers before the last one settles. Yobo waits for the selected model
// instead of naming one the server would report as missing.
func TestOpencodeWaitsForTheCatalogBeforeUsingAModel(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_CATALOG_DELAY_MS", "300")
	t.Setenv("YOBO_FAKE_OPENCODE_CATALOG_LATE_MS", "900")
	a, _, logPath := fakeOpencodeHost(t)
	options, err := a.Models(codexTestContext(t), "opencode")
	if err != nil || len(options) != 1 || !options[0].IsDefault {
		t.Fatal("model list before the catalog settled", options, err)
	}
	text, err := a.Observe(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "evidence"})
	if err != nil || text != "observed" {
		t.Fatal("observation on a cold process", text, err)
	}
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"})
	if err != nil || result != "quick-result" {
		t.Fatal("execution on a cold process", result, err)
	}
	log := fakeOpencodeLog(logPath)
	if strings.Contains(log, "ModelNotFoundError") || strings.Count(log, "GET /api/model") < 3 {
		t.Fatal("a model was used before each process had read its catalog", log)
	}
}

// A model the server never offers must fail within a bound, with a message that
// tells the user what to do, rather than stalling the caller.
func TestOpencodeMissingModelFailsWithinABound(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_CATALOG_LATE_MS", "60000")
	previous := opencodeCatalogWait
	opencodeCatalogWait = 700 * time.Millisecond
	t.Cleanup(func() { opencodeCatalogWait = previous })
	a, _, _ := fakeOpencodeHost(t)
	started := time.Now()
	_, err := a.Observe(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "evidence"})
	if err == nil || !strings.Contains(err.Error(), "did not offer the selected model") {
		t.Fatal("an unavailable model must be reported", err)
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatal("an unavailable model must not stall the caller", elapsed)
	}
}

// The server lists a model a moment before it can serve it. A run that fails
// for that reason spends nothing and is retried with a fresh session; any
// other failure is final.
func TestOpencodeRetriesOnlyAModelThatHasNotLoaded(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "cold"})
	if err != nil || result != "quick-result" {
		t.Fatal("the run was not retried", result, err)
	}
	log := fakeOpencodeLog(logPath)
	if strings.Count(log, "\nPOST /api/session\n") != 2 || strings.Count(log, "\nDELETE /api/session/ses_fake\n") != 2 {
		t.Fatal("each attempt must own and delete its session", log)
	}
	other, _, otherLog := fakeOpencodeHost(t)
	if _, err := other.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "fail"}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatal("an unrelated failure must be reported", err)
	}
	if strings.Count(fakeOpencodeLog(otherLog), "\nPOST /api/session\n") != 1 {
		t.Fatal("an unrelated failure must not be retried", fakeOpencodeLog(otherLog))
	}
}

func TestOpencodeObservationRetriesWhileTheModelLoads(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_OBSERVE_COLD", "2")
	a, _, logPath := fakeOpencodeHost(t)
	text, err := a.Observe(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "evidence"})
	if err != nil || text != "observed" {
		t.Fatal("observation was not retried", text, err)
	}
	if strings.Count(fakeOpencodeLog(logPath), "POST /api/experimental/generate/text") != 3 {
		t.Fatal("unexpected number of observation attempts", fakeOpencodeLog(logPath))
	}
}

// Images travel as data URLs, as on the ACP path, and the caller is told that
// the message carried images. An unreadable attachment fails before anything
// reaches the server, and is not reported as an unknown native state.
func TestOpencodeAttachesImagesAsDataURLs(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	image := filepath.Join(t.TempDir(), "pixel.png")
	if err := os.WriteFile(image, append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 32)...), 0600); err != nil {
		t.Fatal(err)
	}
	var sent []bool
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick", ImagePaths: []string{image},
		InputSent: func(hasImages bool) { sent = append(sent, hasImages) }})
	if err != nil || result != "quick-result" {
		t.Fatal("execution with an image", result, err)
	}
	requireLog(t, logPath, "prompt quick files=1 data:image/png;base64,")
	if len(sent) != 1 || !sent[0] {
		t.Fatal("the caller was not told that images were sent", sent)
	}
	other, _, otherLog := fakeOpencodeHost(t)
	_, err = other.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick", ImagePaths: []string{filepath.Join(t.TempDir(), "absent.png")}})
	if err == nil || !strings.Contains(err.Error(), "The attachment could not be read or is too large.") || errors.Is(err, ErrExecutionUnknown) {
		t.Fatal("an unreadable attachment must fail plainly", err)
	}
	if strings.Contains(fakeOpencodeLog(otherLog), "prompt quick") {
		t.Fatal("a prompt with an unreadable attachment must not be sent")
	}
}

// A release without an operation the adapter depends on is reported as
// unsupported before anything runs, never in the middle of an execution.
func TestOpencodeMissingOperationIsUnsupported(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_OMIT_ROUTE", "/api/event")
	a, _, logPath := fakeOpencodeHost(t)
	_, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"})
	if err == nil || !strings.Contains(err.Error(), "does not provide the API that Yobo requires") {
		t.Fatal("a release lacking a required operation must be refused", err)
	}
	info, err := a.runtimes.Get("opencode")
	if err == nil || info.Status != "unsupported" || !strings.Contains(info.Error, "does not provide the API that Yobo requires") {
		t.Fatal("the runtime must be reported as unsupported", info, err)
	}
	if strings.Contains(fakeOpencodeLog(logPath), "POST /api/session") {
		t.Fatal("no session may be created before the release is known to be usable")
	}
}

func TestOpencodeVanishedSessionEndsAsUnknown(t *testing.T) {
	host, _, logPath := fakeOpencodeHost(t)
	ctx := codexTestContext(t)
	done := make(chan error, 1)
	go func() {
		_, err := host.Execute(ctx, Input{Engine: "opencode", Model: "p/m1", Prompt: "vanish"})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrExecutionUnknown) {
			t.Fatal("a vanished session is an unknown native state", err)
		}
		log := fakeOpencodeLog(logPath)
		if strings.Count(log, "\nPOST /api/session\n") != 1 || strings.Count(log, "prompt vanish") != 1 ||
			strings.Count(log, "\nPOST /api/experimental/session/ses_fake/wait\n") != 1 {
			t.Fatal("a vanished session must not be retried", log)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("the execution kept waiting for a vanished session")
	}
}

// Yobo processes using the same directory share a database, so an owner that
// merely differs from this instance may still be running. A leftover is removed
// only when its owner is named and its lock is free; this test never touches
// anything but the temporary data directory and the fake server.
func TestOpencodeCleanupRemovesOnlySessionsOfExitedOwners(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	// Another Yobo instance is alive right now, with the same data directory.
	peer, err := New(context.Background(), a.dataDir, a.runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(peer.Close)
	if err := peer.lockOpencodeInstance(); err != nil {
		t.Fatal(err)
	}
	// An instance that exited leaves its lock file behind, held by nobody.
	if err := os.WriteFile(opencodeLockPath(a.dataDir, "exited"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	owned := func(owner, id string) map[string]any {
		return map[string]any{"id": id, "title": "Yobo · Bot", "metadata": map[string]any{"yobo": map[string]any{"version": 1, "instance": owner}}}
	}
	seed := []any{
		owned(a.opencodeInstance, "ses_own"),
		owned(peer.opencodeInstance, "ses_peer"),
		owned("exited", "ses_exited"),
		// Its owner may run with another data directory: nothing proves it exited.
		owned("elsewhere", "ses_elsewhere"),
		// Not an identifier this adapter writes, so not a file that may be checked.
		owned("../escape", "ses_unnamed"),
		map[string]any{"id": "ses_user", "title": "Yobo notes", "metadata": map[string]any{}},
	}
	encoded, _ := json.Marshal(seed)
	t.Setenv("YOBO_FAKE_OPENCODE_SESSIONS", string(encoded))
	if _, err := a.Models(codexTestContext(t), "opencode"); err != nil {
		t.Fatal(err)
	}
	if !awaitLog(logPath, "DELETE /api/session/ses_exited") {
		t.Fatal("the leftover of an exited owner was not removed", fakeOpencodeLog(logPath))
	}
	time.Sleep(300 * time.Millisecond)
	log := fakeOpencodeLog(logPath)
	for _, kept := range []string{"ses_own", "ses_peer", "ses_elsewhere", "ses_unnamed", "ses_user"} {
		if strings.Contains(log, "DELETE /api/session/"+kept) {
			t.Fatal("cleanup removed a session it cannot prove abandoned", kept, log)
		}
	}
	if _, err := os.Stat(opencodeLockPath(a.dataDir, "exited")); !os.IsNotExist(err) {
		t.Fatal("the lock file of an exited owner was left behind", err)
	}
	for _, instance := range []string{a.opencodeInstance, peer.opencodeInstance} {
		if _, err := os.Stat(opencodeLockPath(a.dataDir, instance)); err != nil {
			t.Fatal("the lock file of a live instance was removed", instance, err)
		}
	}
}

func TestOpencodeFollowupsSteerARunningTurn(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	followups := make(chan Followup, 1)
	accepted := make(chan error, 1)
	go func() {
		if awaitLog(logPath, "prompt steer") {
			followups <- Followup{Prompt: "more", Selection: &ModelSelection{Model: "p/m2"}, Accepted: func(err error) { accepted <- err }}
		}
	}()
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "steer", Followups: followups})
	if err != nil || result != "steered" {
		t.Fatal("steered execution", result, err)
	}
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal("the follow-up was not accepted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the follow-up was never acknowledged")
	}
	requireLog(t, logPath, "select ses_fake p/m2", "prompt more")
}

func TestOpencodeModelsAndObservationShareOneProcess(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	options, err := a.Models(codexTestContext(t), "opencode")
	if err != nil || len(options) != 1 || options[0].ID != "p/m1" || options[0].Label != "Model One" || !options[0].IsDefault {
		t.Fatal("OpenCode models", options, err)
	}
	text, err := a.Observe(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "evidence", Instructions: "role"})
	if err != nil || text != "observed" {
		t.Fatal("OpenCode observation", text, err)
	}
	text, err = a.Observe(codexTestContext(t), Input{Engine: "opencode", Prompt: "evidence"})
	if err != nil || text != "observed" {
		t.Fatal("OpenCode observation without a model", text, err)
	}
	log := fakeOpencodeLog(logPath)
	if strings.Count(log, "GET /api/info") != 1 {
		t.Fatal("stateless calls must share one process", log)
	}
	requireLog(t, logPath, "model-default location%5Bdirectory%5D=", `"prompt":"role\n\nevidence"`)
}

// sessionBody returns the body of the first session a test run created.
func sessionBody(t *testing.T, logPath string) object {
	t.Helper()
	for _, line := range strings.Split(fakeOpencodeLog(logPath), "\n") {
		if strings.HasPrefix(line, "session ") {
			body := object{}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "session ")), &body); err != nil {
				t.Fatal(err)
			}
			return body
		}
	}
	t.Fatal("no session was created", fakeOpencodeLog(logPath))
	return nil
}

// The server lists messages newest first by default, and a turn may hold several
// messages and pages. The reply is this turn's newest assistant text: interim
// replies, tool-only tails and earlier turns are never returned as the answer.
func TestOpencodeResultIsTheNewestReplyOfTheTurn(t *testing.T) {
	for _, tt := range []struct {
		name, prompt, pageSize, want string
	}{
		{name: "several messages on one page", prompt: "multi", want: "final answer"},
		// The first page holds only the tool-only tail; the answer is a page older.
		{name: "answer on a later page", prompt: "paged", pageSize: "1", want: "final answer"},
		// Only an earlier turn has text; this turn has none.
		{name: "no text in this turn", prompt: "previous", want: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("YOBO_FAKE_OPENCODE_PAGE_SIZE", tt.pageSize)
			a, _, logPath := fakeOpencodeHost(t)
			result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: tt.prompt})
			if err != nil || result != tt.want {
				t.Fatalf("reply %q, want %q (%v)", result, tt.want, err)
			}
			// The order is named rather than assumed from the server's default.
			requireLog(t, logPath, "type=assistant&limit=100&order=desc")
		})
	}
}

// OpenCode reports raw reasoning. It must never reach the user as progress:
// only a summary the executor marks as public may be shown.
func TestOpencodeReasoningIsNotForwardedAsProgress(t *testing.T) {
	a, _, _ := fakeOpencodeHost(t)
	var mu sync.Mutex
	var updates []string
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick",
		PublicUpdate: func(kind, text string) {
			mu.Lock()
			updates = append(updates, kind+":"+text)
			mu.Unlock()
		}})
	if err != nil || result != "quick-result" {
		t.Fatal("execution that reports reasoning", result, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 0 {
		t.Fatal("raw reasoning was forwarded as progress", updates)
	}
}

// The catalog's id is the name a request selects; modelID is the provider's
// upstream name. Options, the default model and the readiness wait all key on
// providerID/id.
func TestOpencodeSelectsModelsByTheirCatalogID(t *testing.T) {
	a, _, logPath := fakeOpencodeHost(t)
	options, err := a.Models(codexTestContext(t), "opencode")
	if err != nil || len(options) != 1 || options[0].ID != "p/m1" || !options[0].IsDefault {
		t.Fatal("options must use the selectable id", options, err)
	}
	// Without a chosen model the default is resolved and named by its id as well.
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Prompt: "quick"})
	if err != nil || result != "quick-result" {
		t.Fatal("execution on the default model", result, err)
	}
	if model, _ := sessionBody(t, logPath)["model"].(map[string]any); str(model, "id") != "m1" {
		t.Fatal("the session must select the default model by its id", model)
	}
}

// Yobo shows no native question form, so a native question would wait unseen.
// Every approval mode ends with the question action denied, after the rule
// that would otherwise allow it.
func TestOpencodeNativeQuestionsAreDeniedInEveryMode(t *testing.T) {
	for _, mode := range []string{"", "ask", "auto", "full"} {
		a, _, logPath := fakeOpencodeHost(t)
		if _, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick", ApprovalMode: mode}); err != nil {
			t.Fatal(mode, err)
		}
		rules, _ := sessionBody(t, logPath)["permissions"].([]any)
		if len(rules) == 0 {
			t.Fatal(mode, "no session rules")
		}
		last, _ := rules[len(rules)-1].(map[string]any)
		if str(last, "action") != "question" || str(last, "effect") != "deny" {
			t.Fatal(mode, "does not end with native questions denied", rules)
		}
	}
}

// A prompt the server refuses outright was never accepted: nothing runs and the
// native state is known, so it is an ordinary failure. Only a reply that was
// lost or failed on the server leaves the state unknown.
func TestOpencodeRefusedPromptIsNotAnUnknownNativeState(t *testing.T) {
	for _, tt := range []struct {
		prompt  string
		unknown bool
	}{
		{prompt: "reject-413", unknown: false},
		{prompt: "reject-502", unknown: true},
	} {
		a, _, logPath := fakeOpencodeHost(t)
		_, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: tt.prompt})
		if err == nil || errors.Is(err, ErrExecutionUnknown) != tt.unknown {
			t.Fatalf("%s: unknown native state = %t, want %t (%v)", tt.prompt, errors.Is(err, ErrExecutionUnknown), tt.unknown, err)
		}
		if !tt.unknown && !strings.Contains(err.Error(), "413") {
			t.Fatal("the refusal must reach the user with its status", err)
		}
		if strings.Contains(fakeOpencodeLog(logPath), "\ndelete\n") == false {
			t.Fatal("the refused run must still remove its session", fakeOpencodeLog(logPath))
		}
	}
}

// A probe that is cancelled, times out or meets an outage says nothing about
// the release. It is neither remembered nor reported as unsupported, so the
// next attempt probes again.
func TestOpencodeTransientProbeFailureIsNeitherCachedNorUnsupported(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_OPENAPI_FAILS", "1")
	a, _, logPath := fakeOpencodeHost(t)
	_, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"})
	if err == nil || !strings.Contains(err.Error(), "did not serve its API description") {
		t.Fatal("the outage must be reported", err)
	}
	if info, err := a.runtimes.Get("opencode"); err != nil || info.Status != "ready" {
		t.Fatal("a transient outage must not mark the release unsupported", info, err)
	}
	// The outage is over: the next process serves the description again.
	t.Setenv("YOBO_FAKE_OPENCODE_OPENAPI_FAILS", "")
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"})
	if err != nil || result != "quick-result" {
		t.Fatal("the next attempt must probe again", result, err)
	}
	if strings.Count(fakeOpencodeLog(logPath), "GET /openapi.json") != 2 {
		t.Fatal("the probe was not repeated", fakeOpencodeLog(logPath))
	}
}

// A decision that does not reach the server leaves the request pending. It is
// sent again until the server accepts it, without asking the user twice.
func TestOpencodePermissionDecisionIsResentUntilDelivered(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_REPLY_FAILS", "1")
	a, _, logPath := fakeOpencodeHost(t)
	var asked atomic.Int32
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "approval",
		Approve: func(context.Context, string, json.RawMessage) error { asked.Add(1); return nil }})
	if err != nil || result != "approved" {
		t.Fatal("the approval never reached the server", result, err)
	}
	if asked.Load() != 1 {
		t.Fatal("the user was asked more than once for one request", asked.Load())
	}
	requireLog(t, logPath, "permission-reply-lost once", "permission-reply once")
}

// A session that cannot be removed must neither fail nor repeat finished work.
// It is queued and removed by the next process that reaches the server.
func TestOpencodeFailedSessionRemovalIsRetriedNotReported(t *testing.T) {
	t.Setenv("YOBO_FAKE_OPENCODE_DELETE_FAILS", "1")
	a, _, logPath := fakeOpencodeHost(t)
	result, err := a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"})
	if err != nil || result != "quick-result" {
		t.Fatal("finished work must not fail because its cleanup failed", result, err)
	}
	a.opencodeOrphanMu.Lock()
	queued := len(a.opencodeOrphans)
	a.opencodeOrphanMu.Unlock()
	if queued != 1 {
		t.Fatal("the session was not queued for a later removal", queued)
	}
	t.Setenv("YOBO_FAKE_OPENCODE_DELETE_FAILS", "")
	if result, err = a.Execute(codexTestContext(t), Input{Engine: "opencode", Model: "p/m1", Prompt: "quick"}); err != nil || result != "quick-result" {
		t.Fatal("the next execution", result, err)
	}
	log := fakeOpencodeLog(logPath)
	if strings.Count(log, "\ndelete\n") != 2 || !strings.Contains(log, "delete-failed") {
		t.Fatal("the queued session and the new one must both be removed", log)
	}
	a.opencodeOrphanMu.Lock()
	defer a.opencodeOrphanMu.Unlock()
	if len(a.opencodeOrphans) != 0 {
		t.Fatal("a removed session stayed queued", a.opencodeOrphans)
	}
}

func TestOpencodeDetectionRequiresMajorVersionTwo(t *testing.T) {
	for _, tt := range []struct{ output, status, version string }{
		{"opencode v2.4.2", "ready", "2.4.2"},
		{"opencode 0.15.1", "unsupported", "0.15.1"},
		{"opencode v3.0.0", "unsupported", "3.0.0"},
		{"no version here", "unsupported", ""},
	} {
		path := filepath.Join(t.TempDir(), "opencode")
		if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\n' '"+tt.output+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		m := NewRuntimes(t.TempDir())
		info := m.find(context.Background(), "opencode", path)
		if info.Status != tt.status || info.Version != tt.version || !info.Authenticated {
			t.Fatal(tt.output, info)
		}
		if tt.status == "unsupported" && info.Error == "" {
			t.Fatal("an unsupported version must explain itself", tt.output)
		}
		// There is no managed installation: preparing must never download.
		m.Install("opencode")
		if m.installing["opencode"] || m.entries["opencode"].Status == "installing" {
			t.Fatal("OpenCode must not be installed by Yobo")
		}
		m.Close()
	}
}

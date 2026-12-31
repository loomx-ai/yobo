package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"yobo/server/internal/platform"
	"yobo/server/internal/process"
)

// OpenCode V2 speaks HTTP. Every execution owns one private server process, so
// state registered for its directory (Yobo's MCP bridge) never reaches another
// execution. One lazily started process serves stateless calls.

var opencodeServeArgs = []string{"serve", "--hostname", "127.0.0.1", "--port", "0"}
var opencodeListening = regexp.MustCompile(`^server listening on (http://127\.0\.0\.1:\d+)`)
var opencodeVersionNumber = regexp.MustCompile(`\d+\.\d+\.\d+`)

// The server ignores a closed stdin. This watchdog ends it within a second
// after Yobo disappears, so an agent never outlives its host.
const opencodeWatchdog = `p="$1"; shift
"$@" &
c=$!
while kill -0 "$c" 2>/dev/null && kill -0 "$p" 2>/dev/null; do sleep 1; done
kill -TERM "$c" 2>/dev/null
wait "$c" 2>/dev/null
`

// The API is experimental. Executing depends on exactly these operations; a
// server that lacks one is reported as unsupported instead of failing mid-run.
var opencodeRoutes = []string{
	"post /api/session", "get /api/session/{sessionID}", "delete /api/session/{sessionID}",
	"post /api/session/{sessionID}/prompt", "post /api/session/{sessionID}/interrupt",
	"get /api/session/{sessionID}/message", "get /api/session/{sessionID}/inbox",
	"get /api/session/{sessionID}/permission", "post /api/session/{sessionID}/permission/{requestID}/reply",
	"post /api/experimental/session/{sessionID}/wait",
	"put /api/experimental/session/{sessionID}/instructions/entries/{key}",
	"get /api/event", "get /api/model", "get /api/model/default",
	"put /api/experimental/mcp/{server}", "post /api/experimental/generate/text",
}

type opencodeClient struct {
	base, password string
	http           *http.Client
}

func (c *opencodeClient) do(ctx context.Context, method, path string, body any) (int, object, error) {
	var reader *bytes.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(data)
	} else {
		reader = bytes.NewReader(nil)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth("opencode", c.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return res.StatusCode, nil, err
	}
	out := object{}
	_ = json.Unmarshal(data, &out)
	return res.StatusCode, out, nil
}

// opencodeRejection is a reply the server refused with an HTTP status.
type opencodeRejection struct {
	status  int
	message string
}

func (e *opencodeRejection) Error() string { return fmt.Sprintf("HTTP %d %s", e.status, e.message) }

// refused reports a reply that turned the request away outright, so nothing
// of it was accepted. A lost connection or a server failure does not: the
// server may have taken the request before failing.
func (e *opencodeRejection) refused() bool {
	return e.status >= 400 && e.status < 500 && e.status != http.StatusRequestTimeout
}

// call returns the whole envelope so callers can read "data" as an object or a list.
func (c *opencodeClient) call(ctx context.Context, method, path string, body any) (object, error) {
	status, out, err := c.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		message := str(out, "message")
		if message == "" {
			message = str(out, "_tag")
		}
		return out, &opencodeRejection{status: status, message: message}
	}
	return out, nil
}

type opencodeProcess struct {
	client   *opencodeClient
	cmd      *process.Command
	ended    chan struct{}
	stderr   *boundedBuffer
	stopOnce sync.Once
}

func (a *Host) startOpencode(ctx context.Context, info RuntimeInfo, dir string) (*opencodeProcess, error) {
	password := token()
	executable, args := info.Path, opencodeServeArgs
	if runtime.GOOS != "windows" {
		executable = "/bin/sh"
		args = append([]string{"-c", opencodeWatchdog, "sh", strconv.Itoa(os.Getpid()), info.Path}, opencodeServeArgs...)
	}
	cmd := runtimeCommand(a.ctx, executable, args...)
	// The working directory is the session's default location.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+a.runtimes.Path(), "OPENCODE_PASSWORD="+password, "OPENCODE_DB="+filepath.Join(a.dataDir, "opencode.db"))
	if key := a.runtimes.agentKey(info); key != "" {
		cmd.Env = append(cmd.Env, "OPENCODE_API_KEY="+key)
	}
	p := &opencodeProcess{client: &opencodeClient{password: password, http: &http.Client{}}, cmd: cmd, ended: make(chan struct{}), stderr: &boundedBuffer{}}
	cmd.Stderr = p.stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("OpenCode could not start: %s", err)
	}
	listening := make(chan struct{})
	var once sync.Once
	go func() {
		scan := bufio.NewScanner(stdout)
		for scan.Scan() {
			if m := opencodeListening.FindStringSubmatch(scan.Text()); m != nil {
				p.client.base = m[1]
				once.Do(func() { close(listening) })
			}
		}
		once.Do(func() { close(listening) })
	}()
	go func() { _ = cmd.Wait(); close(p.ended) }()
	select {
	case <-listening:
	case <-ctx.Done():
		p.stop()
		return nil, ctx.Err()
	}
	if p.client.base == "" {
		p.stop()
		return nil, fmt.Errorf("OpenCode did not start its API: %s", p.stderr.String())
	}
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		status, _, err := p.client.do(ready, "GET", "/api/info", nil)
		if err == nil && status == 200 {
			return p, nil
		}
		select {
		case <-ready.Done():
			p.stop()
			return nil, errors.New("OpenCode did not become ready.")
		case <-p.ended:
			return nil, fmt.Errorf("OpenCode exited before it was ready: %s", p.stderr.String())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// stop ends the whole process group. The server is the watchdog's child rather
// than ours, so the group is probed directly before it is killed for good.
func (p *opencodeProcess) stop() {
	p.stopOnce.Do(func() {
		select {
		case <-p.ended:
			return
		default:
		}
		if p.cmd.Process == nil {
			return
		}
		_ = p.cmd.Terminate()
		select {
		case <-p.ended:
		case <-time.After(1500 * time.Millisecond):
			_ = p.cmd.Kill()
			<-p.ended
		}
		deadline := time.Now().Add(1500 * time.Millisecond)
		for !p.cmd.Exited() && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		_ = p.cmd.Kill()
	})
}

func (a *Host) probeOpencode(ctx context.Context, info RuntimeInfo, p *opencodeProcess) error {
	key := info.Path + "\x00" + info.Version
	a.opencodeProbeMu.Lock()
	known, done := a.opencodeProbed[key]
	a.opencodeProbeMu.Unlock()
	if done {
		return known
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	status, out, e := p.client.do(ctx, "GET", "/openapi.json", nil)
	if e != nil || status != 200 {
		// A cancelled, timed-out or unavailable reply says nothing about this
		// release. Nothing is remembered, so the next attempt probes again.
		return errors.New("OpenCode did not serve its API description.")
	}
	paths := obj(out, "paths")
	missing := []string{}
	for _, route := range opencodeRoutes {
		method, _, _ := strings.Cut(route, " ")
		if obj(paths, strings.TrimPrefix(route, method+" "))[method] == nil {
			missing = append(missing, route)
		}
	}
	var err error
	if len(missing) > 0 {
		// Only a document that was read and lacks an operation settles the question.
		log.Printf("OpenCode %s lacks required API operations: %s", info.Version, strings.Join(missing, ", "))
		err = errors.New("This OpenCode version does not provide the API that Yobo requires. Update OpenCode and try again.")
	}
	a.opencodeProbeMu.Lock()
	a.opencodeProbed[key] = err
	a.opencodeProbeMu.Unlock()
	if err != nil {
		a.runtimes.MarkUnsupported("opencode", err.Error())
	} else if info.Version != opencodeVerified {
		log.Printf("OpenCode %s differs from the verified %s; every required operation is present", info.Version, opencodeVerified)
	}
	return err
}

// opencodePermissions is the rule set of one session. Session rules are applied
// last and win over configured and agent rules. Only ask and full exist for
// OpenCode: it has no automatic reviewer.
func opencodePermissions(mode string) []any {
	rule := func(action, resource, effect string) object {
		return object{"action": action, "resource": resource, "effect": effect}
	}
	// Yobo shows no native question form, so a question would wait unseen until
	// the run timed out. The Bot asks through Yobo's own ask_user instead.
	questions := rule("question", "*", "deny")
	if mode == "full" {
		return []any{rule("*", "*", "allow"), questions}
	}
	return []any{
		rule("*", "*", "ask"),
		rule("read", "*", "allow"), rule("read", "*.env", "ask"), rule("read", "*.env.*", "ask"),
		rule("glob", "*", "allow"), rule("grep", "*", "allow"), rule("yobo_*", "*", "allow"),
		questions,
	}
}

func opencodeModel(selected string) (object, error) {
	provider, id, ok := strings.Cut(selected, "/")
	if !ok || provider == "" || id == "" {
		return nil, errors.New("Invalid OpenCode model.")
	}
	return object{"providerID": provider, "id": id}, nil
}

// opencodeCatalogWait bounds how long a model may take to appear in a catalog.
var opencodeCatalogWait = 20 * time.Second

// catalog waits until the server knows its models and, when want names one as
// providerID/id, until that model is listed. The catalog's id is the name a
// request selects; modelID is the provider's upstream name and may differ. A
// fresh process lists most providers about a second before the last one
// settles, and a model named until then is reported missing.
func (p *opencodeProcess) catalog(ctx context.Context, want string) ([]any, error) {
	ctx, cancel := context.WithTimeout(ctx, opencodeCatalogWait)
	defer cancel()
	for {
		out, err := p.client.call(ctx, "GET", "/api/model", nil)
		if err != nil && ctx.Err() == nil {
			return nil, fmt.Errorf("OpenCode did not list its models: %s", err)
		}
		rows, ready := array(out, "data"), false
		if len(rows) > 0 && want == "" {
			ready = true
		}
		for _, value := range rows {
			if row, ok := value.(map[string]any); ok && want != "" && catalogRef(row) == want {
				ready = true
			}
		}
		if ready {
			return rows, nil
		}
		select {
		case <-ctx.Done():
			if want != "" {
				return nil, errors.New("OpenCode did not offer the selected model. Choose another one.")
			}
			return nil, errors.New("OpenCode did not return any model. Check its configuration and try again.")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// catalogRef is the name a request uses to select a catalog entry.
func catalogRef(row object) string { return str(row, "providerID") + "/" + str(row, "id") }

func modelRef(model object) string { return str(model, "providerID") + "/" + str(model, "id") }

// defaultModel waits for the server's default: it is not resolved while the
// catalog is still loading. An empty directory selects the server's own.
func (p *opencodeProcess) defaultModel(ctx context.Context, dir string) object {
	ctx, cancel := context.WithTimeout(ctx, opencodeCatalogWait)
	defer cancel()
	if _, err := p.catalog(ctx, ""); err != nil {
		return nil
	}
	path := "/api/model/default"
	if dir != "" {
		path += "?" + url.QueryEscape("location[directory]") + "=" + url.QueryEscape(dir)
	}
	for {
		out, err := p.client.call(ctx, "GET", path, nil)
		data := obj(out, "data")
		if err == nil && str(data, "id") != "" {
			return object{"providerID": str(data, "providerID"), "id": str(data, "id")}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(250 * time.Millisecond):
		}
	}
}

type opencodeSession struct {
	ctx     context.Context
	in      Input
	sid     string
	mu      sync.Mutex
	names   map[string]string
	emitted map[string]bool
	// permissions keys native permission requests by id.
	permissions map[string]*opencodePermission
}

func (s *opencodeSession) active() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctx.Err() == nil
}

func (s *opencodeSession) tool(id, status string) {
	s.mu.Lock()
	name, seen := s.names[id], s.emitted[id]
	if status == "running" {
		s.emitted[id] = true
	}
	s.mu.Unlock()
	if status != "running" && !seen {
		return
	}
	raw, _ := json.Marshal(object{"update": object{"toolCallId": id, "title": name, "name": name, "status": status}})
	if s.in.NativeEvent != nil {
		s.in.NativeEvent(map[string]string{"running": "tool_call", "completed": "tool_call_update", "failed": "tool_call_update"}[status], raw)
	}
}

// handle processes one stream event. Deltas are best effort; completion and
// cancellation are confirmed through wait, interrupt and the session outcome.
// Reasoning is not forwarded: OpenCode reports raw reasoning, and only a
// summary the executor marks as public may be shown as progress.
func (a *Host) handleOpencodeEvent(p *opencodeProcess, s *opencodeSession, m object) {
	d := obj(m, "data")
	if sid := str(d, "sessionID"); sid != "" && sid != s.sid {
		return
	}
	if !s.active() {
		return
	}
	switch str(m, "type") {
	case "session.text.delta":
		if s.in.Progress != nil {
			s.in.Progress(str(d, "delta"))
		}
	case "session.tool.input.started":
		s.mu.Lock()
		s.names[str(d, "id")] = str(d, "name")
		s.mu.Unlock()
		s.tool(str(d, "id"), "running")
	case "session.tool.called":
		s.tool(str(d, "id"), "running")
	case "session.tool.success":
		s.tool(str(d, "id"), "completed")
	case "session.tool.failed":
		s.tool(str(d, "id"), "failed")
	case "permission.asked":
		a.requestOpencodePermission(p, s, d)
	}
}

// opencodePermission follows one native permission request. The user is asked
// once; the decision is then delivered again until the server accepts it.
type opencodePermission struct {
	asking    bool
	decision  string // Empty until the user has decided.
	replying  bool
	delivered bool
}

func (a *Host) requestOpencodePermission(p *opencodeProcess, s *opencodeSession, request object) {
	id := str(request, "id")
	s.mu.Lock()
	if id == "" || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	state := s.permissions[id]
	if state == nil {
		state = &opencodePermission{}
		s.permissions[id] = state
	}
	ask := state.decision == "" && !state.asking
	// A decision the server has not accepted yet is sent again, never re-asked.
	resend := !ask && !state.delivered && !state.replying
	if ask || resend {
		state.replying = true
		if ask {
			state.asking = true
		}
	}
	s.mu.Unlock()
	if !ask && !resend {
		return
	}
	// The user's decision may wait for a long time; never block the stream.
	go func() {
		if ask {
			decision := "reject"
			raw, _ := json.Marshal(request)
			if s.in.Approve != nil && s.in.Approve(s.ctx, "session/request_permission", raw) == nil && s.active() {
				decision = "once"
			}
			s.mu.Lock()
			state.decision, state.asking = decision, false
			s.mu.Unlock()
		}
		a.replyOpencodePermission(p, s, id, state)
	}()
}

// replyOpencodePermission delivers the decision. A reply that does not reach
// the server leaves the request pending, so the next poll sends it again.
func (a *Host) replyOpencodePermission(p *opencodeProcess, s *opencodeSession, id string, state *opencodePermission) {
	defer func() {
		s.mu.Lock()
		state.replying = false
		s.mu.Unlock()
	}()
	s.mu.Lock()
	decision, delivered := state.decision, state.delivered
	s.mu.Unlock()
	if decision == "" || delivered {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	if _, err := p.client.call(ctx, "POST", "/api/session/"+s.sid+"/permission/"+id+"/reply", object{"decision": decision}); err != nil {
		log.Printf("OpenCode permission reply %s will be retried: %s", id, err)
		return
	}
	s.mu.Lock()
	state.delivered = true
	s.mu.Unlock()
}

// events follows the live-only stream. A reconnect never replays, so pending
// permissions are re-read; the poller below remains the backstop.
func (a *Host) opencodeEvents(ctx context.Context, p *opencodeProcess, s *opencodeSession) {
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, "GET", p.client.base+"/api/event", nil)
		if err != nil {
			return
		}
		req.SetBasicAuth("opencode", p.client.password)
		res, err := p.client.http.Do(req)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
			continue
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			time.Sleep(200 * time.Millisecond)
			continue
		}
		scan := bufio.NewScanner(res.Body)
		scan.Buffer(make([]byte, 64<<10), 8<<20)
		for scan.Scan() {
			line := scan.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			m := object{}
			if json.Unmarshal([]byte(strings.TrimSpace(line[5:])), &m) == nil {
				a.handleOpencodeEvent(p, s, m)
			}
		}
		res.Body.Close()
	}
}

func (p *opencodeProcess) deleteSession(sid string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := p.client.call(ctx, "DELETE", "/api/session/"+sid, nil)
	var rejection *opencodeRejection
	if errors.As(err, &rejection) && rejection.status == http.StatusNotFound {
		// Already gone: the session no longer exists in the user's data.
		return nil
	}
	return err
}

// releaseOpencodeSession removes a finished session. A failed removal must
// neither fail nor repeat finished work: the session is queued and removed by
// the next process that can reach the server.
func (a *Host) releaseOpencodeSession(p *opencodeProcess, sid string) {
	if err := p.deleteSession(sid); err != nil {
		log.Printf("OpenCode session %s will be removed later: %s", sid, err)
		a.opencodeOrphanMu.Lock()
		a.opencodeOrphans[sid] = struct{}{}
		a.opencodeOrphanMu.Unlock()
	}
}

// releaseOpencodeOrphans removes sessions an earlier deletion could not.
func (a *Host) releaseOpencodeOrphans(p *opencodeProcess) {
	a.opencodeOrphanMu.Lock()
	pending := make([]string, 0, len(a.opencodeOrphans))
	for sid := range a.opencodeOrphans {
		pending = append(pending, sid)
	}
	a.opencodeOrphanMu.Unlock()
	for _, sid := range pending {
		if err := p.deleteSession(sid); err != nil {
			continue
		}
		a.opencodeOrphanMu.Lock()
		delete(a.opencodeOrphans, sid)
		a.opencodeOrphanMu.Unlock()
	}
}

func turnClosed(done chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// queued reports user input that has been accepted but not yet delivered. A
// queued message that has not started the agent would otherwise read as done.
func (p *opencodeProcess) queued(ctx context.Context, sid string) (bool, error) {
	out, err := p.client.call(ctx, "GET", "/api/session/"+sid+"/inbox", nil)
	if err != nil {
		return false, err
	}
	for _, value := range array(out, "data") {
		if item, ok := value.(map[string]any); ok && str(item, "type") == "user" {
			return true, nil
		}
	}
	return false, nil
}

var errOpencodeSessionGone = errors.New("The OpenCode session is no longer available.")

// An attachment that cannot be read fails the execution before anything is sent.
var errOpencodeAttachment = errors.New("The attachment could not be read or is too large.")

// opencodeVerified is the OpenCode release this adapter was exercised against
// end to end. Newer V2 releases are accepted once the route probe passes.
const opencodeVerified = "2.6.7"

func waitPath(sid string) string { return "/api/experimental/session/" + sid + "/wait" }

// idle probes the authoritative completion signal with a short deadline.
// gone means the server no longer knows the session, which ends the execution.
func (p *opencodeProcess) idle(sid string) (idle bool, gone bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	probe, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	status, _, err := p.client.do(probe, "POST", waitPath(sid), nil)
	if err != nil || status < 200 || status >= 300 {
		return false, status == http.StatusNotFound
	}
	queued, err := p.queued(ctx, sid)
	return err == nil && !queued, false
}

// opencodeTurn reports the agent stopping (done) or the session becoming
// unusable (failure). Completion is never inferred from the event stream.
type opencodeTurn struct {
	done    chan struct{}
	failure chan error
}

func newOpencodeTurn() *opencodeTurn {
	return &opencodeTurn{done: make(chan struct{}), failure: make(chan error, 1)}
}

// waitOpencodeTurn closes done once the agent stops and nothing is left
// queued. A session the server no longer knows is reported, never retried.
func (a *Host) waitOpencodeTurn(p *opencodeProcess, sid string, turn *opencodeTurn) {
	ctx, cancel := context.WithCancel(a.ctx)
	go func() {
		<-turn.done
		cancel()
	}()
	defer close(turn.done)
	fail := func(err error) {
		select {
		case turn.failure <- err:
		default:
		}
	}
	for attempts := 0; attempts < 100 && ctx.Err() == nil; {
		status, _, err := p.client.do(ctx, "POST", waitPath(sid), nil)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fail(err)
			return
		}
		if status == http.StatusNotFound {
			fail(errOpencodeSessionGone)
			return
		}
		if status < 200 || status >= 300 {
			fail(fmt.Errorf("HTTP %d", status))
			return
		}
		queued, err := p.queued(ctx, sid)
		if err != nil {
			if ctx.Err() == nil {
				fail(err)
			}
			return
		}
		if !queued {
			return
		}
		attempts++
		time.Sleep(100 * time.Millisecond)
	}
}

// opencodeFailure marks a run the server ended because the model was not
// loaded yet. Such a run spent nothing and is worth trying again.
type opencodeFailure struct {
	err   error
	model bool
}

func (e *opencodeFailure) Error() string { return e.err.Error() }
func (e *opencodeFailure) Unwrap() error { return e.err }

// opencodeResult reads the turn's outcome. Messages are requested newest first
// by name rather than in the server's default order, and only those newer than
// the prompt that started the turn count: the newest assistant text is the
// reply and the newest assistant error the failure. A turn may span several
// messages and pages; earlier turns are never read as this turn's reply.
func (a *Host) opencodeResult(ctx context.Context, p *opencodeProcess, sid string, since float64, report usageSink) (string, error) {
	out, err := p.client.call(ctx, "GET", "/api/session/"+sid, nil)
	if err != nil {
		return "", fmt.Errorf("%w: reading the OpenCode result: %s", ErrExecutionUnknown, err)
	}
	session := obj(out, "data")
	reportOpencodeUsage(report, sid, session)
	outcome := str(session, "outcome")
	failed := outcome != "" && outcome != "succeeded"
	final, failure := "", ""
	query := "type=assistant&limit=100&order=desc"
scan:
	for page := 0; page < 20 && (final == "" || failed && failure == ""); page++ {
		out, err := p.client.call(ctx, "GET", "/api/session/"+sid+"/message?"+query, nil)
		if err != nil {
			return "", fmt.Errorf("%w: reading the OpenCode result: %s", ErrExecutionUnknown, err)
		}
		messages := array(out, "data")
		if len(messages) == 0 {
			break
		}
		for _, value := range messages {
			message, _ := value.(map[string]any)
			if created, _ := obj(message, "time")["created"].(float64); since > 0 && created < since {
				break scan
			}
			if failure == "" {
				failure = str(obj(message, "error"), "message")
			}
			var text []string
			for _, part := range array(message, "content") {
				if item, ok := part.(map[string]any); ok && str(item, "type") == "text" {
					text = append(text, str(item, "text"))
				}
			}
			if joined := strings.Join(text, ""); final == "" && strings.TrimSpace(joined) != "" {
				final = joined
			}
		}
		// The order names the first page; later pages follow the cursor.
		next := str(obj(out, "cursor"), "next")
		if next == "" {
			break
		}
		query = "type=assistant&limit=100&cursor=" + url.QueryEscape(next)
	}
	if failed && failure != "" {
		return "", &opencodeFailure{err: fmt.Errorf("OpenCode execution failed: %s", failure), model: strings.HasPrefix(failure, "Model not found")}
	}
	if failed {
		return "", fmt.Errorf("OpenCode execution did not complete: %s", outcome)
	}
	return final, nil
}

func (a *Host) interruptOpencode(ctx context.Context, p *opencodeProcess, sid string, done chan struct{}, report usageSink) error {
	wait, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	if _, err := p.client.call(wait, "POST", "/api/session/"+sid+"/interrupt", nil); err != nil {
		log.Printf("OpenCode interrupt %s: %s", sid, err)
	}
	select {
	case <-done:
		if report != nil {
			read, stop := context.WithTimeout(wait, 250*time.Millisecond)
			defer stop()
			if out, err := p.client.call(read, "GET", "/api/session/"+sid, nil); err == nil {
				reportOpencodeUsage(report, sid, obj(out, "data"))
			}
		}
	case <-wait.Done():
	case <-p.ended:
	}
	// The private process is stopped by the caller whatever the answer was.
	return ctx.Err()
}

// interruptOpencodeBestEffort asks a session to stop without waiting for a
// confirmation; the private process is ended right after anyway.
func (a *Host) interruptOpencodeBestEffort(p *opencodeProcess, sid string) {
	ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
	defer cancel()
	if _, err := p.client.call(ctx, "POST", "/api/session/"+sid+"/interrupt", nil); err != nil {
		log.Printf("OpenCode interrupt %s: %s", sid, err)
	}
}

func (a *Host) executeOpencode(ctx context.Context, info RuntimeInfo, in Input) (result string, resultErr error) {
	dir := in.Directory
	if dir == "" {
		dir = a.dataDir
	}
	p, err := a.startOpencode(ctx, info, dir)
	if err != nil {
		return "", err
	}
	defer p.stop()
	if err := a.probeOpencode(ctx, info, p); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	body := object{
		"title": "Yobo", "location": object{"directory": dir}, "agent": "build",
		"permissions": opencodePermissions(in.ApprovalMode), "metadata": object{"yobo": object{"version": 1, "instance": a.opencodeInstance}},
	}
	if in.SessionTitle != "" {
		body["title"] = in.SessionTitle
	}
	selected := in.Model
	if in.Model != "" {
		if body["model"], err = opencodeModel(in.Model); err != nil {
			return "", err
		}
	} else if shared, e := a.sharedOpencode(ctx, info); e == nil {
		// Resolving the default here spares this process from waiting for it.
		if model := shared.defaultModel(ctx, dir); model != nil {
			body["model"], selected = model, modelRef(model)
		}
	}
	closeTools := func() {}
	if len(in.Tools) > 0 {
		address, bearer, closeServer, e := toolServer(ctx, in)
		if e != nil {
			return "", e
		}
		closeTools = closeServer
		config := object{"type": "remote", "url": address, "headers": object{"Authorization": "Bearer " + bearer}, "codemode": false, "timeout": object{"execution": 1_800_000}}
		if _, e := p.client.call(ctx, "PUT", "/api/experimental/mcp/yobo?"+url.QueryEscape("location[directory]")+"="+url.QueryEscape(dir), object{"config": config}); e != nil {
			closeTools()
			return "", fmt.Errorf("OpenCode did not connect Yobo's tools: %s", e)
		}
	}
	defer closeTools()
	if a.lockOpencodeInstance() != nil {
		return "", errors.New("OpenCode sessions could not be marked as owned by this Yobo instance.")
	}
	// Sessions an earlier deletion could not remove are retried whenever a
	// process can reach the server.
	a.releaseOpencodeOrphans(p)
	// The catalog lists a model a moment before a fresh server can serve it.
	// Waiting here bounds that window; the retries below cover the rest of it.
	if _, err := p.catalog(ctx, selected); err != nil {
		return "", err
	}
	// run owns one native session, from its creation to its deletion.
	run := func() (string, error) {
		setupCtx, setupCancel := context.WithTimeout(a.ctx, 45*time.Second)
		defer setupCancel()
		out, err := p.client.call(setupCtx, "POST", "/api/session", body)
		if err != nil {
			return "", fmt.Errorf("OpenCode did not create a session: %s", err)
		}
		sid := str(obj(out, "data"), "id")
		if sid == "" {
			return "", errors.New("OpenCode did not return a session ID.")
		}
		// The session is removed when the run ends; a failed removal is retried
		// later rather than turned into a failure of finished work.
		defer a.releaseOpencodeSession(p, sid)
		if in.Native != nil {
			in.Native(sid)
		}
		if in.Instructions != "" {
			if _, err := p.client.call(setupCtx, "PUT", "/api/experimental/session/"+sid+"/instructions/entries/yobo", object{"value": in.Instructions}); err != nil {
				return "", fmt.Errorf("OpenCode did not accept the instructions: %s", err)
			}
		}
		if err = ctx.Err(); err != nil {
			return "", err
		}
		s := &opencodeSession{ctx: ctx, in: in, sid: sid, names: map[string]string{}, emitted: map[string]bool{}, permissions: map[string]*opencodePermission{}}
		streamCtx, stopStream := context.WithCancel(a.ctx)
		defer stopStream()
		go a.opencodeEvents(streamCtx, p, s)
		go func() {
			ticker := time.NewTicker(2 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-streamCtx.Done():
					return
				case <-ticker.C:
					out, e := p.client.call(streamCtx, "GET", "/api/session/"+sid+"/permission", nil)
					if e != nil {
						continue
					}
					for _, value := range array(out, "data") {
						if request, ok := value.(map[string]any); ok {
							a.requestOpencodePermission(p, s, request)
						}
					}
				}
			}
		}()
		// since is the creation time of the message that started the current turn.
		var since float64
		current := in.Model
		send := func(text string, paths []string, delivery string) error {
			body := object{"text": text}
			if delivery != "" {
				body["delivery"] = delivery
			}
			files := []any{}
			for _, path := range paths {
				file, e := os.Open(path)
				if e != nil {
					return errOpencodeAttachment
				}
				data, e := io.ReadAll(io.LimitReader(file, (20<<20)+1))
				file.Close()
				if e != nil || len(data) > 20<<20 {
					return errOpencodeAttachment
				}
				files = append(files, object{"uri": "data:" + http.DetectContentType(data) + ";base64," + base64.StdEncoding.EncodeToString(data)})
			}
			if len(files) > 0 {
				body["files"] = files
			}
			out, e := p.client.call(ctx, "POST", "/api/session/"+sid+"/prompt", body)
			if e != nil {
				in.inputSent(false)
			} else {
				in.inputSent(len(files) > 0)
			}
			if e == nil && delivery == "" {
				since, _ = obj(obj(out, "data"), "time")["created"].(float64)
			}
			return e
		}
		// Completion is authoritative through wait, never inferred from the stream.
		if err := send(in.Prompt, in.ImagePaths, ""); err != nil {
			if ctx.Err() != nil {
				// The caller stopped the execution. The message may already have
				// been accepted, so ask the session to stop as well; the private
				// process is ended before this returns either way.
				a.interruptOpencodeBestEffort(p, sid)
				return "", ctx.Err()
			}
			if errors.Is(err, errOpencodeAttachment) {
				return "", err
			}
			var rejection *opencodeRejection
			if errors.As(err, &rejection) && rejection.refused() {
				// Refused outright: nothing was accepted and nothing is running.
				// That is an ordinary failure, not an unknown native state.
				return "", fmt.Errorf("OpenCode did not accept the message: %s", err)
			}
			return "", fmt.Errorf("%w: prompt: %s", ErrExecutionUnknown, err)
		}
		turn := newOpencodeTurn()
		go a.waitOpencodeTurn(p, sid, turn)
		for {
			var update Followup
			select {
			case update = <-in.Followups:
			case <-turn.done:
				select {
				case failure := <-turn.failure:
					// A dead private process stopped the execution for certain; only a
					// live server that lost the session leaves the state unknown. The
					// watchdog notices its child at one-second intervals.
					select {
					case <-p.ended:
					case <-time.After(1500 * time.Millisecond):
					}
					select {
					case <-p.ended:
						return "", fmt.Errorf("The OpenCode process ended unexpectedly: %s", p.stderr.String())
					default:
						return "", fmt.Errorf("%w: %s", ErrExecutionUnknown, failure)
					}
				default:
				}
				select {
				case update = <-in.Followups:
				default:
					if in.Seal != nil && !in.Seal() {
						continue
					}
					idle, gone := p.idle(sid)
					if gone {
						return "", fmt.Errorf("%w: %s", ErrExecutionUnknown, errOpencodeSessionGone)
					}
					if !idle {
						turn = newOpencodeTurn()
						go a.waitOpencodeTurn(p, sid, turn)
						continue
					}
					return a.opencodeResult(ctx, p, sid, since, in.Usage)
				}
			case <-ctx.Done():
				return "", a.interruptOpencode(ctx, p, sid, turn.done, in.Usage)
			case <-p.ended:
				return "", fmt.Errorf("The OpenCode process ended unexpectedly: %s", p.stderr.String())
			}
			if next := update.Selection; next != nil && next.Model != current {
				var model object
				var err error
				if next.Model == "" {
					model = p.defaultModel(ctx, dir)
					if model == nil {
						err = ErrModelUnavailable
					}
				} else {
					model, err = opencodeModel(next.Model)
				}
				if err == nil {
					_, err = p.client.call(ctx, "POST", "/api/session/"+sid+"/model", object{"model": model})
				}
				if err != nil {
					update.rejectSelection()
					continue
				}
				current = next.Model
			}
			delivery := ""
			if !turnClosed(turn.done) {
				delivery = "steer"
			}
			err := send(update.Prompt, update.ImagePaths, delivery)
			if err == nil && delivery == "" {
				turn = newOpencodeTurn()
				go a.waitOpencodeTurn(p, sid, turn)
			}
			if update.Accepted != nil {
				update.Accepted(err)
			}
			if err != nil {
				return "", fmt.Errorf("Additional input was not confirmed: %w", err)
			}
		}
	}
	started := time.Now()
	for tries := 1; ; tries++ {
		result, err := run()
		var failure *opencodeFailure
		if err == nil || !errors.As(err, &failure) || !failure.model || tries >= 8 || time.Since(started) > opencodeCatalogWait {
			return result, err
		}
		// A model the server listed but cannot serve yet fails the run at once
		// and spends nothing: try again with a fresh session.
		time.Sleep(400 * time.Millisecond)
	}
}

// sharedOpencode returns the one lazily started process that serves stateless
// calls. It is replaced only when the installation changes and stops after
// ten idle minutes, so users who never select OpenCode pay nothing.
func (a *Host) sharedOpencode(ctx context.Context, info RuntimeInfo) (*opencodeProcess, error) {
	a.opencodeMu.Lock()
	defer a.opencodeMu.Unlock()
	if a.ctx.Err() != nil {
		return nil, a.ctx.Err()
	}
	if p := a.opencodeShared; p != nil {
		alive := true
		select {
		case <-p.ended:
			alive = false
		default:
		}
		if alive && a.opencodeSharedInfo.Path == info.Path && a.opencodeSharedInfo.Version == info.Version && a.opencodeSharedInfo.CredentialRevision == info.CredentialRevision {
			a.touchOpencode()
			return p, nil
		}
		p.stop()
		a.opencodeShared = nil
	}
	p, err := a.startOpencode(ctx, info, a.dataDir)
	if err != nil {
		return nil, err
	}
	if err := a.probeOpencode(ctx, info, p); err != nil {
		p.stop()
		return nil, err
	}
	a.opencodeShared, a.opencodeSharedInfo = p, info
	a.releaseOpencodeOrphans(p)
	if !a.opencodeCleaned {
		a.opencodeCleaned = true
		if a.lockOpencodeInstance() == nil {
			go a.cleanOpencode(p)
		}
	}
	a.touchOpencode()
	return p, nil
}

func (a *Host) touchOpencode() {
	if a.opencodeIdle != nil {
		a.opencodeIdle.Stop()
	}
	a.opencodeIdle = time.AfterFunc(10*time.Minute, func() {
		a.opencodeMu.Lock()
		defer a.opencodeMu.Unlock()
		if p := a.opencodeShared; p != nil {
			p.stop()
			a.opencodeShared = nil
		}
	})
}

// lockOpencodeInstance marks this instance as alive in the shared data
// directory. The operating system drops the lock when the process exits, so a
// later instance can tell the leftovers of an exited owner from the sessions
// of a live one. The file itself is left behind for that check.
func (a *Host) lockOpencodeInstance() error {
	a.opencodeLockMu.Lock()
	defer a.opencodeLockMu.Unlock()
	if a.opencodeLock != nil {
		return nil
	}
	f, err := os.OpenFile(opencodeLockPath(a.dataDir, a.opencodeInstance), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	if err := platform.TryLock(f); err != nil {
		f.Close()
		return err
	}
	a.opencodeLock = f
	return nil
}

func opencodeLockPath(dir, instance string) string {
	return filepath.Join(dir, "opencode-"+instance+".lock")
}

// ownerExited reports whether the instance that owns a lock file has gone: its
// file exists here and nobody holds it. A file that does not exist says
// nothing, because its owner may run with another data directory.
func ownerExited(path string) bool {
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := platform.TryLock(f); err != nil {
		return false
	}
	_ = platform.Unlock(f)
	return true
}

// opencodeOwnerNamed accepts only an identifier this adapter could have written,
// so session metadata can never name a file outside the data directory.
func opencodeOwnerNamed(owner string) bool {
	return owner != "" && !strings.ContainsAny(owner, `/\.`) && len(owner) <= 64
}

// Processes using the same Yobo data directory can overlap. Only reclaim
// sessions with a known owner whose lock has been released.
func (a *Host) cleanOpencode(p *opencodeProcess) {
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	out, err := p.client.call(ctx, "GET", "/api/session?search=Yobo&limit=100", nil)
	if err != nil {
		return
	}
	leftovers := map[string][]string{}
	for _, value := range array(out, "data") {
		row, _ := value.(map[string]any)
		owner := str(obj(obj(row, "metadata"), "yobo"), "instance")
		if !opencodeOwnerNamed(owner) || owner == a.opencodeInstance || !strings.HasPrefix(str(row, "title"), "Yobo") {
			continue
		}
		leftovers[owner] = append(leftovers[owner], str(row, "id"))
	}
	for owner, sessions := range leftovers {
		if !ownerExited(opencodeLockPath(a.dataDir, owner)) {
			continue
		}
		for _, sid := range sessions {
			if e := p.deleteSession(sid); e != nil {
				log.Printf("OpenCode leftover session %s: %s", sid, e)
			}
		}
	}
	// Lock files of exited owners are removed so the directory does not fill up.
	files, _ := filepath.Glob(filepath.Join(a.dataDir, "opencode-*.lock"))
	for _, file := range files {
		if file != opencodeLockPath(a.dataDir, a.opencodeInstance) && ownerExited(file) {
			_ = os.Remove(file)
		}
	}
}

func (a *Host) opencodeModels(ctx context.Context, info RuntimeInfo) ([]ModelOption, error) {
	p, err := a.sharedOpencode(ctx, info)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rows, err := p.catalog(ctx, "")
	if err != nil {
		return nil, err
	}
	// The default resolves once the last provider has settled; reading the list
	// again then yields the complete catalog rather than its early part.
	wait, stop := context.WithTimeout(ctx, 5*time.Second)
	defaultModel := p.defaultModel(wait, "")
	stop()
	fallback := ""
	if defaultModel != nil {
		if rows, err = p.catalog(ctx, ""); err != nil {
			return nil, err
		}
		fallback = modelRef(defaultModel)
	}
	options := []ModelOption{}
	for _, value := range rows {
		row, _ := value.(map[string]any)
		if row["enabled"] == false || str(row, "id") == "" {
			continue
		}
		id := catalogRef(row)
		label := str(row, "name")
		if label == "" {
			label = id
		}
		options = append(options, ModelOption{ID: id, Label: label, IsDefault: id == fallback})
	}
	return options, nil
}

func (h *Host) observeOpencode(ctx context.Context, info RuntimeInfo, in observationInput) (string, error) {
	p, err := h.sharedOpencode(ctx, info)
	if err != nil {
		return "", errors.New("OpenCode observation is unavailable. Check the Agent in Settings.")
	}
	body := object{"prompt": in.Prompt}
	if in.Instructions != "" {
		body["prompt"] = in.Instructions + "\n\n" + in.Prompt
	}
	selected := in.Model
	if in.Model != "" {
		if body["model"], err = opencodeModel(in.Model); err != nil {
			return "", err
		}
	} else if model := p.defaultModel(ctx, h.dataDir); model != nil {
		body["model"], selected = model, modelRef(model)
	}
	if _, err := p.catalog(ctx, selected); err != nil {
		return "", err
	}
	// A listed model can still be refused for a moment. That refusal is free,
	// so it is retried within the same bound instead of being reported.
	deadline := time.Now().Add(opencodeCatalogWait)
	for {
		out, err := p.client.call(ctx, "POST", "/api/experimental/generate/text", body)
		if err == nil {
			return str(obj(out, "data"), "text"), nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if str(out, "_tag") != "ModelNotFoundError" || time.Now().After(deadline) {
			return "", fmt.Errorf("OpenCode observation failed: %s", err)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

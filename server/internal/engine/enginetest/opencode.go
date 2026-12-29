package enginetest

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A private OpenCode V2 server for one execution. Scenarios are selected by
// the prompt text, matching the other fake engines. Every request is logged
// so tests can assert on the exact protocol traffic.
type fakeOpencode struct {
	mu       sync.Mutex
	log      *os.File
	outcome  string
	finished bool
	done     chan struct{}
	events   chan string
	prompts  int
	pending  []map[string]any
	bridge   string
	auth     string
	vanished bool
	// history holds the session's messages in creation order. The list endpoint
	// serves them newest first unless asc is named, as the real server does.
	history    []map[string]any
	clock      float64
	promptTime float64
	descending bool
	pageSize   int
	// Failures that happen N times and then stop, to model transient outages.
	replyFailures   int
	deleteFailures  int
	openapiFailures int
	// Set once the model catalog has been requested, as on the real server.
	modelsReady  bool
	late         int // m1 stays unlisted for this many milliseconds
	born         time.Time
	sessionModel string
	coldTrials   int
	observeCold  int
}

// knows reports whether the catalog already lists the model, as the real server
// does while providers are still settling. Requests select a model by its id.
func (f *fakeOpencode) knows(model string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.modelsReady || model == "" {
		return f.modelsReady
	}
	return model != "m1" || f.late <= 0 || time.Since(f.born) >= time.Duration(f.late)*time.Millisecond
}

func (f *fakeOpencode) sessionModelID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessionModel
}

// add appends a message created now, or created at an explicit time so that a
// message can predate the prompt of the current turn.
func (f *fakeOpencode) add(kind, text, failure string, toolOnly bool, created float64) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock += 1000
	if created == 0 {
		created = f.clock
	}
	content := []any{}
	if toolOnly {
		content = append(content, map[string]any{"type": "tool", "id": "t1", "name": "yobo_shared_tool", "state": map[string]any{"status": "completed"}})
	}
	if text != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	message := map[string]any{"id": fmt.Sprintf("msg_%d", len(f.history)+1), "type": kind, "time": map[string]any{"created": created}, "content": content}
	if failure != "" {
		message["error"] = map[string]any{"type": "ProviderError", "message": failure}
	}
	f.history = append(f.history, message)
	return created
}

var fakeOpencodeRoutes = []string{
	"/api/session", "/api/session/{sessionID}", "/api/session/{sessionID}/prompt", "/api/session/{sessionID}/interrupt",
	"/api/session/{sessionID}/message", "/api/session/{sessionID}/inbox", "/api/session/{sessionID}/permission",
	"/api/session/{sessionID}/permission/{requestID}/reply", "/api/experimental/session/{sessionID}/wait",
	"/api/experimental/session/{sessionID}/instructions/entries/{key}", "/api/experimental/mcp/{server}",
	"/api/experimental/generate/text", "/api/event", "/api/model", "/api/model/default",
}

func (f *fakeOpencode) note(format string, args ...any) {
	fmt.Fprintf(f.log, format+"\n", args...)
}

func (f *fakeOpencode) emit(value map[string]any) {
	data, _ := json.Marshal(value)
	select {
	case f.events <- string(data):
	default:
	}
}

func (f *fakeOpencode) text(delta string) {
	f.emit(map[string]any{"type": "session.text.delta", "data": map[string]any{"sessionID": "ses_fake", "delta": delta}})
}

func (f *fakeOpencode) reply(text string) {
	f.add("assistant", text, "", false, 0)
	f.finish("succeeded")
}

// take hands out one of a kind of transient failure, if any are left.
func (f *fakeOpencode) take(counter *int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if *counter <= 0 {
		return false
	}
	*counter--
	return true
}

// finish completes the turn once, whichever path gets there first.
func (f *fakeOpencode) finish(outcome string) {
	f.mu.Lock()
	if f.finished {
		f.mu.Unlock()
		return
	}
	f.finished, f.outcome = true, outcome
	f.mu.Unlock()
	// Let the stream drain before the authoritative signal arrives.
	time.Sleep(150 * time.Millisecond)
	close(f.done)
}

func (f *fakeOpencode) toolCall() {
	f.mu.Lock()
	bridge, auth := f.bridge, f.auth
	f.mu.Unlock()
	if bridge == "" {
		f.add("assistant", "", "no bridge", false, 0)
		f.finish("failed")
		return
	}
	body := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"shared_tool","arguments":{"x":"y"}}}`)
	req, _ := http.NewRequest(http.MethodPost, bridge, body)
	req.Header.Set("Authorization", auth)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		f.add("assistant", "", err.Error(), false, 0)
		f.finish("failed")
		return
	}
	var reply struct {
		Result struct {
			Content []struct{ Text string }
		}
	}
	_ = json.NewDecoder(res.Body).Decode(&reply)
	res.Body.Close()
	text := ""
	if len(reply.Result.Content) > 0 {
		text = reply.Result.Content[0].Text
	}
	f.emit(map[string]any{"type": "session.tool.input.started", "data": map[string]any{"sessionID": "ses_fake", "id": "t1", "name": "yobo_shared_tool"}})
	f.emit(map[string]any{"type": "session.tool.called", "data": map[string]any{"sessionID": "ses_fake", "id": "t1", "input": map[string]any{"x": "y"}}})
	f.emit(map[string]any{"type": "session.tool.success", "data": map[string]any{"sessionID": "ses_fake", "id": "t1"}})
	f.add("assistant", text, "", false, 0)
	f.finish("succeeded")
}

func (f *fakeOpencode) run(prompt string) {
	switch {
	case strings.HasPrefix(prompt, "quick"):
		// Raw reasoning is reported too; Yobo must not forward it as progress.
		f.emit(map[string]any{"type": "session.reasoning.ended", "data": map[string]any{"sessionID": "ses_fake", "text": "raw chain of thought"}})
		f.text("quick")
		f.text("-result")
		f.reply("quick-result")
	case strings.HasPrefix(prompt, "multi"), strings.HasPrefix(prompt, "paged"):
		// A turn with an interim reply, the final answer and a tool-only tail.
		f.add("assistant", "interim reply", "", false, 0)
		f.add("assistant", "final answer", "", false, 0)
		f.add("assistant", "", "", true, 0)
		f.finish("succeeded")
	case strings.HasPrefix(prompt, "previous"):
		// An earlier turn's reply predates the prompt; this turn has no text.
		f.add("assistant", "old reply", "", false, f.promptClock()-5000)
		f.add("assistant", "", "", true, 0)
		f.finish("succeeded")
	case strings.HasPrefix(prompt, "fail"):
		f.add("assistant", "", "boom", false, 0)
		f.finish("failed")
	case strings.HasPrefix(prompt, "cold"):
		// The first run names a model the server has listed but cannot serve yet.
		f.mu.Lock()
		first := f.coldTrials == 0
		f.coldTrials++
		f.mu.Unlock()
		if first {
			f.add("assistant", "", "Model not found: p/m1", false, 0)
			f.finish("failed")
		} else {
			f.reply("quick-result")
		}
	case strings.HasPrefix(prompt, "crash"):
		// Let the prompt reply reach Yobo before the process disappears.
		time.Sleep(150 * time.Millisecond)
		os.Exit(3)
	case strings.HasPrefix(prompt, "hold"):
		select {}
	case strings.HasPrefix(prompt, "vanish"):
		// The session disappears underneath a running execution.
		f.mu.Lock()
		f.vanished = true
		f.mu.Unlock()
	case strings.HasPrefix(prompt, "approval"):
		request := map[string]any{"id": "per_1", "sessionID": "ses_fake", "action": "shell", "resources": []any{"echo hi"}}
		f.mu.Lock()
		f.pending = append(f.pending, request)
		f.mu.Unlock()
		f.emit(map[string]any{"type": "permission.asked", "data": request})
	case strings.HasPrefix(prompt, "steer"):
		go func() {
			for {
				f.mu.Lock()
				n := f.prompts
				f.mu.Unlock()
				if n >= 2 {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			f.reply("steered")
		}()
	case strings.HasPrefix(prompt, "tool"):
		f.toolCall()
	default:
		f.reply("done")
	}
}

func (f *fakeOpencode) promptClock() float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.promptTime
}

func opencodeProcess() {
	if os.Getenv("YOBO_FAKE_OPENCODE") != "1" {
		return
	}
	logPath := ""
	for i, value := range os.Args {
		if value == "--" && i+1 < len(os.Args) {
			logPath = os.Args[i+1]
		}
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(1)
	}
	fmt.Fprintln(logFile, "database", os.Getenv("OPENCODE_DB"))
	envInt := func(name string) int {
		value, _ := strconv.Atoi(os.Getenv(name))
		return value
	}
	// The message list is deliberately oldest first unless desc is named, unlike
	// the real server's default: a caller that relies on the default is caught.
	f := &fakeOpencode{log: logFile, done: make(chan struct{}), events: make(chan string, 32), born: time.Now(),
		clock: 1_000_000, descending: false, pageSize: envInt("YOBO_FAKE_OPENCODE_PAGE_SIZE"),
		replyFailures: envInt("YOBO_FAKE_OPENCODE_REPLY_FAILS"), deleteFailures: envInt("YOBO_FAKE_OPENCODE_DELETE_FAILS"),
		openapiFailures: envInt("YOBO_FAKE_OPENCODE_OPENAPI_FAILS"), late: envInt("YOBO_FAKE_OPENCODE_CATALOG_LATE_MS"),
		observeCold: envInt("YOBO_FAKE_OPENCODE_OBSERVE_COLD")}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(1)
	}
	jsonReply := func(w http.ResponseWriter, status int, value any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	}
	notFound := func(w http.ResponseWriter) {
		jsonReply(w, http.StatusNotFound, map[string]any{"_tag": "SessionNotFoundError", "message": "Session not found"})
	}
	unavailable := func(w http.ResponseWriter) {
		jsonReply(w, http.StatusServiceUnavailable, map[string]any{"_tag": "ServiceUnavailableError", "message": "Service unavailable"})
	}
	body := func(r *http.Request) map[string]any {
		value := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&value)
		return value
	}
	password := os.Getenv("OPENCODE_PASSWORD")
	mux := http.NewServeMux()
	guard := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			// Yobo always sets its own password; a request without it is refused.
			if _, passed, _ := r.BasicAuth(); password == "" || passed != password {
				f.note("unauthorized %s", r.URL.Path)
				jsonReply(w, http.StatusUnauthorized, map[string]any{"_tag": "UnauthorizedError"})
				return
			}
			f.note("%s %s", r.Method, r.URL.RequestURI())
			handler(w, r)
		}
	}
	mux.HandleFunc("GET /api/info", guard(func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, http.StatusOK, map[string]any{"version": "2.4.2"})
	}))
	mux.HandleFunc("GET /openapi.json", guard(func(w http.ResponseWriter, r *http.Request) {
		// A transient outage says nothing about what the release offers.
		if f.take(&f.openapiFailures) {
			unavailable(w)
			return
		}
		paths := map[string]any{}
		for _, path := range fakeOpencodeRoutes {
			paths[path] = map[string]any{"get": map[string]any{}, "post": map[string]any{}, "put": map[string]any{}, "delete": map[string]any{}, "patch": map[string]any{}}
		}
		// YOBO_FAKE_OPENCODE_OMIT_ROUTE simulates a release that lacks an operation.
		delete(paths, os.Getenv("YOBO_FAKE_OPENCODE_OMIT_ROUTE"))
		jsonReply(w, http.StatusOK, map[string]any{"paths": paths})
	}))
	mux.HandleFunc("GET /api/event", guard(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"server.connected\",\"data\":{}}\n\n")
		w.(http.Flusher).Flush()
		for {
			select {
			case <-r.Context().Done():
				return
			case data := <-f.events:
				fmt.Fprintf(w, "data: %s\n\n", data)
				w.(http.Flusher).Flush()
			case <-time.After(10 * time.Second):
				fmt.Fprint(w, ": heartbeat\n\n")
				w.(http.Flusher).Flush()
			}
		}
	}))
	mux.HandleFunc("POST /api/session", guard(func(w http.ResponseWriter, r *http.Request) {
		value := body(r)
		encoded, _ := json.Marshal(value)
		f.note("session %s", encoded)
		f.mu.Lock()
		if model, ok := value["model"].(map[string]any); ok {
			f.sessionModel, _ = model["id"].(string)
		}
		if f.finished {
			// A retried run starts over in a new session.
			f.finished, f.outcome, f.prompts, f.history = false, "", 0, nil
			f.done = make(chan struct{})
		}
		f.mu.Unlock()
		jsonReply(w, http.StatusOK, map[string]any{"data": map[string]any{"id": "ses_fake"}})
	}))
	mux.HandleFunc("GET /api/session", guard(func(w http.ResponseWriter, r *http.Request) {
		// YOBO_FAKE_OPENCODE_SESSIONS pre-seeds the shared database for cleanup checks.
		sessions := []any{}
		if seeded := os.Getenv("YOBO_FAKE_OPENCODE_SESSIONS"); seeded != "" {
			_ = json.Unmarshal([]byte(seeded), &sessions)
		}
		jsonReply(w, http.StatusOK, map[string]any{"data": sessions})
	}))
	mux.HandleFunc("GET /api/session/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		outcome, vanished := f.outcome, f.vanished
		f.mu.Unlock()
		if vanished {
			notFound(w)
			return
		}
		tokens := object{"input": 600, "cache": object{"read": 300, "write": 100}, "output": 170, "reasoning": 80}
		jsonReply(w, http.StatusOK, object{"data": object{"id": "ses_fake", "outcome": outcome, "tokens": tokens}})
	}))
	mux.HandleFunc("DELETE /api/session/{id}", guard(func(w http.ResponseWriter, r *http.Request) {
		// A failed deletion leaves the session in place for a later attempt.
		if f.take(&f.deleteFailures) {
			f.note("delete-failed")
			unavailable(w)
			return
		}
		f.note("delete")
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /api/session/{id}/model", guard(func(w http.ResponseWriter, r *http.Request) {
		model := obj(body(r), "model")
		f.mu.Lock()
		f.sessionModel = str(model, "id")
		f.mu.Unlock()
		f.note("select %s %s/%s", r.PathValue("id"), str(model, "providerID"), str(model, "id"))
		jsonReply(w, http.StatusOK, map[string]any{"data": model})
	}))
	mux.HandleFunc("POST /api/session/{id}/prompt", guard(func(w http.ResponseWriter, r *http.Request) {
		if !f.knows(f.sessionModelID()) {
			jsonReply(w, http.StatusNotFound, map[string]any{"_tag": "ModelNotFoundError", "message": "Model not found"})
			return
		}
		value := body(r)
		prompt, _ := value["text"].(string)
		files, _ := value["files"].([]any)
		shapes := ""
		for _, file := range files {
			if item, ok := file.(map[string]any); ok {
				uri := str(item, "uri")
				if len(uri) > 22 {
					uri = uri[:22]
				}
				shapes += uri + " "
			}
		}
		// A prompt the server turns away outright is never accepted.
		switch {
		case strings.HasPrefix(prompt, "reject-413"):
			f.note("prompt %s refused", prompt)
			jsonReply(w, http.StatusRequestEntityTooLarge, map[string]any{"_tag": "PayloadTooLargeError", "message": "Request body too large"})
			return
		case strings.HasPrefix(prompt, "reject-502"):
			f.note("prompt %s refused", prompt)
			jsonReply(w, http.StatusBadGateway, map[string]any{"_tag": "ProviderRequestError", "message": "Bad gateway"})
			return
		}
		created := f.add("user", prompt, "", false, 0)
		f.mu.Lock()
		f.prompts++
		first := f.prompts == 1
		f.promptTime = created
		f.mu.Unlock()
		f.note("prompt %s files=%d %s", prompt, len(files), shapes)
		jsonReply(w, http.StatusOK, map[string]any{"data": map[string]any{"id": "msg", "type": "user", "delivery": value["delivery"], "time": map[string]any{"created": created}}})
		if first {
			go f.run(prompt)
		}
	}))
	mux.HandleFunc("POST /api/session/{id}/interrupt", guard(func(w http.ResponseWriter, r *http.Request) {
		f.note("interrupt")
		f.finish("interrupted")
		jsonReply(w, http.StatusOK, map[string]any{"interrupted": true})
	}))
	mux.HandleFunc("POST /api/experimental/session/{id}/wait", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		done, vanished := f.done, f.vanished
		f.mu.Unlock()
		if vanished {
			notFound(w)
			return
		}
		select {
		case <-done:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("GET /api/session/{id}/inbox", guard(func(w http.ResponseWriter, r *http.Request) {
		jsonReply(w, http.StatusOK, map[string]any{"data": []any{}})
	}))
	mux.HandleFunc("GET /api/session/{id}/message", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		history := append([]map[string]any(nil), f.history...)
		if order := r.URL.Query().Get("order"); order != "" {
			// As documented: the order names the first page, later pages follow the cursor.
			f.descending = order == "desc"
		}
		descending, size := f.descending, f.pageSize
		f.mu.Unlock()
		if kind := r.URL.Query().Get("type"); kind != "" {
			kept := []map[string]any{}
			for _, message := range history {
				if message["type"] == kind {
					kept = append(kept, message)
				}
			}
			history = kept
		}
		// The server lists messages by when they were created.
		sort.SliceStable(history, func(i, j int) bool {
			created := func(message map[string]any) float64 {
				time, _ := message["time"].(map[string]any)
				value, _ := time["created"].(float64)
				return value
			}
			return created(history[i]) < created(history[j])
		})
		if descending {
			for i, j := 0, len(history)-1; i < j; i, j = i+1, j-1 {
				history[i], history[j] = history[j], history[i]
			}
		}
		start, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
		if start > len(history) {
			start = len(history)
		}
		end, next := len(history), any(nil)
		if size > 0 && start+size < len(history) {
			end, next = start+size, strconv.Itoa(start+size)
		}
		page := []any{}
		for _, message := range history[start:end] {
			page = append(page, message)
		}
		jsonReply(w, http.StatusOK, map[string]any{"data": page, "cursor": map[string]any{"next": next}})
	}))
	mux.HandleFunc("GET /api/session/{id}/permission", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		pending := f.pending
		f.mu.Unlock()
		jsonReply(w, http.StatusOK, map[string]any{"data": pending})
	}))
	mux.HandleFunc("POST /api/session/{id}/permission/{request}/reply", guard(func(w http.ResponseWriter, r *http.Request) {
		decision, _ := body(r)["decision"].(string)
		// A reply that does not arrive leaves the request pending.
		if f.take(&f.replyFailures) {
			f.note("permission-reply-lost %s", decision)
			unavailable(w)
			return
		}
		f.note("permission-reply %s", decision)
		f.mu.Lock()
		f.pending = nil
		f.mu.Unlock()
		if decision == "once" {
			f.reply("approved")
		} else {
			f.reply("rejected")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("PUT /api/experimental/session/{id}/instructions/entries/{key}", guard(func(w http.ResponseWriter, r *http.Request) {
		f.note("instructions %s", r.PathValue("key"))
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("PUT /api/experimental/mcp/{server}", guard(func(w http.ResponseWriter, r *http.Request) {
		value := body(r)
		config, _ := value["config"].(map[string]any)
		encoded, _ := json.Marshal(config)
		headers, _ := config["headers"].(map[string]any)
		f.mu.Lock()
		f.bridge, _ = config["url"].(string)
		f.auth, _ = headers["Authorization"].(string)
		f.mu.Unlock()
		f.note("mcp %s", encoded)
		w.WriteHeader(http.StatusNoContent)
	}))
	// Like the real server, models are unknown until the catalog has loaded and
	// providers settle. YOBO_FAKE_OPENCODE_CATALOG_DELAY_MS holds the catalog
	// back; YOBO_FAKE_OPENCODE_CATALOG_LATE_MS keeps m1 out of it for a while.
	// m1's id differs from its upstream modelID, as a selectable alias does.
	delay := envInt("YOBO_FAKE_OPENCODE_CATALOG_DELAY_MS")
	mux.HandleFunc("GET /api/model", guard(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}
		f.mu.Lock()
		f.modelsReady = true
		f.mu.Unlock()
		models := []any{
			map[string]any{"id": "m1", "modelID": "m1-upstream", "providerID": "p", "name": "Model One", "enabled": true},
			map[string]any{"id": "m2", "modelID": "m2", "providerID": "p", "name": "Model Two", "enabled": false},
		}
		if !f.knows("m1") {
			models = models[1:]
		}
		jsonReply(w, http.StatusOK, map[string]any{"location": map[string]any{"directory": "/tmp"}, "data": models})
	}))
	mux.HandleFunc("GET /api/model/default", guard(func(w http.ResponseWriter, r *http.Request) {
		if !f.knows("m1") {
			jsonReply(w, http.StatusNotFound, map[string]any{"_tag": "ModelNotFoundError", "message": "Model not found"})
			return
		}
		f.note("model-default %s", r.URL.RawQuery)
		jsonReply(w, http.StatusOK, map[string]any{"location": map[string]any{"directory": "/tmp"}, "data": map[string]any{"id": "m1", "modelID": "m1-upstream", "providerID": "p"}})
	}))
	mux.HandleFunc("POST /api/experimental/generate/text", guard(func(w http.ResponseWriter, r *http.Request) {
		value := body(r)
		id := ""
		if ref, ok := value["model"].(map[string]any); ok {
			id, _ = ref["id"].(string)
		}
		if !f.knows(id) {
			jsonReply(w, http.StatusNotFound, map[string]any{"_tag": "ModelNotFoundError", "message": "Model not found"})
			return
		}
		if f.take(&f.observeCold) {
			jsonReply(w, http.StatusNotFound, map[string]any{"_tag": "ModelNotFoundError", "message": "Model not found"})
			return
		}
		encoded, _ := json.Marshal(value)
		f.note("observe %s", encoded)
		jsonReply(w, http.StatusOK, map[string]any{"data": map[string]any{"text": "observed"}})
	}))
	fmt.Printf("server listening on http://%s\n", listener.Addr())
	_ = http.Serve(listener, mux)
}

package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func fixture() *ledger { return newLedger(time.Now().UTC(), "1.2.3", "default_new") }

type captureTransport func(*http.Request) (*http.Response, error)

func (capture captureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return capture(req)
}

func TestCancelDuringSend(test *testing.T) {
	test.Setenv("CI", "")
	test.Setenv("DO_NOT_TRACK", "")
	test.Setenv("YOBO_TELEMETRY_DISABLED", "")
	original, version := client, officialVersion
	defer func() { client, officialVersion = original, version }()
	officialVersion = "1.2.3"
	started, stopped := make(chan struct{}), make(chan struct{})
	client = &http.Client{Transport: captureTransport(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		close(stopped)
		return nil, req.Context().Err()
	})}
	gate := control{dir: test.TempDir()}
	defer gate.stop()
	if err := os.WriteFile(filepath.Join(gate.dir, "choice"), []byte("on"), 0600); err != nil {
		test.Fatal(err)
	}
	owner := uuid.NewString()
	call := func(op string) {
		data, _ := json.Marshal(command{Op: op, Owner: owner, Version: officialVersion})
		res := httptest.NewRecorder()
		gate.serve(res, httptest.NewRequest("POST", "/", bytes.NewReader(data)))
		if res.Code != 200 {
			test.Fatal(op, res.Code)
		}
	}
	call("renew")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		test.Fatal("missing request")
	}
	owner = uuid.NewString()
	call("suspend")
	select {
	case <-stopped:
	case <-time.After(time.Second):
		test.Fatal("sender survived DNT")
	}
	if Enabled() {
		test.Fatal("stale desktop still active")
	}
	call("off")
	if _, err := os.Stat(filepath.Join(gate.dir, "telemetry.sqlite")); !os.IsNotExist(err) {
		test.Fatal("database retained")
	}
}

func TestRetryAfterAndReset(test *testing.T) {
	book := fixture()
	out := book.prepare()
	next := book.now.Add(90 * time.Minute)
	book.ack(out, receipt{status: 429, after: next})
	book.now = next.Add(-time.Millisecond)
	if len(book.prepare().keys) > 0 {
		test.Fatal("ignored retry-after")
	}
	book.now = next
	retry := book.prepare()
	if retry.id != out.id || retry.attempt != 2 || retry.Created != out.Created || len(retry.Events) != 1 || retry.Events[0].UUID != out.Events[0].UUID {
		test.Fatal("retry changed identity")
	}
	book.ack(retry, receipt{status: 503, after: book.now.Add(dayLength)})
	if len(book.Queue) > 0 || book.Expired != 1 {
		test.Fatal("rescheduled after expiry")
	}
	attempt := Attempt{turns: map[string]Usage{}}
	first, second := int64(8), int64(4)
	attempt.Usage("turn", Usage{Total: &first})
	attempt.Usage("turn", Usage{Total: &second})
	if !attempt.invalid {
		test.Fatal("accepted counter reset")
	}
}

func TestLinkedSamplesAndPrivacy(test *testing.T) {
	book := fixture()
	book.draw = func(int) int { return 0 }
	active := &lease{input: make(chan observation, 256)}
	active.until.Store(time.Now().Add(time.Minute).UnixMilli())
	current.Store(active)
	defer current.Store(nil)
	const private = "private-user-content"
	Commit([]Fact{{Domain: "accepted", Origin: "desktop", Run: private, Engine: "codex", Chat: private, Bot: private}})
	attempt := Begin(private, "codex", "router", private, private, private, private, 2)
	attempt.Sent(true)
	attempt.Visible()
	Commit([]Fact{{Domain: "tool", Run: private, Dim: Tool(private), Key: "started"}})
	total := int64(712)
	attempt.Usage(private, Usage{Total: &total})
	attempt.End(context.DeadlineExceeded, false)
	Commit([]Fact{{Domain: "run", Run: private, Dim: "codex_router", Key: "failed"}})
	for len(active.input) > 0 {
		item := <-active.input
		book.now = item.at
		item.apply(book)
	}
	samples := map[string]fields{}
	for _, item := range book.Queue {
		if strings.HasSuffix(item.Event.Name, "_sample") {
			samples[item.Event.Name] = item.Event.Props
			broken := item.Event
			broken.Props = maps.Clone(broken.Props)
			delete(broken.Props, "engine")
			if broken.Name != "yobo_fault_sample" && valid(broken) {
				test.Fatal("incomplete sample accepted")
			}
		}
	}
	generation := samples["yobo_generation_sample"]
	if book.Rejected != 0 || len(samples) != 3 || generation["usage_state"] != "partial" || number(generation["called_tools_bucket"]) != 1 ||
		generation["total_tokens"] != total || samples["yobo_fault_sample"]["failure"] != "timeout" || samples["yobo_request_sample"]["result"] != "failed" {
		test.Fatal("linked samples or coverage missing", len(samples), book.Rejected)
	}
	raw, err := json.Marshal(book)
	if err != nil || bytes.Contains(raw, []byte(private)) {
		test.Fatal("private value in persisted ledger")
	}
}

func TestTimeoutAndRecovery(test *testing.T) {
	book := fixture()
	book.draw = func(int) int { return 0 }
	book.business(Fact{Domain: "accepted", Run: "root", Origin: "desktop"})
	for _, id := range []string{"first", "second"} {
		book.business(Fact{Domain: "child", Parent: "root", Work: id, Run: "run-" + id, Bot: id})
	}
	book.business(Fact{Domain: "delivery", Work: "first", Key: "posted_result"})
	book.now = book.now.Add(dayLength)
	book.expireLinks()
	for _, item := range book.Queue {
		if item.Event.Name == "yobo_request_sample" && item.Event.Props["result"] != "open_at_24h" {
			test.Fatal("premature close")
		}
	}
	book.business(Fact{Domain: "delivery", Work: "second", Key: "failed"})
	book.business(Fact{Domain: "follow", Run: "retry", Parent: "second", Key: "retried"})
	book.business(Fact{Domain: "delivery", Work: "second", Key: "posted_result"})
	row := book.Rows[book.day()+"/request/desktop"].Props
	if number(row["still_waiting"]) != 1 || number(row["partial"]) != 1 || number(row["recovered_after_retry"]) != 1 {
		test.Fatal(row)
	}
}

func TestUnsafeQueueAndBackpressure(test *testing.T) {
	book := fixture()
	out := book.prepare()
	item := book.Queue[out.keys[0]]
	item.Created = "private-value"
	book.Queue[out.keys[0]] = item
	if len(book.clean()) != 0 || book.Rejected != 1 {
		test.Fatal("corrupt batch")
	}
	active := &lease{input: make(chan observation, 1)}
	active.until.Store(time.Now().Add(time.Minute).UnixMilli())
	current.Store(active)
	defer current.Store(nil)
	before := dropped.Load()
	Count("setup", "", "agent_selected")
	Count("setup", "", "agent_selected")
	if dropped.Load() != before+1 {
		test.Fatal("queue did not bound producers")
	}
	active.until.Store(0)
	Count("setup", "", "agent_selected")
	if dropped.Load() != before+1 {
		test.Fatal("expired lease accepted input")
	}
}

func TestQuotaAndConfigChange(test *testing.T) {
	path := filepath.Join(test.TempDir(), "telemetry.sqlite")
	db, book, err := open(path, time.Now().UTC(), "1.0.0", "default_new")
	if err != nil {
		test.Fatal(err)
	}
	book.ack(book.prepare(), receipt{status: 403})
	if book.save(db) != nil || db.Close() != nil {
		test.Fatal("persist")
	}
	db, book, err = open(path, time.Now().UTC(), "1.0.1", "default_upgrade")
	if err != nil {
		test.Fatal(err)
	}
	defer db.Close()
	book.add("activity", "", "opened", 1)
	out := book.prepare()
	if len(out.keys) != 1 {
		test.Fatal("new config blocked")
	}
	book.ack(out, receipt{status: 402})
	book.add("activity", "", "requests", 1)
	if len(book.Queue) != 0 || book.Pause.Day() != 1 || !book.Pause.After(book.now) {
		test.Fatal("quota pause")
	}
}
func TestDailyContract(test *testing.T) {
	book := fixture()
	if len(counters)+len(singles)+1 != 41 {
		test.Fatal("unexpected event count")
	}
	for domain, list := range counters {
		var values []string
		for _, dim := range strings.Fields(dimensions[domain]) {
			values = append(values, strings.Fields(choices[dim])[0])
		}
		dim := strings.Join(values, " ")
		for _, key := range strings.Fields(list) {
			book.add(domain, dim, key, 1)
			if book.Rejected != 0 {
				test.Fatalf("rejected %s %s", domain, key)
			}
		}
	}
	book.add("outcome", "run codex_router", "completed", 1)
	if len(book.Rows) != 36 {
		test.Fatal(len(book.Rows))
	}
	for _, row := range book.Rows {
		row.Props = maps.Clone(row.Props)
		row.Props["prompt"] = "sentinel"
		if valid(row) {
			test.Fatal(row.Name)
		}
	}
	book.add("model", "codex private_model", "selected", 1)
	book.add("surface", "https://sentinel", "views", 1)
	if book.Rejected != 2 {
		test.Fatal(book.Rejected)
	}
	raw, _ := json.Marshal(book)
	if bytes.Contains(raw, []byte("sentinel")) || bytes.Contains(raw, []byte("private_model")) {
		test.Fatal("private data persisted")
	}
}

func syntheticBatch(test *testing.T) batch {
	test.Helper()
	book := newLedger(time.Now().UTC(), "0.0.0", "explicit")
	book.draw = func(int) int { return 0 }
	active := &lease{input: make(chan observation, 256)}
	active.until.Store(time.Now().Add(time.Minute).UnixMilli())
	current.Store(active)
	defer current.Store(nil)
	book.ui(command{Kind: "launch", Value: "reopen", Locale: "zh", Host: "child"})
	Commit([]Fact{{Domain: "accepted", Origin: "desktop", Run: "synthetic", Engine: "codex", Chat: "synthetic", Bot: "synthetic"}})
	attempt := Begin("synthetic", "codex", "router", "gpt-5", "low", "default", "ask", 1)
	attempt.Sent(false)
	attempt.Visible()
	input, read, write, output, reasoning := int64(60), int64(30), int64(10), int64(25), int64(8)
	attempt.Usage("synthetic", Usage{&input, &read, &write, &output, &reasoning, nil})
	attempt.End(context.DeadlineExceeded, false)
	Commit([]Fact{{Domain: "run", Run: "synthetic", Dim: "codex_router", Key: "failed"}})
	for len(active.input) > 0 {
		item := <-active.input
		book.now = item.at
		item.apply(book)
	}
	collected := map[string]bool{}
	for _, item := range book.Queue {
		collected[item.Event.Name] = true
	}
	for domain, list := range counters {
		if collected["yobo_"+domain+"_day"] {
			continue
		}
		var values []string
		for _, dim := range strings.Fields(dimensions[domain]) {
			values = append(values, strings.Fields(choices[dim])[0])
		}
		book.add(domain, strings.Join(values, " "), strings.Fields(list)[0], 1)
	}
	clear(collected)
	for key, item := range book.Queue {
		if collected[item.Event.Name] {
			delete(book.Queue, key)
			continue
		}
		collected[item.Event.Name] = true
		item.Due = book.now
		book.Queue[key] = item
	}
	out := book.prepare()
	if len(out.Events) != 41 || book.Rejected != 0 {
		test.Fatalf("got %d event types and %d rejections", len(out.Events), book.Rejected)
	}
	return out
}

func TestFullCaptureSchema(test *testing.T) {
	out := syntheticBatch(test)
	raw, err := json.Marshal(out)
	if err != nil || len(raw) > 65536 || bytes.Contains(raw, []byte("synthetic")) {
		test.Fatal("invalid capture batch")
	}
	var decoded batch
	if json.Unmarshal(raw, &decoded) != nil || len(decoded.Events) != 41 {
		test.Fatal("incomplete capture batch")
	}
	seen := map[string]bool{}
	for _, item := range decoded.Events {
		if !valid(item) || seen[item.UUID] || seen[item.Name] || item.ID != decoded.Events[0].ID {
			test.Fatal("invalid or repeated event", item.Name)
		}
		seen[item.UUID], seen[item.Name] = true, true
	}
}

func TestBusinessAttribution(test *testing.T) {
	book := fixture()
	for _, origin := range []string{"paired", "dingtalk", "desktop"} {
		fact := Fact{Domain: "accepted", Run: "private-" + origin, Origin: origin, Engine: "codex", Length: 45}
		book.business(fact)
		book.business(fact)
		if origin != "desktop" {
			book.business(Fact{Domain: "reply", Run: fact.Run})
			if book.Rows["activation"].Props["submitted"] != false {
				test.Fatal("remote activation")
			}
		}
	}
	book.business(Fact{Domain: "child", Parent: "private-desktop", Run: "worker", Work: "workid", Bot: "other"})
	book.business(Fact{Domain: "reply", Run: "private-desktop"})
	book.business(Fact{Domain: "settlement", Work: "workid", Key: "completed"})
	if book.Rows["activation"].Props["first_result"] != "none" {
		test.Fatal("premature result")
	}
	book.business(Fact{Domain: "delivery", Work: "workid", Key: "posted_result"})
	row := book.Rows[book.day()+"/activity/"].Props
	if number(row["requests"]) != 1 || number(row["posted_results"]) != 1 || number(row["direct_replies"]) != 0 || book.Rows["activation"].Props["first_result"] != "work" {
		test.Fatal(row)
	}
	raw, _ := json.Marshal(book.Queue)
	if bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("workid")) {
		test.Fatal("leaked local ID")
	}
}
func TestRetryRestartAndExpiry(test *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(test.TempDir(), "telemetry.sqlite")
	db, book, err := open(path, now, "1.0.0", "default_new")
	if err != nil {
		test.Fatal(err)
	}
	sent := book.prepare()
	book.ack(sent, receipt{status: 429, after: now.Add(2 * time.Hour)})
	if err = book.save(db); err != nil {
		test.Fatal(err)
	}
	db.Close()
	db, book, err = open(path, now.Add(time.Hour), "1.0.1", "explicit")
	if err != nil {
		test.Fatal(err)
	}
	defer db.Close()
	if len(book.prepare().keys) != 0 {
		test.Fatal("ignored retry-after")
	}
	book.now = now.Add(24*time.Hour - time.Second)
	retry := book.prepare()
	if retry.id != sent.id || retry.Created != sent.Created || retry.attempt != 2 || retry.Events[0].UUID != sent.Events[0].UUID {
		test.Fatal("retry identity changed")
	}
	book.now = now.Add(24 * time.Hour)
	if len(book.clean()) != 0 || book.Expired != 1 {
		test.Fatal("expired revision survived")
	}
	book.activate("submitted", "")
	if len(book.Queue) != 0 {
		test.Fatal("activation window extended")
	}
}
func TestCapturePartialAndStale(test *testing.T) {
	book := fixture()
	book.add("activity", "", "opened", 1)
	book.first("request_accepted", "desktop")
	book.first("agent_ready", "desktop")
	out := book.prepare()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		if req.Header.Get("PostHog-Request-Id") != out.id || req.Header.Get("PostHog-Attempt") != "1" || req.Header.Get("Authorization") != "Bearer fake" || req.Header.Get("Cookie") != "" {
			test.Error("headers")
		}
		var body batch
		if json.NewDecoder(req.Body).Decode(&body) != nil || len(body.Events) != 4 {
			test.Error("batch")
			return
		}
		results := map[string]any{}
		for index, status := range []string{"ok", "warning", "drop", "retry"} {
			results[body.Events[index].UUID] = fields{"result": status}
		}
		json.NewEncoder(writer).Encode(fields{"results": results})
	}))
	defer server.Close()
	answer := send(context.Background(), server.URL, "fake", "1.2.3", out)
	book.ack(out, answer)
	if len(book.Queue) != 1 || book.Retries != 1 || book.Rejected != 1 {
		test.Fatal(len(book.Queue), book.Retries, book.Rejected)
	}
	book = fixture()
	out = book.prepare()
	book.activate("submitted", "")
	book.ack(out, answer)
	if number(book.Queue["activation"].Event.Props["revision"]) != 2 {
		test.Fatal("old ack removed new revision")
	}
}
func TestProtocolAndQueueLimits(test *testing.T) {
	book := fixture()
	out := book.prepare()
	book.ack(out, receipt{status: 200})
	if book.Rejected != 1 || len(book.Queue) > 0 {
		test.Fatal("empty success accepted")
	}
	for range 70 {
		book.put("", "launch", fields{"launch_kind": "new", "host": "child", "locale": "en", "result": "ready"}, true)
	}
	out = book.prepare()
	raw, _ := json.Marshal(out)
	if len(out.keys) != 50 || len(raw) > 65536 {
		test.Fatal("batch caps")
	}
	book.ack(out, receipt{status: 413})
	if len(book.prepare().keys) != 25 {
		test.Fatal("413 not split")
	}
	for range 100 {
		book.sample("request", 100, 20)
	}
	if book.Marks["day/"+book.day()+"/request"] != 20 {
		test.Fatal("sample budget")
	}
}
func TestLocalClassificationAndSampling(test *testing.T) {
	if ConnectorCategory("github") != "development" || ConnectorCategory("gmail") != "mail" || ConnectorCategory("private") != "other" ||
		Tool("app_private") != "connector" || Tool("routine_save_event") != "routine" || Tool("schedule_follow_up") != "reminder" ||
		Action("read.private.item") != "read" || Action("call.private.item") != "write" || Action("mail_send_message") != "send" ||
		ModelFamily("deepseek-flash") != "deepseek" || ModelFamily("private/deepseek-flash") != "other" {
		test.Fatal("unexpected public category")
	}
	book := fixture()
	for _, rule := range []struct {
		kind       string
		pct, limit int
	}{{"request", 5, 20}, {"generation", 1, 30}, {"fault", 100, 5}} {
		book.draw = func(int) int { return rule.pct }
		if book.sample(rule.kind, rule.pct, rule.limit) {
			test.Fatal("accepted draw outside sample", rule.kind)
		}
		book.draw = func(int) int { return rule.pct - 1 }
		for range rule.limit {
			if !book.sample(rule.kind, rule.pct, rule.limit) {
				test.Fatal("rejected eligible sample", rule.kind)
			}
		}
		if book.sample(rule.kind, rule.pct, rule.limit) {
			test.Fatal("exceeded daily limit", rule.kind)
		}
		book.now = book.now.Add(dayLength)
		if !book.sample(rule.kind, rule.pct, rule.limit) {
			test.Fatal("daily limit did not reset", rule.kind)
		}
	}
}

func TestUsageCoverage(test *testing.T) {
	input, read, write, output, reasoning := int64(600), int64(300), int64(100), int64(250), int64(80)
	attempt := Attempt{turns: map[string]Usage{}}
	for range 2 {
		attempt.Usage("turn", Usage{&input, &read, &write, &output, &reasoning, nil})
	}
	values, state := usageTotals(attempt.turns)
	if state != "complete" || number(values["total_tokens"]) != 1250 {
		test.Fatal(values, state)
	}
	attempt.Usage("turn2", Usage{Total: &output})
	values, state = usageTotals(attempt.turns)
	if state != "partial" || len(values) != 1 || number(values["total_tokens"]) != 1500 {
		test.Fatal(values, state)
	}
	tooLarge := int64(1251)
	for _, usage := range []Usage{
		{&input, &read, &write, &output, &reasoning, &tooLarge},
		{Input: &input, Total: &read},
		{Read: &read, Reasoning: &reasoning, Total: &read},
		{Output: &output, Reasoning: &read},
	} {
		if _, state = usageTotals(map[string]Usage{"bad": usage}); state != "invalid" {
			test.Fatal("inconsistent usage accepted", state)
		}
	}
	input = -1
	if _, state = usageTotals(attempt.turns); state != "invalid" {
		test.Fatal(state)
	}
	if _, state = usageTotals(nil); state != "unavailable" {
		test.Fatal(state)
	}
}
func TestControlIsolation(test *testing.T) {
	for _, key := range []string{"DO_NOT_TRACK", "YOBO_TELEMETRY_DISABLED", "CI"} {
		test.Setenv(key, "")
	}
	dir := test.TempDir()
	original := http.NotFoundHandler()
	connection := map[string]any{}
	Attach(original, dir, "secret", connection, nil)
	if connection["statistics"] != nil {
		test.Fatal("source build enabled")
	}
	officialVersion = "1.0.0"
	defer func() { officialVersion = "" }()
	gate := control{dir: dir}
	defer gate.stop()
	owner := uuid.NewString()
	call := func(op string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"op":%q,"version":"1.0.0","owner":%q}`, op, owner)))
		gate.serve(recorder, req)
		return recorder
	}
	if call("renew").Code != 403 {
		test.Fatal("missing choice")
	}
	if err := os.WriteFile(filepath.Join(dir, "choice"), []byte("on"), 0600); err != nil {
		test.Fatal(err)
	}
	test.Setenv("DO_NOT_TRACK", "true")
	if call("renew").Code != 403 {
		test.Fatal("DNT")
	}
	test.Setenv("DO_NOT_TRACK", "")
	if call("renew").Code != 200 || !Enabled() {
		test.Fatal("not active")
	}
	prior := current.Load()
	var first, second struct {
		ID string `json:"distinct_id"`
	}
	json.Unmarshal(call("preview").Body.Bytes(), &first)
	if !validID(first.ID, 4) {
		test.Fatal("no ID")
	}
	if call("off").Code != 200 || Enabled() {
		test.Fatal("revocation")
	}
	if _, err := os.Stat(filepath.Join(dir, "telemetry.sqlite")); !os.IsNotExist(err) {
		test.Fatal("queue not removed")
	}
	call("renew")
	json.Unmarshal(call("preview").Body.Bytes(), &second)
	if first.ID == second.ID || prior.live() {
		test.Fatal("lease identity reused")
	}
	current.Load().until.Store(0)
	if Enabled() {
		test.Fatal("expired lease")
	}
}

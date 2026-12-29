package execution

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"yobo/server/internal/engine"
)

func onboardingApp(t *testing.T) *Service {
	t.Helper()
	dir := t.TempDir()
	s, err := OpenStore(dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	runtimes := engine.NewRuntimes(dir)
	t.Cleanup(runtimes.Close)
	host, err := engine.New(t.Context(), dir, runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	return &Service{store: s, dataDir: dir, engines: host}
}

func onboardingPost(a *Service, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://localhost:1234"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
	return w
}

func TestBotCreationQueuesRealIntroduction(t *testing.T) {
	a := onboardingApp(t)
	w := onboardingPost(a, "/v1/bots", `{"name":"Code Partner","role":"Go code review","engine":"codex","instructions":"Learn about the repository and review priorities"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	var b Bot
	json.Unmarshal(w.Body.Bytes(), &b)
	st, _ := a.store.Snapshot()
	if len(st.Conversations) != len(st.Bots) || len(st.Runs) != 1 || len(st.Messages) != 0 {
		t.Fatal("creation must queue inference, without fabricating assistant messages")
	}
	r := st.Runs[0]
	if r.BotID != b.ID || r.Status != "queued" || r.Phase != "introduction" || !strings.Contains(r.Goal, b.Role) || !strings.Contains(r.Goal, b.Name) || r.Instructions != b.Instructions {
		t.Fatalf("wrong initial inference: %+v", r)
	}
	for i := 0; i < 2; i++ {
		w = onboardingPost(a, "/v1/bots/"+b.ID+"/introduction", "{}")
		if w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 || len(st.Conversations) != len(st.Bots) {
		t.Fatal("reopening duplicated the introduction")
	}
	if err := a.status(r.ID, "failed", "router", "", nil); err != nil {
		t.Fatal(err)
	}
	b.Model = "test-model"
	updated, _ := json.Marshal(b)
	onboardingPost(a, "/v1/bots", string(updated))
	onboardingPost(a, "/v1/bots/"+b.ID+"/introduction", "{}")
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 || st.Runs[0].Status != "queued" || st.Runs[0].Model != b.Model {
		t.Fatal("failed introduction cannot be retried")
	}
	onboardingPost(a, "/v1/bots", string(updated))
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 {
		t.Fatal("editing a Bot reintroduced it")
	}
}

func TestDynamicQuestionsAnswersAndReplay(t *testing.T) {
	a := onboardingApp(t)
	r := seedRun(t, a)
	question := json.RawMessage(`{"message":"I am your code review partner. Tell me about your project.","question":"What should I review first?","options":["API compatibility","Concurrency","Test quality"],"multiSelect":false}`)
	if _, err := a.askUser(r, question); err != nil {
		t.Fatal(err)
	}
	if _, err := a.askUser(r, question); err == nil {
		t.Fatal("more than one pending question accepted")
	}
	st, _ := a.store.Snapshot()
	m := st.Messages[0]
	if m.Question == nil || m.Question.Options[1] != "Concurrency" {
		t.Fatal("model-supplied options were not persisted")
	}
	body := `{"requestId":"answer-one","text":"Concurrency","questionId":"` + m.ID + `"}`
	first := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", body)
	replay := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", body)
	if first.Code != 200 || replay.Code != 200 || first.Body.String() != replay.Body.String() {
		t.Fatal("answer replay did not return the same run", first.Body, replay.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Messages[0].Question.Answer != "Concurrency" || len(st.Messages) != 2 || len(st.Runs) != 2 {
		t.Fatal("answer and follow-up inference were not stored atomically")
	}
	stale := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", strings.Replace(body, "answer-one", "answer-again", 1))
	if stale.Code != 400 {
		t.Fatal("stale card allowed a second answer")
	}
	question = json.RawMessage(`{"question":"Which concurrency issues should I focus on?","options":["Data races","Cancellation and timeouts"],"multiSelect":true}`)
	if _, err := a.askUser(r, question); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	questionID := st.Messages[len(st.Messages)-1].ID
	freeText := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", `{"requestId":"free-answer","questionId":"`+questionID+`","text":"Start with connection pool exhaustion."}`)
	if freeText.Code != 200 {
		t.Fatal(freeText.Body)
	}
	st, _ = a.store.Snapshot()
	if !st.Messages[2].Question.MultiSelect || st.Messages[2].Question.Answer != "Start with connection pool exhaustion." {
		t.Fatal("free text did not resolve the current question")
	}
	other := seedRun(t, a)
	if _, err := a.askUser(other, question); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	foreign := st.Messages[len(st.Messages)-1]
	wrong := onboardingPost(a, "/v1/conversations/"+r.ConversationID+"/messages", `{"requestId":"foreign","text":"Data races","questionId":"`+foreign.ID+`"}`)
	if wrong.Code != 400 {
		t.Fatal("question from another conversation accepted")
	}
	st, _ = a.store.Snapshot()
	if st.Messages[len(st.Messages)-1].Question.Answer != "" {
		t.Fatal("rejected answer mutated another conversation")
	}
}

func TestQuestionValidationAndRestart(t *testing.T) {
	a := onboardingApp(t)
	r := seedRun(t, a)
	for _, raw := range []string{
		`{"question":"","options":["A","B"]}`,
		`{"question":"Question","options":[" A ","A"]}`,
		`{"question":"Question","options":["A"]}`,
		`{"question":"Question","options":["A",""]}`,
	} {
		if _, err := a.askUser(r, json.RawMessage(raw)); err == nil {
			t.Fatal("invalid question accepted", raw)
		}
	}
	valid := json.RawMessage(`{"question":"What should I handle first?","options":["A","B"]}`)
	if _, err := a.askUser(r, valid); err != nil {
		t.Fatal(err)
	}
	if err := a.status(r.ID, "cancelled", "stopped", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.askUser(r, valid); err == nil {
		t.Fatal("stopped inference created a question")
	}
	var body string
	if err := testSQLite(t, a.dataDir).QueryRow(`SELECT json_set(body,'$.messages',json((SELECT json_group_array(json(body)) FROM (SELECT body FROM history_rows WHERE kind='message' ORDER BY ordinal)))) FROM state WHERE id=1`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var saved State
	if err := json.Unmarshal([]byte(body), &saved); err != nil || saved.Messages[0].Question.Text != "What should I handle first?" {
		t.Fatal("question missing from durable state", err)
	}
	a.store.Close()
	reopened, err := OpenStore(a.dataDir, saved.Settings.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	restored, _ := reopened.Snapshot()
	if len(restored.Messages) != 1 || restored.Messages[0].Question.Text != saved.Messages[0].Question.Text {
		t.Fatal("question changed after service restart")
	}
}

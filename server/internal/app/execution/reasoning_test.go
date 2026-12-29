package execution

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReasoningCatalogAndBotPersistence(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	options, err := a.Models(codexTestContext(t), "codex")
	if err != nil || len(options) == 0 || !options[0].IsDefault || options[0].DefaultReasoningEffort != "low" || len(options[0].ReasoningEfforts) != 2 || options[0].ReasoningEfforts[1].Effort != "high" {
		t.Fatalf("lost native reasoning capabilities: %+v, %v", options, err)
	}
	st, _ := a.store.Snapshot()
	b := st.Bots[0]
	put := func(engine, model string, effort *string) *httptest.ResponseRecorder {
		body := object{"expectedEngine": "codex", "engine": engine, "model": model}
		if effort != nil {
			body["reasoningEffort"] = *effort
		}
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest("PUT", "http://localhost:1234/v1/bots/"+b.ID+"/model", strings.NewReader(string(raw)))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		return w
	}
	high, low, empty, invalid := "high", "low", "", "invented-effort"
	for _, model := range []string{"", "test-model"} {
		if w := put("codex", model, &high); w.Code != 200 {
			t.Fatal(w.Body)
		}
	}
	for _, input := range []struct {
		engine, model string
		effort        *string
	}{
		{"codex", "test-model", &invalid}, {"codex", "no-reasoning", &high}, {"deepseek", "anything", &high},
	} {
		if w := put(input.engine, input.model, input.effort); w.Code != 400 {
			t.Fatal("unsupported effort accepted", w.Body)
		}
	}
	if w := put("codex", "test-model", nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ReasoningEffort != "high" {
		t.Fatal("omitted effort lost an unchanged selection")
	}
	w := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"effort-snapshot","text":"hello"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	captured := st.Runs[0]
	if captured.ReasoningEffort != "high" {
		t.Fatal("message did not snapshot effort")
	}
	if w := put("codex", "test-model", &low); w.Code != 200 {
		t.Fatal("could not change effort during work", w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ReasoningEffort != low || st.Run(captured.ID).ReasoningEffort != high {
		t.Fatal("effort did not change independently of the current Run")
	}
	if err := a.status(captured.ID, "completed", "router", "hello", nil); err != nil {
		t.Fatal(err)
	}
	if w := put("codex", "test-model", &empty); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ReasoningEffort != "" || st.Runs[0].ReasoningEffort != "high" {
		t.Fatal("reset rewrote the execution snapshot or was not persisted")
	}
	if w := put("codex", "test-model", &high); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := put("deepseek", "deepseek-v4-pro", nil); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ReasoningEffort != "" {
		t.Fatal("Agent switch retained incompatible effort")
	}
}

func TestIntroductionSnapshotsReasoningEffort(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	w := onboardingPost(a, "/v1/bots", `{"name":"Reasoner","engine":"codex","model":"test-model","reasoningEffort":"high"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ := a.store.Snapshot()
	if len(st.Runs) != 1 || st.Runs[0].ReasoningEffort != "high" {
		t.Fatal("introduction lost effort")
	}
	if err := a.status(st.Runs[0].ID, "failed", "introduction", "", nil); err != nil {
		t.Fatal(err)
	}
	var b Bot
	json.Unmarshal(w.Body.Bytes(), &b)
	b.ReasoningEffort = "low"
	body, _ := json.Marshal(b)
	if w := onboardingPost(a, "/v1/bots", string(body)); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := onboardingPost(a, "/v1/bots/"+b.ID+"/introduction", "{}"); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Runs[0].ReasoningEffort != "low" {
		t.Fatal("explicit introduction retry did not refresh effort")
	}
}

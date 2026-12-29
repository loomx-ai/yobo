package execution

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"yobo/server/internal/bots"
)

func TestBotModelSelectionIsLocalForEveryAgent(t *testing.T) {
	for _, tc := range []struct{ name, model, effort, tier string }{
		{"codex", "test-model", "low", "priority"},
		{"qoder", "model-one", "low", ""},
		{"deepseek", "deepseek-v4-pro", "", ""},
		{"antigravity", "gemini-4-hydrogen", "low", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := onboardingApp(t)
			st, _ := a.store.Snapshot()
			bot := st.Bots[0]
			body, _ := json.Marshal(object{
				"expectedEngine": bot.Engine, "engine": tc.name, "model": tc.model,
				"reasoningEffort": tc.effort, "serviceTier": tc.tier,
			})
			r := httptest.NewRequest("PUT", "http://localhost:1234/v1/bots/"+bot.ID+"/model", strings.NewReader(string(body)))
			r.Header.Set("Authorization", "Bearer test")
			w := httptest.NewRecorder()
			a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("saving with no detected runtime or model catalog: %d %s", w.Code, w.Body)
			}
			message := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"local-model-change","text":"hello"}`)
			if message.Code != 200 {
				t.Fatal(message.Body)
			}
			st, _ = a.store.Snapshot()
			run := st.Runs[0]
			if run.Engine != tc.name || run.Model != tc.model || run.ReasoningEffort != tc.effort || run.ServiceTier != tc.tier {
				t.Fatalf("next Run did not use the saved selection: %+v", run)
			}
		})
	}
}

func TestModelCatalogReleasesRecoveredMigratedBot(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	if err := a.store.Update("test.model.blocked", "", "", func(st *State) error {
		st.Bots[0].Engine, st.Bots[0].Model = "codex", "no-reasoning"
		st.Bots[0].ModelNeedsSelection = true
		st.Bots = append(st.Bots, bots.Bot{ID: "unavailable", Name: "Unavailable", Engine: "codex",
			Model: "missing-on-host", ModelNeedsSelection: true})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Models(codexTestContext(t), "codex"); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.ReadOnly()
	if w := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"recovered-model-message","text":"hello"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.ReadOnly()
	if st.Bots[0].ModelNeedsSelection || st.Bots[0].Model != "no-reasoning" || st.Runs[len(st.Runs)-1].Model != "no-reasoning" {
		t.Fatalf("recovered Bot did not send with its configured model: %+v", st.Bots[0])
	}
	if !st.Bot("unavailable").ModelNeedsSelection {
		t.Fatal("the model absent from the host catalog was unblocked")
	}
}

func TestAgentDefaultModelIsUsedByNewMessages(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	if err := a.store.Update("test.default", "", "", func(st *State) error {
		st.AgentDefaultModels = map[string]string{"codex": "no-reasoning"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	catalog, err := a.Models(codexTestContext(t), "codex")
	if err != nil {
		t.Fatal(err)
	}
	defaults := 0
	for _, option := range catalog {
		if option.IsDefault {
			defaults++
			if option.ID != "no-reasoning" {
				t.Fatalf("catalog used the wrong default: %+v", option)
			}
		}
	}
	if defaults != 1 {
		t.Fatalf("expected one default, got %d", defaults)
	}
	st, _ := a.store.Snapshot()
	if w := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"agent-default-message","text":"hello"}`); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if got := st.Runs[len(st.Runs)-1]; got.Engine != "codex" || got.Model != "no-reasoning" || st.Bot(got.BotID).Model != "" {
		t.Fatalf("the run did not inherit the Agent default: %+v", got)
	}
}

func TestSetBotModel(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	b := st.Bots[0]
	put := func(engine, model string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(object{"expectedEngine": b.Engine, "engine": engine, "model": model})
		r := httptest.NewRequest("PUT", "http://localhost:1234/v1/bots/"+b.ID+"/model", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		return w
	}
	if w := put(b.Engine, "  chosen-model  "); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	want := b
	want.Model = "chosen-model"
	if !reflect.DeepEqual(*st.Bot(b.ID), want) {
		t.Fatal("model update changed other Bot fields")
	}
	for _, invalid := range []string{"bad\nmodel", strings.Repeat("x", 201)} {
		if w := put(b.Engine, invalid); w.Code != 400 {
			t.Fatal("invalid model accepted", w.Body)
		}
	}
	if w := put("stale-engine", "other"); w.Code != 400 {
		t.Fatal("stale engine accepted")
	}
	message := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"chosen-model-message","text":"hello"}`)
	if message.Code != 200 {
		t.Fatal(message.Body)
	}
	st, _ = a.store.Snapshot()
	captured := st.Runs[0]
	if captured.Engine != b.Engine || captured.Model != "chosen-model" {
		t.Fatal("next message did not snapshot the chosen model")
	}
	if err := a.status(captured.ID, "completed", "router", "hello", nil); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"queued", "running", "waiting_dependency", "waiting_approval", "cancelling"} {
		t.Run(status, func(t *testing.T) {
			r := seedRun(t, a)
			a.store.Update("test", "", "", func(st *State) error {
				for i := range st.Runs {
					if st.Runs[i].ID == r.ID {
						st.Runs[i].Status = status
					}
				}
				return nil
			})
			before, _ := a.store.Snapshot()
			if w := put(b.Engine, "other"); w.Code != 200 {
				t.Fatal("model selection failed during work", w.Body)
			}
			after, _ := a.store.Snapshot()
			if after.Bot(b.ID).Model != "other" || !reflect.DeepEqual(before.Runs, after.Runs) {
				t.Fatal("selection must change the Bot and preserve all Run snapshots")
			}
			if w := put(b.Engine, "chosen-model"); w.Code != 200 {
				t.Fatal(w.Body)
			}
			if err := a.status(r.ID, "cancelled", "worker", "", nil); err != nil {
				t.Fatal(err)
			}
		})
	}
	if w := put(b.Engine, ""); w.Code != 200 {
		t.Fatal("cannot restore Agent default", w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).Model != "" {
		t.Fatal("Agent default was not persisted")
	}
	if st.Runs[0].Model != captured.Model {
		t.Fatal("model switch rewrote a previous execution snapshot")
	}
	if w := put("deepseek", "deepseek-v4-pro"); w.Code != 200 {
		t.Fatal("cannot switch Agent and model together", w.Body)
	}
	st, _ = a.store.Snapshot()
	want.Engine, want.Model = "deepseek", "deepseek-v4-pro"
	if !reflect.DeepEqual(*st.Bot(b.ID), want) {
		t.Fatal("Agent switch did not preserve other Bot fields")
	}
	if w := put("codex", "old-page-model"); w.Code != 400 {
		t.Fatal("stale Agent selection overwrote the current Agent", w.Body)
	}
	message = onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"switched-agent-message","text":"hello"}`)
	if message.Code != 200 {
		t.Fatal(message.Body)
	}
	st, _ = a.store.Snapshot()
	if got := st.Runs[len(st.Runs)-1]; got.Engine != want.Engine || got.Model != want.Model {
		t.Fatal("next message did not snapshot the selected Agent and model")
	}
	if st.Runs[0].Engine != captured.Engine || st.Runs[0].Model != captured.Model {
		t.Fatal("Agent switch rewrote an earlier execution")
	}
}

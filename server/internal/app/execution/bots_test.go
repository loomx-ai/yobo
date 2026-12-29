package execution

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"yobo/server/internal/bots"
)

func TestFullBotSaveProtectsActiveExecutionConfiguration(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	ctx := codexTestContext(t)
	st, _ := a.store.Snapshot()
	original := st.Bots[0]
	original.Model, original.ReasoningEffort = "test-model", "low"
	if _, err := a.BotCommands().SaveBot(ctx, original); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"queued", "running", "waiting_dependency", "waiting_approval", "cancelling"} {
		t.Run(status, func(t *testing.T) {
			r := seedRun(t, a)
			if err := a.store.Update("test", "", "", func(st *State) error {
				st.Run(r.ID).Status = status
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before, seq := a.store.Snapshot()
			for _, field := range []string{"engine", "model", "effort", "speed"} {
				candidate := original
				switch field {
				case "engine":
					candidate.Engine, candidate.Model, candidate.ReasoningEffort = "deepseek", "", ""
				case "model":
					candidate.Model, candidate.ReasoningEffort = "no-reasoning", ""
				case "effort":
					candidate.ReasoningEffort = "high"
				case "speed":
					candidate.ServiceTier = "priority"
				}
				if _, err := a.BotCommands().SaveBot(ctx, candidate); err == nil || !strings.Contains(err.Error(), "The Bot is busy.") {
					t.Fatalf("full save changed %s while %s: %v", field, status, err)
				}
			}
			after, afterSeq := a.store.Snapshot()
			if !reflect.DeepEqual(after, before) || afterSeq != seq {
				t.Fatal("rejected Bot change mutated state or emitted an event")
			}
			// Full-document profile edits remain compatible during a Run when
			// all execution choices are unchanged.
			original.Name = "Renamed " + status
			if _, err := a.BotCommands().SaveBot(ctx, original); err != nil {
				t.Fatalf("identity-only full save rejected: %v", err)
			}
			if err := a.status(r.ID, "cancelled", "worker", "", nil); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestBotIdentityPreservesLatestConfiguration(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	old := st.Bots[0]
	latest, err := a.BotCommands().SetBotModel(context.Background(), old.ID, bots.SetModelInput{
		ExpectedEngine: old.Engine, Engine: "deepseek", Model: "deepseek-v4-pro",
	})
	if err != nil {
		t.Fatal(err)
	}
	seedRun(t, a)
	before, _ := a.store.Snapshot()
	patch := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PATCH", "http://localhost:1234/v1/bots/"+old.ID+"/identity", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		return w
	}
	for _, body := range []string{`{"name":"  Renamed  "}`, `{"color":"blue"}`} {
		w := patch(body)
		if w.Code != 200 {
			t.Fatal(w.Body)
		}
		var saved Bot
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil || saved.ID != old.ID {
			t.Fatal("identity route did not return the saved Bot", err)
		}
	}
	latest.Name, latest.Color = "Renamed", "blue"
	got, _ := a.store.Snapshot()
	if !reflect.DeepEqual(*got.Bot(old.ID), latest) {
		t.Fatal("independent identity edits overwrote each other or the latest model")
	}
	if !reflect.DeepEqual(got.Runs, before.Runs) || !reflect.DeepEqual(got.Settings, before.Settings) {
		t.Fatal("identity edit changed execution snapshots or default settings")
	}
	for _, body := range []string{`{}`, `{"name":" "}`, `{"name":"New","engine":"codex"}`} {
		if w := patch(body); w.Code != 400 {
			t.Fatalf("invalid identity patch accepted: %s", body)
		}
	}
	if _, err := a.BotCommands().UpdateBotIdentity("missing", bots.UpdateBotIdentityInput{Name: &latest.Name}); err == nil {
		t.Fatal("identity patch created a missing Bot")
	}
	after, _ := a.store.Snapshot()
	if !reflect.DeepEqual(after, got) {
		t.Fatal("invalid identity patch mutated state")
	}
}

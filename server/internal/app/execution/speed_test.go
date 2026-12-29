package execution

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSpeedModeCapabilityPersistenceAndExecution(t *testing.T) {
	a, _, _ := fakeCodexApp(t)
	a.store = onboardingApp(t).store
	ctx := codexTestContext(t)
	models, err := a.Models(ctx, "codex")
	if err != nil || len(models) != 3 || models[0].FastServiceTier != "priority" ||
		len(models[0].ServiceTiers) != 2 || models[0].ServiceTiers[1].ID != "ultrafast" ||
		len(models[1].ServiceTiers) != 0 || len(models[2].ServiceTiers) != 1 {
		t.Fatalf("capabilities: %+v %v", models, err)
	}
	st, _ := a.store.Snapshot()
	b := st.Bots[0]
	put := func(engine, model string, tier *string) int {
		body := object{"expectedEngine": "codex", "engine": engine, "model": model}
		if tier != nil {
			body["serviceTier"] = *tier
		}
		data, _ := json.Marshal(body)
		r := httptest.NewRequest("PUT", "http://localhost:1234/v1/bots/"+b.ID+"/model", strings.NewReader(string(data)))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		return w.Code
	}
	fast, ultrafast, empty := "priority", "ultrafast", ""
	for _, tier := range []*string{&fast, &ultrafast} {
		for _, model := range []string{"", "test-model"} {
			if code := put("codex", model, tier); code != 200 {
				t.Fatalf("could not select %q for model %q: %d", *tier, model, code)
			}
		}
	}
	if put("codex", "fast-only", &ultrafast) != 400 || put("codex", "no-reasoning", &fast) != 400 || put("deepseek", "deepseek-v4-pro", &ultrafast) != 400 {
		t.Fatal("unsupported speed tier accepted")
	}
	if put("codex", "test-model", nil) != 200 {
		t.Fatal("preserve failed")
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ServiceTier != ultrafast {
		t.Fatal("Ultrafast was not preserved")
	}
	w := onboardingPost(a, "/v1/conversations/"+st.Conversations[0].ID+"/messages", `{"requestId":"fast-snapshot","text":"hello"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	run := st.Runs[0]
	if run.ServiceTier != ultrafast {
		t.Fatal("run lost Ultrafast")
	}
	if put("codex", "test-model", &empty) != 200 {
		t.Fatal("could not change speed during work")
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ServiceTier != "" || st.Run(run.ID).ServiceTier != ultrafast {
		t.Fatal("speed did not change independently of the current Run")
	}
	if err := a.status(run.ID, "completed", "router", "hello", nil); err != nil {
		t.Fatal(err)
	}
	if put("codex", "no-reasoning", nil) != 200 {
		t.Fatal("model switch failed")
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ServiceTier != "" || st.Runs[0].ServiceTier != ultrafast {
		t.Fatal("model switch retained Ultrafast or rewrote snapshot")
	}
}

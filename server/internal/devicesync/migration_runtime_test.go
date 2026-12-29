package devicesync

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

type migrationCatalogFixture struct {
	Execution
	agents []engine.RuntimeInfo
	models []engine.ModelOption
}

func (f migrationCatalogFixture) RuntimeInfos() []engine.RuntimeInfo { return f.agents }

func (f migrationCatalogFixture) Models(context.Context, string) ([]engine.ModelOption, error) {
	return f.models, nil
}

func TestMigrationRuntimeSelection(t *testing.T) {
	for _, tc := range []struct {
		name, preferred, selectedEngine, selectedModel, wantDefault, wantEffective string
		agents                                                                     []engine.RuntimeInfo
	}{
		{
			name: "existing default", preferred: "target-default", selectedModel: "target-default", wantEffective: "target-default",
			agents: []engine.RuntimeInfo{{Engine: "codex", Status: "ready", Authenticated: true}},
		},
		{
			name: "change model default", preferred: "target-default", selectedModel: "target-other", wantDefault: "target-other", wantEffective: "target-other",
			agents: []engine.RuntimeInfo{{Engine: "codex", Status: "ready", Authenticated: true}},
		},
		{
			name: "change agent", preferred: "qoder", selectedEngine: "deepseek", wantEffective: "local-deepseek",
			agents: []engine.RuntimeInfo{
				{Engine: "codex", Status: "ready"},
				{Engine: "deepseek", Status: "ready", Authenticated: true},
				{Engine: "qoder", Status: "ready", Authenticated: true},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := newFixture(t), newFixture(t)
			b.host.exec = migrationCatalogFixture{Execution: b.host.exec, agents: tc.agents, models: []engine.ModelOption{
				{ID: "target-other", Label: "Other"}, {ID: "target-default", Label: "Default", IsDefault: true},
			}}
			var losePublish atomic.Bool
			losePublish.Store(tc.wantDefault != "")
			pairMigrationDevices(t, a, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sync/v1/migration-transfer/publish" && losePublish.Swap(false) {
					out := call(b.remote, r)
					if out.Code != 200 {
						t.Errorf("publish failed before losing the receipt: %d %s", out.Code, out.Body)
					}
					writeError(w, 502, "connection_failed")
					return
				}
				b.remote.ServeHTTP(w, r)
			}))
			updateMigrationTest(t, a, func(st *state.State) {
				bot := st.Bot("bot")
				bot.Model, bot.ReasoningEffort, bot.ServiceTier = "source-model", "high", "priority"
			})
			updateMigrationTest(t, b, func(st *state.State) {
				st.Settings.DefaultEngine = "qoder"
				st.AgentDefaultModels = map[string]string{"deepseek": "local-deepseek"}
			})
			start := func(id string, preflight bool, agent, model string) migrationResult {
				t.Helper()
				out := call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
					jsonRequest(t, migrationRequest{Bot: "bot", Target: b.environment, Preflight: preflight, Engine: agent, Model: model})))
				wantStatus(t, out, 200)
				return parseResponse[migrationResult](t, out)
			}
			id := state.ID()
			preview := start(id, true, "", "")
			if preview.Phase != "" || preview.Runtime == nil || preview.Runtime.Default != tc.preferred {
				t.Fatalf("unexpected preflight: %+v, runtime: %+v", preview, preview.Runtime)
			}
			if out := start(id, false, "", "unavailable"); out.Phase != "" || out.Error != errMigrationRuntimeChanged.Error() {
				t.Fatalf("invalid choice changed ownership: %+v", out)
			}
			st, _ := a.store.Snapshot()
			if st.MigrationLocked("bot") || len(st.Sync.Migrations) != 0 {
				t.Fatal("an unavailable choice froze the source")
			}
			cancelled := start(state.ID(), false, tc.selectedEngine, tc.selectedModel)
			if err := a.host.cancelMigration(cancelled.ID, "", nil); err != nil {
				t.Fatal(err)
			}
			st, _ = b.store.Snapshot()
			if st.AgentDefaultModels["codex"] != "" || st.Bot(cancelled.Target.Bot) != nil {
				t.Fatal("cancellation wrote the destination")
			}
			accepted := start(id, false, tc.selectedEngine, tc.selectedModel)
			if accepted.Phase != "transferring" {
				t.Fatalf("migration was not started: %+v", accepted)
			}
			a.host.MigrationCoordinator().Advance(t.Context())
			st, _ = b.store.Snapshot()
			got := st.Bot(accepted.Target.Bot)
			wantEngine := tc.selectedEngine
			if wantEngine == "" {
				wantEngine = "codex"
			}
			if got == nil || got.Engine != wantEngine || got.Model != tc.selectedModel || st.BotModel(*got) != tc.wantEffective ||
				got.ModelNeedsSelection || got.ReasoningEffort != "" || got.ServiceTier != "" || st.AgentDefaultModels["codex"] != tc.wantDefault {
				t.Fatalf("wrong destination Bot or model defaults: %+v, %v", got, st.AgentDefaultModels)
			}
			if tc.wantDefault != "" {
				updateMigrationTest(t, b, func(st *state.State) { st.AgentDefaultModels["codex"] = "target-default" })
				a.host.MigrationCoordinator().Advance(t.Context())
				st, _ = b.store.Snapshot()
				if st.AgentDefaultModels["codex"] != "target-default" {
					t.Fatal("replaying the publish overwrote a later default")
				}
			}
			st, _ = a.store.Snapshot()
			if st.Sync.Migrations[id].Phase != "published" || !st.MigrationLocked("bot") {
				t.Fatalf("source did not retire after publication: %+v", st.Sync.Migrations[id])
			}
		})
	}
}

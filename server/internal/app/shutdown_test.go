package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/engine/enginetest"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestEngineProcess(t *testing.T) { enginetest.Run() }

func TestShutdownDuringRoutine(t *testing.T) {
	for _, goal := range []string{"hold", "stall-stdin"} {
		t.Run(goal, func(t *testing.T) {
			f := enginetest.New(t, "codex")
			dir := t.TempDir()
			store, err := OpenStore(dir, dir)
			if err != nil {
				t.Fatal(err)
			}
			err = store.Update("test.queue", "", "", func(st *state.State) error {
				missing := filepath.Join(dir, "not-installed")
				st.Settings.CodexPath = f.Path
				st.Settings.DeepSeekPath, st.Settings.QoderPath, st.Settings.AntigravityPath = missing, missing, missing
				st.Assistant.Enabled = false
				c := st.Conversations[0]
				now := state.Now()
				st.Routines = []routines.Routine{{ID: "schedule", ConversationID: c.ID, BotID: c.BotID,
					Enabled: true, Workdir: dir, Name: "Monitor", NextAt: time.Now().Add(time.Hour).Format(time.RFC3339),
					Schedule: routines.RoutineSchedule{Kind: "interval", TimeZone: "UTC", AnchorAt: now, EveryMinutes: 60}}}
				st.WorkItems = []work.WorkItem{{ID: "work", ActiveRunID: "run", RunIDs: []string{"run"}, RoutineID: "schedule", DeliveryPolicy: "on_change",
					ConversationID: c.ID, BotID: c.BotID, Source: "routine", Status: "queued", Created: now, Updated: now}}
				st.Runs = []state.Run{{ID: "run", WorkItemID: "work", BotID: c.BotID, ConversationID: c.ID, Workdir: dir,
					Goal: goal, Engine: "codex", Source: "routine", Role: "worker", Phase: "worker", StartState: "not_started", Status: "queued", Created: now, Updated: now}}
				return nil
			})
			if closeErr := store.Close(); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			a, err := New(dir, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			for until := time.Now().Add(8 * time.Second); ; {
				data, _ := os.ReadFile(f.Log)
				if strings.Contains(string(data), "turn-input ") {
					break
				}
				if time.Now().After(until) {
					st, _ := a.store.Snapshot()
					t.Fatalf("fixture did not start: %+v", st.Run("run"))
				}
				time.Sleep(10 * time.Millisecond)
			}
			start := time.Now()
			a.Close()
			if elapsed := time.Since(start); elapsed >= 6*time.Second {
				t.Fatalf("engine shutdown left too little time for service teardown: %s", elapsed)
			}
			reopened, err := OpenStore(dir, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			st, _ := reopened.Snapshot()
			if st.EnvironmentHold != "" || st.Routines[0].HoldReason != "" || !st.Routines[0].Enabled {
				t.Fatalf("restart paused dispatch: %q, task: %q", st.EnvironmentHold, st.Routines[0].HoldReason)
			}
			if len(st.Runs) != 1 || st.Run("run").Status != "cancelled" || st.WorkItem("work").Status != "cancelled" {
				t.Fatalf("shutdown did not settle the original run exactly once: %+v", st.Runs)
			}
			if len(st.Deliveries) != 1 || !st.Deliveries[0].Quiet {
				t.Fatal("shutdown of a recurring monitor produced a cancellation notice")
			}
			log, _ := os.ReadFile(f.Log)
			if goal == "hold" && strings.Count(string(log), "turn/interrupt ") != 1 {
				t.Fatal("Codex was closed before the interrupt handshake")
			}
		})
	}
}

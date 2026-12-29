package execution

import (
	"testing"
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

func TestWorkClockSurvivesNativeToolCompletionAndRestart(t *testing.T) {
	dir, wd := t.TempDir(), t.TempDir()
	s, err := OpenStore(dir, wd)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var r state.Run
	err = s.Update("run.queued", "", "", func(st *state.State) error {
		c := st.Conversations[0]
		r = state.Run{ID: "native", BotID: c.BotID, ConversationID: c.ID, Workdir: wd, Engine: "codex",
			Status: "running", AttemptEpoch: "epoch", Created: state.Now(), Updated: state.Now()}
		attachWork(st, &r, "user", "source")
		r.StartState = "acknowledged"
		st.Runs = append(st.Runs, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{store: s}
	event := func(name string, data []byte) {
		if err := service.recordNativeEvent(r, engine.ParseToolEvent(r.Engine, name, data)); err != nil {
			t.Fatal(err)
		}
	}
	data := []byte(`{"item":{"type":"commandExecution","id":"tool1"}}`)
	event("item/started", data)
	if stop, err := s.Tick(r.ID, r.AttemptEpoch, 1000, time.Now(), 60000, func(*state.State) bool { return true }); stop || err != nil {
		t.Fatal(stop, err)
	}
	event("item/completed", data)
	if st, _ := s.ReadOnly(); len(st.Tools) != 1 || st.Tools[0].Status != "completed" {
		t.Fatal("native tool completion was not recorded")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir, wd)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	st, _ := reopened.ReadOnly()
	run, item := st.Run(r.ID), st.WorkItem(r.WorkItemID)
	if run.ActiveElapsedMS != 1000 || item.ActiveElapsedMS != 1000 {
		t.Fatalf("native tool recovery changed the clocks: run=%d work=%d, want 1000/1000", run.ActiveElapsedMS, item.ActiveElapsedMS)
	}
}

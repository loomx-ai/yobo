package execution

import (
	"context"
	"testing"
	"time"

	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func queuedDispatch(t *testing.T, a *Service, source string) state.Run {
	t.Helper()
	var r state.Run
	if err := a.store.Update("fixture", "", "", func(st *state.State) error {
		c := st.Conversations[0]
		r = state.Run{ID: state.ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir,
			Status: "queued", Phase: "worker", Created: state.Now()}
		id := state.ID()
		attachWork(st, &r, source, id)
		if source == eventWorkSource {
			st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{
				ID: id, RoutineID: "task", Revision: 1, WorkItemID: r.WorkItemID, Disposition: "dispatched", Source: "query",
				Event: &routines.EventReceipt{Trigger: routines.EventTrigger{Kind: "query", Workflow: "mr_review", DeviceID: st.Sync.EnvironmentID}},
			})
		} else {
			st.Sync.Handoffs = map[string]state.SyncHandoff{id: {ID: id, Reference: &state.SyncReference{ID: "ref"}}}
		}
		st.Runs = append(st.Runs, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEventCancellationBetweenRegistrationAndStart(t *testing.T) {
	for _, method := range []string{"work", "conversation", "shutdown", "stale_attempt"} {
		t.Run(method, func(t *testing.T) {
			a, _, _ := taskFixture(t)
			ctx, shutdown := context.WithCancel(a.ctx)
			defer shutdown()
			a.ctx = ctx
			r := queuedDispatch(t, a, eventWorkSource)
			a.mu.Lock()
			run := a.registerRun(r)
			a.mu.Unlock()
			var err error
			switch method {
			case "work", "stale_attempt":
				err = a.CancelWork(r.WorkItemID)
			case "conversation":
				st := a.store.BusinessView()
				err = a.StopConversation(r.ConversationID, state.StopConversationInput{Version: st.ConversationViews()[r.ConversationID].StopVersion}, nil)
			case "shutdown":
				shutdown()
			}
			if err != nil {
				t.Fatal(err)
			}
			if method == "stale_attempt" {
				if err := a.store.Update("fixture", "", "", func(st *state.State) error {
					st.Run(r.ID).AttemptEpoch = "replacement"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			run()
			st := a.store.BusinessView()
			saved, item := st.Run(r.ID), st.WorkItem(r.WorkItemID)
			if activeRunCount(a) != 0 || a.liveInputs[r.ID] != nil {
				t.Fatal("executor or inbox leaked")
			}
			if method == "shutdown" || method == "stale_attempt" {
				want := "queued"
				if method == "stale_attempt" {
					want = "cancelling"
				}
				if saved.Status != want || item.Status != want || len(st.Deliveries) != 0 {
					t.Fatalf("unowned attempt was settled: %s/%s", saved.Status, item.Status)
				}
				return
			}
			if saved.Status != "cancelled" || saved.StartState != "ended" || saved.FinishedAt == "" ||
				item.Status != "cancelled" || item.ResultVersion != 1 || len(st.Deliveries) != 1 {
				t.Fatalf("did not finish cancellation: run=%s work=%s deliveries=%d", saved.Status, item.Status, len(st.Deliveries))
			}
			if err := a.CancelWork(item.ID); err != nil {
				t.Fatal(err)
			}
			a.DispatchNext()
			st = a.store.BusinessView()
			if st.ConversationViews()[r.ConversationID].Stopping || st.EditBusy(nil)[r.ConversationID] || len(st.Deliveries) != 1 {
				t.Fatal("stop still blocks the conversation or repeated cancellation duplicated a delivery")
			}
		})
	}
}

func TestCancellationWhileLoadingHandoffReference(t *testing.T) {
	a := workApp(t)
	r := queuedDispatch(t, a, "handoff")
	started := make(chan struct{})
	a.SetHandoffReader(func(ctx context.Context, id string, _ state.SyncReferenceInput) (string, error) {
		close(started)
		<-ctx.Done()
		return "", ctx.Err()
	})
	a.DispatchNext()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("reference load never started")
	}
	if err := a.CancelWork(r.WorkItemID); err != nil {
		t.Fatal(err)
	}
	a.Wait()
	st := a.store.BusinessView()
	if got := st.Run(r.ID); got.Status != "cancelled" || got.Error != "" || st.WorkItem(r.WorkItemID).Status != "cancelled" ||
		len(st.Deliveries) != 1 || activeRunCount(a) != 0 {
		t.Fatalf("cancel during preflight left status %q error %q", got.Status, got.Error)
	}
}

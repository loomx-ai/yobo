package execution

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"yobo/server/internal/connectors"
)

func TestSkipConnectionSettlesOnceAcrossWorkerExit(t *testing.T) {
	for _, stage := range []string{"running", "handed off"} {
		t.Run(stage, func(t *testing.T) {
			a, r, _ := connectorFixture(t)
			if err := a.status(r.ID, "queued", "worker", "", nil); err != nil {
				t.Fatal(err)
			}
			requested := make(chan error, 1)
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				_, err := in.Call(ctx, "app_request_access", json.RawMessage(`{"app":"gmail","reason":"read"}`))
				requested <- err
				if stage == "running" {
					<-ctx.Done()
				}
				return "Late worker result", nil
			}
			a.DispatchNext()
			select {
			case err := <-requested:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("worker did not request access")
			}
			if stage == "handed off" {
				a.wg.Wait()
			}
			st, _ := a.store.Snapshot()
			q := st.ConnectionRequests[0]
			input := connectors.ResolveConnectionInput{RequestID: ID(), WorkItemID: r.WorkItemID, Skip: true}
			for range 2 {
				if err := a.connectors.ResolveConnection(t.Context(), q.ID, input); err != nil {
					t.Fatal(err)
				}
			}
			waitWork(t, a, r.WorkItemID, "cancelled")
			a.wg.Wait()
			st, _ = a.store.Snapshot()
			if st.ConnectionRequests[0].Status != "skipped" || len(st.Deliveries) != 1 ||
				st.Deliveries[0].WorkStatus != "cancelled" || st.WorkItem(r.WorkItemID).ConnectorPending != "" {
				t.Fatalf("skipped request was revived: %+v %+v", st.ConnectionRequests, st.Deliveries)
			}
		})
	}
}

type heldConnectorDispatch struct {
	*fakeConnectorProvider
	beforeClaim bool
	entered     chan struct{}
	proceed     chan struct{}
}

func (p *heldConnectorDispatch) Inspect(ctx context.Context, conn connectors.Connection, action string, input *connectors.ConnectorPayload) (string, error) {
	if p.beforeClaim {
		close(p.entered)
		<-p.proceed
	}
	return p.fakeConnectorProvider.Inspect(ctx, conn, action, input)
}

func (p *heldConnectorDispatch) Execute(ctx context.Context, conn connectors.Connection, action string, input connectors.ConnectorPayload, id string) (connectors.ConnectorReceipt, error) {
	if !p.beforeClaim {
		close(p.entered)
		<-p.proceed
	}
	return p.fakeConnectorProvider.Execute(ctx, conn, action, input, id)
}

func TestHostHandoverAndConnectorDispatchHaveOneWinner(t *testing.T) {
	for _, beforeClaim := range []bool{true, false} {
		name := "dispatch first"
		if beforeClaim {
			name = "handover first"
		}
		t.Run(name, func(t *testing.T) {
			a, r, provider := connectorFixture(t)
			_, ap := prepareMail(t, a, r)
			if err := a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
				t.Fatal(err)
			}
			handoff(t, a, r)
			held := &heldConnectorDispatch{
				fakeConnectorProvider: provider.fakeConnectorProvider, beforeClaim: beforeClaim,
				entered: make(chan struct{}), proceed: make(chan struct{}),
			}
			provider.providers["gmail"] = held
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.connectors.Tick()
			}()
			select {
			case <-held.entered:
			case <-time.After(3 * time.Second):
				close(held.proceed)
				<-done
				t.Fatal("connector did not reach the held operation")
			}
			err := a.PrepareHostHandover(false)
			close(held.proceed)
			<-done
			if beforeClaim {
				st, _ := a.store.Snapshot()
				if err != nil || !a.HostHandover() || provider.sent.Load() != 0 || st.ConnectorIntents[0].Status != "approved" {
					t.Fatalf("handover did not suspend dispatch: %v, sent=%d status=%s", err, provider.sent.Load(), st.ConnectorIntents[0].Status)
				}
				if err := a.PrepareHostHandover(true); err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, ErrHostBusy) || a.HostHandover() {
				t.Fatalf("handover accepted during an external write: %v", err)
			}
			provider.providers["gmail"] = provider
			a.connectors.Tick()
			st, _ := a.store.Snapshot()
			if provider.sent.Load() != 1 || len(st.ConnectorReceipts) != 1 || st.WorkItem(r.WorkItemID).Status != "completed" {
				t.Fatalf("expected one confirmed action after resuming, sent=%d receipts=%d", provider.sent.Load(), len(st.ConnectorReceipts))
			}
		})
	}
}

func TestCancelWorkAndConnectorDispatchHaveOneWinner(t *testing.T) {
	for _, test := range []struct {
		name        string
		beforeClaim bool
	}{
		{"cancel before claim", true},
		{"cancel after claim", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, r, provider := connectorFixture(t)
			_, ap := prepareMail(t, a, r)
			if err := a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
				t.Fatal(err)
			}
			handoff(t, a, r)
			held := &heldConnectorDispatch{
				fakeConnectorProvider: provider.fakeConnectorProvider, beforeClaim: test.beforeClaim,
				entered: make(chan struct{}), proceed: make(chan struct{}),
			}
			provider.providers["gmail"] = held
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.connectors.Tick()
			}()
			t.Cleanup(func() { <-done })
			defer close(held.proceed)
			select {
			case <-held.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("connector did not reach the held operation")
			}
			err := a.CancelWork(r.WorkItemID)
			st, _ := a.store.Snapshot()
			w := st.WorkItem(r.WorkItemID)
			if test.beforeClaim {
				if err != nil || w.Status != "cancelled" || st.ConnectorIntents[0].Status != "expired" {
					t.Fatalf("cancellation before claim: work=%s intent=%s err=%v", w.Status, st.ConnectorIntents[0].Status, err)
				}
				t.Cleanup(func() {
					<-done
					if sent := provider.sent.Load(); sent != 0 {
						t.Errorf("provider sent %d actions after cancellation", sent)
					}
				})
				return
			}
			if err == nil || err.Error() != "This action has already been dispatched. Check its receipt." ||
				w.Status != "waiting_approval" || st.ConnectorIntents[0].Status != "dispatching" {
				t.Errorf("cancellation after claim: work=%s intent=%s err=%v", w.Status, st.ConnectorIntents[0].Status, err)
			}
			t.Cleanup(func() {
				<-done
				st, _ := a.store.Snapshot()
				w := st.WorkItem(r.WorkItemID)
				if provider.sent.Load() != 1 || w.Status != "completed" || len(st.ConnectorReceipts) != 1 || st.ConnectorReceipts[0].Status != "succeeded" {
					t.Errorf("expected the actual receipt and completed work: work=%s sent=%d receipts=%+v",
						w.Status, provider.sent.Load(), st.ConnectorReceipts)
				}
			})
		})
	}
}

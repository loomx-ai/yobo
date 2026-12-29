package eventtasks

import (
	"errors"
	"strings"
	"time"

	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

var errReceiptDeferred = errors.New("event worker receipt is temporarily blocked")

func (a *Scheduler) deferReceipt(st *state.State, r *routines.Routine) bool {
	return a.life.Suspended() || st.EnvironmentHold != "" ||
		r != nil && st.MigrationLocked(r.BotID) && !st.HasRetiredConversation(r.BotID)
}

func (a *Scheduler) consumeEventWorkerReceipts(now time.Time) {
	if len(a.Workers) == 0 {
		return
	}
	if a.receiptCursors == nil {
		a.receiptCursors = make(map[string]string)
	}
	for id, worker := range a.Workers {
		a.receiptCursors[id] = worker.ConsumeReceipts(a.receiptCursors[id], func(receipt eventsource.WorkerReceipt) error {
			st := a.store.BusinessView()
			r := routine(&st, receipt.TaskID)
			if a.deferReceipt(&st, r) {
				return errReceiptDeferred
			}
			if !validWorkerReceipt(&st, r, worker, receipt, now) {
				return nil
			}
			key := commandDigest("worker-receipt:"+r.Identity(), []string{worker.ID, receipt.Route, receipt.SourceID})
			return a.store.Update("routine.event", r.ConversationID, "", func(current *state.State) error {
				r := routine(current, receipt.TaskID)
				if a.deferReceipt(current, r) {
					return errReceiptDeferred
				}
				if !validWorkerReceipt(current, r, worker, receipt, now) {
					return nil
				}
				for _, o := range current.Occurrences {
					if o.OccurrenceKey == key {
						return nil
					}
				}
				at := state.Now()
				event := routines.EventReceipt{
					Trigger: *r.EventTrigger, SourceID: receipt.SourceID, MessageID: receipt.MessageID,
				}
				o := routines.RoutineOccurrence{
					ID: state.ID(), RoutineID: r.ID, Revision: r.Revision, ScheduledFor: stamp(receipt.CreatedAt),
					ObservedAt: at, Source: routines.EventWorkerKind, OccurrenceKey: key, Disposition: "dispatched", Event: &event,
				}
				run := state.Run{
					ID: state.ID(), RequestID: o.ID, ConversationID: r.ConversationID, BotID: r.BotID,
					Goal: r.Name, Workdir: r.Workdir, Status: "queued", Created: at, Updated: at,
				}
				a.life.Attach(current, &run, eventWorkSource, o.ID)
				w := current.WorkItem(run.WorkItemID)
				w.RoutineID, w.RoutineName, w.Revision, w.FirstStartDeadline = r.ID, r.Name, r.Revision, ""
				o.WorkItemID = w.ID
				current.Occurrences = append(current.Occurrences, o)
				if question := strings.TrimSpace(receipt.Question); question != "" {
					run.Report = &work.WorkReport{Outcome: "needs_input", Question: question}
				}
				run.StartState, run.StartedAt = "event_started", at
				current.Runs = append(current.Runs, run)
				a.life.Finish(current, &current.Runs[len(current.Runs)-1], "completed", "done", receipt.Summary, nil)
				if run.Report != nil {
					current.Messages[len(current.Messages)-1].Text = receipt.Summary
				}
				return nil
			})
		})
	}
}

func validWorkerReceipt(st *state.State, r *routines.Routine, w eventsource.Worker, p eventsource.WorkerReceipt, now time.Time) bool {
	return r != nil && canListen(st, *r) && r.EventTrigger.Kind == routines.EventWorkerKind &&
		r.EventTrigger.Profile == w.ID && r.EventTrigger.Workflow == p.Route && w.Routes[p.Route] != "" &&
		WorkerBinding(*r) == p.WorkerBinding && p.Version == 1 &&
		p.CreatedAt.After(instant(r.EventEnabledAt)) && !p.CreatedAt.After(now.Add(time.Second)) &&
		p.SourceID != "" && len(p.SourceID) <= 512 && len(p.MessageID) <= 512 &&
		strings.TrimSpace(p.Summary) != "" && len(p.Summary) <= 4000 && len(p.Question) <= 1000
}

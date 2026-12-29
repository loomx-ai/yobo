package state

import (
	"time"

	"yobo/server/internal/work"
)

func (st *State) ContinueWork(w *work.WorkItem, previous Run, requestID, digest, text string, now time.Time) Run {
	out := previous.NextAttempt(ID(), requestID, digest, "worker")
	out.RetryOf = previous.ID
	result := []rune(w.Result)
	if len(result) > 4000 {
		result = append(result[:4000], []rune("... (truncated)")...)
	}
	out.Input = previous.Input + "\nPrevious attempt (historical data): " + previous.ID + "\n" + string(result) + "\n" + w.Error + "\nExisting effects and artifacts may already be present. Check their current state; do not replay commands automatically."
	if previous.Report != nil && previous.Report.Question != "" {
		out.Input += "\nQuestion from the previous attempt:\n" + previous.Report.Question
	}
	if text != "" {
		out.Input += "\nThe latest user continuation or answer can narrow or correct the original goal. Preserve confirmed completed effects and perform only the remaining requested work.\nExplicit user continuation or answer:\n" + text
	}
	for _, input := range w.TakePendingInstructions(out.ID) {
		out.Input += "\nAdditional instruction for this work only:\n" + input
	}
	out.Created = now.UTC().Format(time.RFC3339Nano)
	out.Updated = out.Created
	w.RunIDs = append(w.RunIDs, out.ID)
	w.ActiveRunID, w.Status, w.QuestionID, w.InputDeadline = out.ID, "queued", "", ""
	w.Error = ""
	w.QueueDeadline, w.Updated = now.Add(work.ContinuationWindow).UTC().Format(time.RFC3339Nano), out.Updated
	st.Runs = append(st.Runs, out)
	return out
}

package execution

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"yobo/server/internal/engine"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestHandoffReferenceKeepsAnswerAndRetryInstructions(t *testing.T) {
	a := workApp(t)
	r := queuedDispatch(t, a, "handoff")
	history := "first page"
	a.SetHandoffReader(func(_ context.Context, id string, _ state.SyncReferenceInput) (string, error) {
		if id != r.WorkItemID || history == "" {
			return "", state.ErrSyncForbidden
		}
		return marshal(object{"context": history, "before": "older-page"}), nil
	})
	var prompts []string
	a.execute = func(ctx context.Context, in engine.Input) (string, error) {
		prompts = append(prompts, in.Prompt)
		if len(prompts) == 1 {
			return in.Call(ctx, "report_work", json.RawMessage(`{"outcome":"needs_input","summary":"Draft prepared","question":"Which recipient?"}`))
		}
		return "", errors.New("saving failed")
	}
	dispatch := func(status string) work.WorkItem {
		t.Helper()
		a.DispatchNext()
		a.wg.Wait()
		return waitWork(t, a, r.WorkItemID, status)
	}
	w := dispatch("waiting_input")
	history = "fresh page" + strings.Repeat("x", 30000) + "end of page"
	answer := work.Input{RequestID: state.ID(), QuestionID: w.QuestionID, Text: "Do not send. Save the draft."}
	next, err := a.ContinueWork(w.ID, answer, false)
	if err != nil {
		t.Fatal(err)
	}
	dispatch("failed")
	if len(prompts) != 2 || !strings.Contains(prompts[0], "first page") || strings.Contains(prompts[1], "first page") {
		t.Fatal("each attempt should fetch the current authorized history")
	}
	for _, want := range []string{"fresh page", "[Earlier messages omitted", "end of page", "older-page", next.Input, answer.Text, "Which recipient?"} {
		if !strings.Contains(prompts[1], want) {
			t.Fatalf("missing context %q in the continuation", want)
		}
	}
	retry := func(text string) state.Run {
		t.Helper()
		run, err := a.ContinueWork(w.ID, work.Input{RequestID: state.ID(), Text: text}, true)
		if err != nil {
			t.Fatal(err)
		}
		return run
	}
	history = "latest page"
	attempt := retry("Only verify the file.")
	dispatch("failed")
	if len(prompts) != 3 || !strings.Contains(prompts[2], "latest page") || strings.Contains(prompts[2], "fresh page") ||
		!strings.Contains(prompts[2], attempt.Input) || !strings.Contains(prompts[2], "Only verify the file.") || !strings.Contains(prompts[2], answer.Text) {
		t.Fatal("retry lost user instructions or reused an earlier page")
	}
	history = ""
	retry("Check again.")
	dispatch("failed")
	if len(prompts) != 3 {
		t.Fatal("worker ran after the reference grant was revoked")
	}
}

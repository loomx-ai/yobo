package execution

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/engine"
)

func TestRouterFinalHandoff(t *testing.T) {
	const decision = `{"reply":"I'll check the notes.","work":{"goal":"Check notes","input":"Read both files","expected":"Summary"}}`
	for _, tc := range []struct {
		name, engine, final, status, phase string
		children                           int
	}{
		{"handoff", "codex", "I'll check the notes.", "completed", "dispatched", 1},
		{"tool already dispatched", "codex", decision, "completed", "dispatched", 1},
		{"question pending", "codex", decision, "completed", "awaiting_user", 0},
		{"direct answer", "codex", "The answer is 42.", "completed", "done", 0},
		{"example in answer", "codex", decision, "completed", "done", 0},
		{"Qoder direct answer", "qoder", decision, "completed", "done", 0},
		{"executor failed", "codex", decision, "failed", "router", 0},
		{"cancelled", "codex", decision, "cancelled", "stopped", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := workApp(t)
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			parent := Run{ID: ID(), RequestID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Status: "queued", Phase: "router", Role: "router", Engine: tc.engine}
			if err := a.store.Update("fixture", "", "", func(st *State) error {
				st.Runs = append(st.Runs, parent)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(a.ctx)
			defer stop()
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				if in.OutputSchema != nil || !slices.ContainsFunc(in.Tools, func(spec engine.ToolSpec) bool { return spec.Name == "start_work" }) {
					t.Fatal("Router must accept plain replies and advertise the dispatch tool")
				}
				switch tc.name {
				case "handoff":
					// A follow-up can attach files after the Router's initial snapshot.
					if err := a.store.Update("fixture", "", "", func(st *State) error {
						st.Run(parent.ID).Files = []string{"late-attachment"}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
					if _, err := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Check notes","input":"Read both files","expected":"Summary"}`)); err != nil {
						t.Fatal(err)
					}
				case "tool already dispatched":
					if _, err := in.Call(ctx, "start_work", json.RawMessage(`{"goal":"first assignment"}`)); err != nil {
						t.Fatal(err)
					}
				case "question pending":
					if _, err := in.Call(ctx, "ask_user", json.RawMessage(`{"question":"Which notes?","options":["A","B"]}`)); err != nil {
						t.Fatal(err)
					}
				case "executor failed":
					return tc.final, errors.New("executor failed after output")
				case "cancelled":
					stop()
				}
				return tc.final, nil
			}
			a.process(ctx, parent)
			st, _ = a.store.Snapshot()
			got := st.Run(parent.ID)
			if got.Status != tc.status || got.Phase != tc.phase || len(st.WorkItems) != tc.children {
				t.Fatalf("run %s/%s, work items %d", got.Status, got.Phase, len(st.WorkItems))
			}
			switch tc.name {
			case "handoff":
				child := st.Run(st.WorkItems[0].ActiveRunID)
				if got.Result != "I'll check the notes." || child.Goal != "Check notes" || child.Input != "Read both files" || child.Expected != "Summary" || !slices.Equal(child.Files, []string{"late-attachment"}) {
					t.Fatalf("unexpected handoff reply %q, child %+v", got.Result, child)
				}
			case "direct answer":
				if got.Result != "The answer is 42." {
					t.Fatal(got.Result)
				}
			case "example in answer", "unsupported engine":
				if got.Result != decision {
					t.Fatal(got.Result)
				}
			}
		})
	}
}

func TestWorkerFinalReport(t *testing.T) {
	for _, tc := range []struct {
		name, outcome, artifact, question, status string
	}{
		{"artifact", "result", "mine", "", "completed"},
		{"attachment only", "result", "mine", "", "completed"},
		{"foreign artifact", "result", "theirs", "", "failed"},
		{"quiet", "no_change", "", "", "completed"},
		{"instruction after seal", "result", "", "", "queued"},
		{"question", "needs_input", "", "Which branch?", "waiting_input"},
		{"invalid question", "needs_input", "", "", "failed"},
		{"empty reply", "", "", "", "failed"},
		{"failed after output", "result", "", "", "failed"},
		{"cancelled after output", "result", "", "", "cancelled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := workApp(t)
			st, _ := a.store.Snapshot()
			c := st.Conversations[0]
			r := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Status: "queued", Phase: "worker", Engine: "codex"}
			if err := a.store.Update("fixture", "", "", func(st *State) error {
				attachWork(st, &r, "message", "request")
				st.WorkItem(r.WorkItemID).DeliveryPolicy = "on_change"
				st.Runs = append(st.Runs, r)
				st.Files = append(st.Files, StoredFile{File: File{ID: "mine", RunID: r.ID, Kind: "artifact"}}, StoredFile{File: File{ID: "theirs", RunID: "other", Kind: "artifact"}})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(a.ctx)
			defer stop()
			a.execute = func(_ context.Context, in engineInput) (string, error) {
				if in.OutputSchema != nil {
					t.Fatal("worker requested a structured final answer")
				}
				ids := []string{}
				if tc.artifact != "" {
					ids = append(ids, tc.artifact)
				}
				final, summary := "Summary", "Short summary"
				if tc.name == "empty reply" {
					return "", nil
				}
				if tc.name == "attachment only" {
					final, summary = "", ""
				}
				_, reportErr := in.Call(ctx, "report_work", json.RawMessage(marshal(object{"summary": summary, "outcome": tc.outcome, "artifactIds": ids, "evidenceRefs": []string{"record"}, "question": tc.question})))
				if reportErr != nil {
					return "", nil
				}
				if tc.name == "instruction after seal" {
					if !in.Seal() {
						t.Fatal("executor could not seal initial turn")
					}
					if _, err := a.ContinueWork(r.WorkItemID, WorkInput{RequestID: ID(), Text: "Also check the tag"}, false); err != nil {
						t.Fatal(err)
					}
				}
				if tc.name == "failed after output" {
					return final, errors.New("native failure")
				}
				if tc.name == "cancelled after output" {
					stop()
				}
				return final, nil
			}
			a.work(ctx, r)
			a.flushDeliveries()
			st, _ = a.store.Snapshot()
			got, w := st.Run(r.ID), st.WorkItem(r.WorkItemID)
			if w.Status != tc.status {
				t.Fatalf("%s, expected %s (%s)", w.Status, tc.status, w.Error)
			}
			if w.Status == "queued" {
				if len(st.Deliveries) != 0 || len(st.Runs) != 2 || !strings.Contains(st.Run(w.ActiveRunID).Input, "Also check the tag") || !strings.Contains(st.Run(w.ActiveRunID).Input, "Summary") {
					t.Fatal("continuation lost the instruction or the confirmed result", w)
				}
				return
			}
			if w.Status == "waiting_input" {
				if len(st.Deliveries) != 0 || len(st.Messages) != 1 || st.Messages[0].Question.Text != tc.question {
					t.Fatalf("unexpected question or premature delivery %+v", st.Messages)
				}
				return
			}
			if len(st.Deliveries) != 1 {
				t.Fatalf("got %d deliveries", len(st.Deliveries))
			}
			if w.Status == "completed" {
				want := "Summary"
				if tc.name == "attachment only" {
					want = ""
				}
				if tc.outcome == "no_change" {
					want = "Short summary"
				}
				if got.Result != want || st.Deliveries[0].Text != want || got.Report == nil || got.Report.Outcome != tc.outcome || !slices.Equal(got.Report.EvidenceRefs, []string{"record"}) || (st.Deliveries[0].State == "quiet") != (tc.name == "quiet") {
					t.Fatalf("invalid confirmed report or delivery %+v %+v", got, st.Deliveries)
				}
				if tc.artifact != "" && !slices.Equal(got.Report.ArtifactIDs, []string{tc.artifact}) {
					t.Fatal("report lost its artifact IDs")
				}
			} else if got.Result != "" || got.Report != nil || strings.Contains(st.Deliveries[0].Text, "Summary") {
				t.Fatal("unconfirmed report was published", got, st.Deliveries)
			}
		})
	}
}

package execution

import (
	"context"
	"encoding/json"

	"testing"
	"time"
)

func TestQoderIntroductionQuestionNeedsNoApproval(t *testing.T) {
	a := onboardingApp(t)
	b, err := a.BotCommands().SaveBot(context.Background(), Bot{Name: "Weekly Reports", Engine: "qoder"})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	r := st.Runs[len(st.Runs)-1]
	if r.BotID != b.ID {
		t.Fatal("missing introduction")
	}
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		raw := json.RawMessage(`{"toolCall":{"title":"ask_user (yobo)","_meta":{"qoder":{"toolName":"mcp__yobo__ask_user"}}}}`)
		if err := in.Approve(ctx, "session/request_permission", raw); err != nil {
			return "", err
		}
		return in.Call(ctx, "ask_user", json.RawMessage(`{"message":"I handle weekly reports.","question":"What would you like help with?","options":["Reminders","Organizing reports"],"multiSelect":false}`))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	a.process(ctx, r)
	st, _ = a.store.Snapshot()
	if len(st.Approvals) != 0 || st.Run(r.ID).Status != "completed" || len(st.Messages) != 1 || st.Messages[0].Question == nil {
		t.Fatal("introduction must present its question without an approval", st.Approvals, st.Run(r.ID), st.Messages)
	}
}

func TestQoderOtherNativeOperationsStillNeedApproval(t *testing.T) {
	for _, raw := range []string{
		`{"toolCall":{"title":"ask_user (yobo)"}}`,
		`{"toolCall":{"_meta":{"qoder":{"toolName":"mcp__other__ask_user"}}}}`,
		`{"toolCall":{"_meta":{"qoder":{"toolName":"mcp__yobo__run_command"}}}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			a := onboardingApp(t)
			r := seedRun(t, a)
			r.Engine, r.Role = "qoder", "router"
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			if err := a.engineApproval(r)(ctx, "session/request_permission", json.RawMessage(raw)); err == nil {
				t.Fatal("unrelated native operation bypassed approval")
			}
			st, _ := a.store.Snapshot()
			if len(st.Approvals) != 1 {
				t.Fatal("missing native approval")
			}
		})
	}
}

func TestQoderBotSelection(t *testing.T) {
	a := onboardingApp(t)
	w := onboardingPost(a, "/v1/bots", `{"name":"Qoder Bot","engine":"qoder"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	var b Bot
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil || b.Engine != "qoder" {
		t.Fatal(b, err)
	}
	st, _ := a.store.Snapshot()
	if st.Settings.DefaultEngine != "qoder" || st.Runs[len(st.Runs)-1].Engine != "qoder" {
		t.Fatal("Qoder selection was not persisted for future work")
	}
}

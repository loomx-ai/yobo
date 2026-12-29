package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"yobo/server/internal/bots"
)

func TestApprovalModeDefaultsAndUpdatesAreIndependent(t *testing.T) {
	a := onboardingApp(t)
	b, err := a.BotCommands().SaveBot(context.Background(), Bot{Name: "Qoder", Engine: "qoder"})
	if err != nil || b.ApprovalMode != "ask" {
		t.Fatal("new Bots must request approval by default", b, err)
	}
	st, _ := a.store.Snapshot()
	intro := st.Runs[0]
	if intro.ApprovalMode != "ask" || botApprovalMode(st.Bots[0]) != "ask" {
		t.Fatal("introduction lost approval policy")
	}
	if _, err := a.BotCommands().SetBotApprovalMode(b.ID, bots.SetApprovalModeInput{ApprovalMode: "full"}); err == nil {
		t.Fatal("changed approval policy during an active Run")
	}
	_ = a.status(intro.ID, "completed", "done", "", nil)
	req := httptest.NewRequest(http.MethodPut, "http://localhost:1234/v1/bots/"+b.ID+"/approval-mode", strings.NewReader(`{"approvalMode":"auto"}`))
	req.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ApprovalMode != "auto" || st.Runs[0].ApprovalMode != "ask" || st.Bots[0].ApprovalMode != "" {
		t.Fatal("mode update changed another Bot or a historical Run")
	}
	c := st.EnsureBotConversation(b.ID)
	accepted := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", `{"requestId":"next","text":"hello"}`)
	var next Run
	if accepted.Code != 200 || json.Unmarshal(accepted.Body.Bytes(), &next) != nil || next.ApprovalMode != "auto" {
		t.Fatal("new work lost saved policy", accepted.Body)
	}
	if _, err := a.BotCommands().SetBotApprovalMode(b.ID, bots.SetApprovalModeInput{ApprovalMode: "invalid"}); err == nil {
		t.Fatal("accepted unknown mode")
	}
	deepseek, _ := a.BotCommands().SaveBot(context.Background(), Bot{Name: "DeepSeek", Engine: "deepseek"})
	if botApprovalMode(deepseek) != "" {
		t.Fatal("unsupported engine received an approval mode")
	}
	if _, err := a.BotCommands().SetBotApprovalMode(deepseek.ID, bots.SetApprovalModeInput{ApprovalMode: "full"}); err == nil {
		t.Fatal("unsupported engine accepted a mode")
	}
}

func TestFullAccessRunsLocalToolsWithoutApproval(t *testing.T) {
	a := onboardingApp(t)
	a.dataDir = t.TempDir()
	if err := os.Mkdir(filepath.Join(a.dataDir, "files"), 0700); err != nil {
		t.Fatal(err)
	}
	r := seedRun(t, a)
	r.ApprovalMode = "full"
	if _, err := a.tool(context.Background(), r, "write_file", json.RawMessage(`{"path":"full.txt","content":"approved by mode"}`)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(r.Workdir, "full.txt"))
	if err != nil || string(data) != "approved by mode" {
		t.Fatal(string(data), err)
	}
	if err := a.engineApproval(r)(context.Background(), "session/request_permission", json.RawMessage(`{"toolCall":{"title":"Read Yuque"}}`)); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if len(st.Approvals) != 0 {
		t.Fatal("Full created a blocking approval")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.engineApproval(r)(ctx, "native:test", nil); err == nil {
		t.Fatal("Full ignored cancellation")
	}
}

func TestFullConnectorApprovalWaitsForHandoffAndKeepsGrants(t *testing.T) {
	a, r, provider := connectorFixture(t)
	r.ApprovalMode = "full"
	in, ap := prepareMail(t, a, r)
	if in.Status != "approved" || ap.Status != "approved" || provider.sent.Load() != 0 {
		t.Fatal("Full must approve the intent without dispatching before handoff", in.Status, ap.Status)
	}
	a.connectors.Tick()
	if provider.sent.Load() != 0 {
		t.Fatal("dispatched before engine completion")
	}
	handoff(t, a, r)
	a.connectors.Tick()
	if provider.sent.Load() != 1 {
		t.Fatal("Full intent did not dispatch once")
	}
	a, r, provider = connectorFixture(t)
	r.ApprovalMode = "full"
	_ = a.store.Update("test.revoke", "", "", func(st *State) error { st.ConnectionGrants = nil; return nil })
	if _, err := a.tool(context.Background(), r, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Test","body":"Body"}`)); err == nil || provider.sent.Load() != 0 {
		t.Fatal("Full bypassed account grants")
	}
}

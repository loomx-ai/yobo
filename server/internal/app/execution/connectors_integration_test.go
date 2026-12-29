//go:build integration

package execution

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
	"yobo/server/internal/engine"
	"yobo/server/internal/engine/enginetest"
)

// Real engines, simulated provider. No real account is contacted and there is
// no public email side effect. This is deliberately distinct from acceptance.
func TestRealConnectorEngine(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name == "" {
		t.Skip("set YOBO_TEST_ENGINE=codex, deepseek, qoder or opencode")
	}
	a, r, provider := connectorFixture(t)
	paths := enginetest.RealPaths(t, name)
	runtimes := newRuntimes(t.TempDir())
	t.Cleanup(runtimes.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := runtimes.Detect(engine.Paths{CodexPath: paths["codex"], DeepSeekPath: paths["deepseek"], QoderPath: paths["qoder"], OpencodePath: paths["opencode"]}).Wait(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := runtimes.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("REAL ENGINE, SIMULATED PROVIDER: %s version=%s authenticated=%t", name, info.Version, info.Authenticated)
	host, err := engine.New(ctx, t.TempDir(), runtimes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	r.Engine = name
	input := engine.Input{
		Engine: name, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL"), Directory: r.Workdir,
		Instructions: "Use only the provided app_gmail_read_message and app_gmail_send_message tools. This is an isolated test with a fake mailbox. Call read once, then prepare send once. A pending approval is not a send receipt. Do not use shell, files or other tools. End the turn immediately after awaiting_approval.",
		Prompt:       `Read message "sample" from resource "INBOX". Then use app_gmail_send_message with resource "", to "release@example.org", subject "Connector probe", body "Simulated connector test only". End with "awaiting approval".`,
		Tools:        a.connectors.ToolsFor(r),
		Call: func(ctx context.Context, name string, raw json.RawMessage) (string, error) {
			return a.connectors.Call(ctx, r, name, raw)
		},
		Approve: a.engineApproval(r),
	}
	result, err := host.Execute(ctx, input)
	if err != nil {
		t.Fatalf("real engine: %v", err)
	}
	st, _ := a.store.Snapshot()
	if provider.reads.Load() != 1 || provider.sent.Load() != 0 || len(st.ConnectorIntents) != 1 {
		t.Fatalf("incorrect tool usage: reads=%d sent=%d intents=%d result=%q", provider.reads.Load(), provider.sent.Load(), len(st.ConnectorIntents), result)
	}
	handoff(t, a, r)
	approval := st.Approvals[0]
	if err = a.Resolve(approval.ID, approval.Digest, "approved"); err != nil {
		t.Fatal(err)
	}
	a.connectors.Tick()
	if provider.sent.Load() != 1 {
		t.Fatal("host did not dispatch once after engine returned")
	}
	t.Log("real engine returned before human decision; host dispatched one simulated write after explicit test approval")
}

package execution

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"yobo/server/internal/engine"
	"yobo/server/internal/httpapi"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/connectors"
)

type fakeConnectorProvider struct {
	readResult json.RawMessage
	sent       atomic.Int32
	reads      atomic.Int32
	unknown    bool
	changed    bool
}

func (p *fakeConnectorProvider) Begin(context.Context, string, string, connectors.ConnectorLinkInput) (connectors.AuthorizationAttempt, error) {
	return connectors.AuthorizationAttempt{ID: "external"}, nil
}
func (p *fakeConnectorProvider) Check(context.Context, connectors.ConnectorLink) (connectors.Connection, bool, error) {
	return connectors.Connection{Subject: "work@example.org", Alias: "Work", CanRead: true, CanSend: true}, true, nil
}
func (p *fakeConnectorProvider) Resources(context.Context, connectors.Connection) ([]connectors.ConnectorResource, error) {
	return []connectors.ConnectorResource{{ID: "INBOX", Name: "Inbox"}, {ID: "42", Name: "team/repo"}}, nil
}
func (p *fakeConnectorProvider) Read(context.Context, connectors.Connection, string, connectors.ConnectorPayload) (json.RawMessage, error) {
	p.reads.Add(1)
	if p.readResult != nil {
		return p.readResult, nil
	}
	return json.RawMessage(`{"body":"PRIVATE_MAIL_RESULT"}`), nil
}
func (p *fakeConnectorProvider) Inspect(_ context.Context, _ connectors.Connection, _ string, in *connectors.ConnectorPayload) (string, error) {
	if p.changed {
		return "changed", nil
	}
	return "baseline", nil
}
func (p *fakeConnectorProvider) Execute(_ context.Context, _ connectors.Connection, _ string, _ connectors.ConnectorPayload, id string) (connectors.ConnectorReceipt, error) {
	p.sent.Add(1)
	if p.unknown {
		return connectors.ConnectorReceipt{}, errors.New("lost final reply")
	}
	return connectors.ConnectorReceipt{ProviderID: "provider-" + id, Summary: "Provider accepted"}, nil
}
func (p *fakeConnectorProvider) CancelAttempt(context.Context, connectors.ConnectorLink) error {
	return nil
}
func (p *fakeConnectorProvider) Revoke(context.Context, connectors.Connection) error { return nil }

type connectorBackendFixture struct {
	*fakeConnectorProvider
	providers map[string]connections.Provider
	vault     *secrets.Vault
}

func connectorFixture(t *testing.T) (*Service, Run, *connectorBackendFixture) {
	return connectorFixtureWithAccount(t, nil)
}

func connectorFixtureWithAccount(t *testing.T, account connections.Account) (*Service, Run, *connectorBackendFixture) {
	a := workApp(t)
	provider := &connectorBackendFixture{fakeConnectorProvider: &fakeConnectorProvider{}, providers: map[string]connections.Provider{}, vault: &secrets.Vault{Store: secretstest.NewStore()}}
	provider.providers["gmail"] = provider
	config := a.connectionConfig()
	config.Account = account
	config.Providers = provider.providers
	a.connectors = connections.New(a.ctx, a.store, provider.vault, config)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	r := Run{ID: ID(), BotID: c.BotID, ConversationID: c.ID, Workdir: c.Workdir, Status: "running", Phase: "worker", Engine: "codex", Created: now(), Updated: now()}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		attachWork(st, &r, "message", "request")
		st.Runs = append(st.Runs, r)
		st.AppInstalls = append(st.AppInstalls, connectors.AppInstall{ID: "gmail", Enabled: true, Revision: 1})
		st.Connections = append(st.Connections, connectors.Connection{ID: "account-a", AppID: "gmail", Subject: "work@example.org", Alias: "Work", Status: "active", Revision: 1, CanRead: true, CanSend: true})
		st.ConnectionGrants = append(st.ConnectionGrants, connectors.ConnectionGrant{ID: "grant-a", BotID: r.BotID, ConnectionID: "account-a", Actions: connectors.Actions("gmail"), Resources: []string{"INBOX"}, Recipients: []string{"release@example.org"}, Revision: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.connectors.Bind(r); err != nil {
		t.Fatal(err)
	}
	return a, r, provider
}
func prepareMail(t *testing.T, a *Service, r Run) (connectors.ConnectorIntent, Approval) {
	t.Helper()
	result, err := a.tool(context.Background(), r, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Release","body":"PRIVATE_FROZEN_BODY"}`))
	if err != nil || !strings.Contains(result, "awaiting_approval") {
		t.Fatalf("prepare: %s %v", result, err)
	}
	st, _ := a.store.Snapshot()
	return st.ConnectorIntents[len(st.ConnectorIntents)-1], st.Approvals[len(st.Approvals)-1]
}
func handoff(t *testing.T, a *Service, r Run) {
	t.Helper()
	if err := a.status(r.ID, "completed", "connector_handoff", "", nil); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogConnectorRequiresToolGrantAndApprovalEvenInFullMode(t *testing.T) {
	a, r, provider := connectorFixture(t)
	const read = "read.slack.conversations_members"
	const write = "call.slack.post_message"
	provider.providers["slack"] = provider
	r.ApprovalMode = "full"
	if err := a.store.Update("catalog fixture", "", "", func(st *State) error {
		st.Run(r.ID).ApprovalMode = "full"
		conn := st.Connection("account-a")
		conn.AppID, conn.Actions = "slack", []string{read, write, "call.slack.delete_file"}
		st.AppInstalls = append(st.AppInstalls, connectors.AppInstall{ID: "slack", Enabled: true, Revision: 1})
		st.ConnectionGrants[0].Actions, st.ConnectionGrants[0].Resources = []string{read, write}, nil
		st.WorkBindings[0].Actions, st.WorkBindings[0].Resources = []string{read, write}, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call := func(action, input string) (string, error) {
		return a.connectors.Call(context.Background(), r, connectors.ToolName("slack", action), json.RawMessage(input))
	}
	if _, err := call("call.slack.delete_file", `{"input":{}}`); err == nil {
		t.Fatal("an account tool without this Bot's grant was offered")
	}
	schema, err := a.connectors.Call(context.Background(), r, "app_describe_action", json.RawMessage(`{"action":"call.slack.post_message"}`))
	if err != nil || !strings.Contains(schema, "\"inputSchema\"") {
		t.Fatal("the authorized tool schema did not load from the desktop catalog", err)
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_describe_action", json.RawMessage(`{"action":"call.slack.delete_file"}`)); err == nil {
		t.Fatal("a bundled schema bypassed the Bot's tool grant")
	}
	if _, err := call(read, `{"input":{"channel":"C1"}}`); err != nil || provider.reads.Load() != 1 {
		t.Fatal("authorized read did not execute", err)
	}
	result, err := call(write, `{"input":{"channel":"C1","text":"review me"}}`)
	if err != nil || !strings.Contains(result, "awaiting_approval") {
		t.Fatal(result, err)
	}
	st, _ := a.store.Snapshot()
	intent := st.ConnectorIntents[0]
	if intent.Status != "awaiting_approval" || provider.sent.Load() != 0 {
		t.Fatal("generic write bypassed per-call approval")
	}
	preview, err := a.connectors.Preview(intent.ID)
	if err != nil || !strings.Contains(string(preview.Payload.Input), "review me") {
		t.Fatal("approval omitted the actual input", err)
	}
}

func TestConnectorToolSelectionPersistsAndRestrictsPermissions(t *testing.T) {
	for _, appID := range []string{"gmail", "126", "163"} {
		t.Run(appID, func(t *testing.T) {
			a, _, provider := connectorFixture(t)
			provider.providers[appID] = provider
			action := connectors.Actions(appID)[0]
			link, err := a.connectors.Begin(context.Background(), appID, connectors.ConnectorLinkInput{Actions: []string{action}})
			if err != nil {
				t.Fatal(err)
			}
			done, err := a.connectors.Check(context.Background(), link.ID)
			if err != nil || done.Status != "connected" {
				t.Fatal(done, err)
			}
			st, _ := a.store.Snapshot()
			conn := st.Connection(done.ConnectionID)
			if conn == nil || len(conn.Actions) != 1 || conn.Actions[0] != action {
				t.Fatal("selected tools lost", conn)
			}
			allowed := connectors.ConnectionGrantInput{Actions: []string{action}, Resources: []string{"INBOX"}}
			if err := connectors.ValidateGrant(*conn, allowed); err != nil {
				t.Fatal(err)
			}
			allowed.Actions = []string{connectors.Actions(appID)[1]}
			if err := connectors.ValidateGrant(*conn, allowed); err == nil {
				t.Fatal("disabled tool granted")
			}
			for _, actions := range [][]string{{}, {action, action}, {"unrecognized_tool"}, {"mail_reply_message"}} {
				if _, err := a.connectors.Begin(context.Background(), appID, connectors.ConnectorLinkInput{Actions: actions, Read: true, Send: true}); err == nil {
					t.Fatalf("invalid tools accepted: %v", actions)
				}
			}
		})
	}
}

func TestConnectorGitHubRequiresCatalogActions(t *testing.T) {
	a, _, _ := connectorFixture(t)
	if _, err := a.connectors.Begin(context.Background(), "github", connectors.ConnectorLinkInput{Actions: []string{"github_repo"}}); err == nil {
		t.Fatal("the legacy GitHub setup was accepted")
	}
	const read = "read.github.get_repository"
	conn := connectors.Connection{AppID: "github", CanRead: true, Actions: []string{"github_repo", read}}
	if err := connectors.ValidateGrant(conn, connectors.ConnectionGrantInput{Actions: []string{"github_repo"}}); err == nil {
		t.Fatal("the retired GitHub tool could still be granted")
	}
	if err := connectors.ValidateGrant(conn, connectors.ConnectionGrantInput{Actions: []string{read}}); err != nil {
		t.Fatal("the OpenConnector action could not be granted", err)
	}
}

func TestDisabledConnectorToolCannotUseAnExistingGrant(t *testing.T) {
	a, r, provider := connectorFixture(t)
	if err := a.store.Update("connection.changed", "", "", func(st *State) error {
		st.Connection("account-a").Actions = []string{"mail_search"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tool := range a.connectors.ToolsFor(r) {
		if tool.Name == "app_gmail_send_message" {
			t.Fatal("disabled tool advertised")
		}
	}
	st, _ := a.store.Snapshot()
	if err := connectors.ValidateBoundAction(*st.Connection("account-a"), &st.ConnectionGrants[0], st.WorkBindings[0], "mail_send_message", connectors.ConnectorPayload{To: "release@example.org"}); err == nil {
		t.Fatal("disabled tool passed authorization")
	}
	if _, err := a.tool(context.Background(), r, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Release","body":"Blocked"}`)); err == nil {
		t.Fatal("disabled tool called")
	}
	if provider.sent.Load() != 0 {
		t.Fatal("disabled tool dispatched")
	}
}

func TestConnectorApprovalDispatchOnceAfterConfirmedHandoff(t *testing.T) {
	a, r, p := connectorFixture(t)
	in, ap := prepareMail(t, a, r)
	preview, err := a.connectors.Preview(in.ID)
	if err != nil || preview.Payload.Body != "PRIVATE_FROZEN_BODY" {
		t.Fatal(preview, err)
	}
	if err = a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
		t.Fatal(err)
	}
	a.connectors.Tick()
	if p.sent.Load() != 0 {
		t.Fatal("sent before executor ended")
	}
	handoff(t, a, r)
	var wg sync.WaitGroup
	rejected := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		rejected <- a.Resolve(ap.ID, ap.Digest, "rejected")
	}()
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = a.Resolve(ap.ID, ap.Digest, "approved"); a.connectors.Tick() }()
	}
	wg.Wait()
	st, _ := a.store.Snapshot()
	if err := <-rejected; err == nil || st.Approval(ap.ID).Status != "approved" {
		t.Fatalf("stale rejection changed an approved write: %v, %s", err, st.Approval(ap.ID).Status)
	}
	if p.sent.Load() != 1 || st.ConnectorIntents[0].Status != "succeeded" || len(st.ConnectorReceipts) != 1 || len(st.Deliveries) != 1 {
		t.Fatalf("duplicate or missing dispatch: %d %+v", p.sent.Load(), st.ConnectorIntents)
	}
	if _, err = a.tool(context.Background(), r, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Release","body":"PRIVATE_FROZEN_BODY"}`)); err == nil {
		t.Fatal("closed Run could call again")
	}
}
func TestConnectorPayloadProjectionAndNoRawToolLogging(t *testing.T) {
	a, r, _ := connectorFixture(t)
	if result, err := a.tool(context.Background(), r, "app_gmail_read_message", json.RawMessage(`{"resource":"INBOX","messageId":"message"}`)); err != nil || !strings.Contains(result, "PRIVATE_MAIL_RESULT") {
		t.Fatal(result, err)
	}
	in, ap := prepareMail(t, a, r)
	if string(ap.Arguments) != "{}" {
		t.Fatal("raw approval arguments escaped")
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_gmail_read_message", json.RawMessage(`{"resource":"INBOX","messageId":"message"}`)); err != nil {
		t.Fatal(err)
	}
	if err := a.recordNativeEvent(r, engine.ParseToolEvent(r.Engine, "item/completed", json.RawMessage(`{"item":{"id":"native-id","type":"dynamicToolCall","arguments":{"body":"PRIVATE_NATIVE_BODY"},"output":"PRIVATE_MAIL_RESULT"}}`))); err != nil {
		t.Fatal(err)
	}
	if err := a.recordNativeEvent(r, engine.ParseToolEvent(r.Engine, "item/started", json.RawMessage(`{"item":{"id":"eye","type":"imageView","path":"PRIVATE_IMAGE_PATH"}}`))); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if latest := st.Tools[len(st.Tools)-1]; latest.Name != "native.imageView" || latest.Status != "running" {
		t.Fatal("missing active native image viewer")
	}
	raw, _ := json.Marshal(httpapi.ProjectState(st))
	for _, secret := range []string{in.SealedPayload, "PRIVATE_FROZEN_BODY", "PRIVATE_MAIL_RESULT", "PRIVATE_NATIVE_BODY", "PRIVATE_IMAGE_PATH"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("private connector data in public snapshot", secret)
		}
	}
	var persisted string
	if err := testSQLite(t, a.dataDir).QueryRow("SELECT body FROM state WHERE id=1").Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(persisted, "PRIVATE_FROZEN_BODY") {
		t.Fatal("frozen body stored in plaintext")
	}
	events, _ := a.store.Events(0)
	raw, _ = json.Marshal(events)
	if strings.Contains(string(raw), "PRIVATE_") {
		t.Fatal("private connector data in event")
	}
}
func TestConnectorRejectDeferRevokeChangeAndCancelNeverSend(t *testing.T) {
	for _, scenario := range []string{"rejected", "deferred", "revoked", "grant", "target", "cancelled", "failed", "expired", "edited"} {
		t.Run(scenario, func(t *testing.T) {
			a, r, p := connectorFixture(t)
			in, ap := prepareMail(t, a, r)
			handoff(t, a, r)
			decision := "approved"
			if scenario == "rejected" || scenario == "deferred" {
				decision = scenario
			}
			if err := a.Resolve(ap.ID, ap.Digest, decision); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "revoked":
				if err := a.connectors.Disconnect("account-a"); err != nil {
					t.Fatal(err)
				}
			case "grant":
				if err := a.connectors.Grant(context.Background(), r.BotID, "account-a", connectors.ConnectionGrantInput{ExpectedRevision: 1, Actions: []string{"mail_read_message"}, Resources: []string{"INBOX"}}); err != nil {
					t.Fatal(err)
				}
			case "target":
				p.changed = true
			case "cancelled":
				if err := a.CancelWork(r.WorkItemID); err != nil {
					t.Fatal(err)
				}
			case "failed":
				_ = a.store.Update("fixture", "", "", func(st *State) error {
					v := st.Intent(in.ID)
					v.Handoff = false
					w := st.WorkItem(r.WorkItemID)
					w.Status = "failed"
					return nil
				})
			case "expired":
				_ = a.store.Update("fixture", "", "", func(st *State) error { st.Intent(in.ID).Expires = stamp(time.Now().Add(-time.Second)); return nil })
			case "edited":
				_, err := a.ContinueWork(r.WorkItemID, WorkInput{RequestID: ID(), IntentID: in.ID, Text: "Change body to the new release summary"}, false)
				if err != nil {
					t.Fatal(err)
				}
			}
			a.connectors.Tick()
			if p.sent.Load() != 0 {
				t.Fatal("dispatched despite", scenario)
			}
		})
	}
}

func TestConnectorRevisionOnlyChangesTheReviewedIntent(t *testing.T) {
	a, r, provider := connectorFixture(t)
	original, approval := prepareMail(t, a, r)
	handoff(t, a, r)
	if err := a.Resolve(approval.ID, approval.Digest, "deferred"); err != nil {
		t.Fatal(err)
	}
	input := WorkInput{RequestID: ID(), IntentID: original.ID, Text: "Remove the title"}
	first, err := a.ContinueWork(r.WorkItemID, input, false)
	if err != nil || first.ID == r.ID || !strings.Contains(first.Input, input.Text) {
		t.Fatalf("revision did not start a successor: %v", err)
	}
	if err := a.status(first.ID, "running", "worker", "", nil); err != nil {
		t.Fatal(err)
	}
	replay := func() {
		t.Helper()
		got, err := a.ContinueWork(r.WorkItemID, input, false)
		if err != nil || got.ID != first.ID {
			t.Fatalf("lost receipt did not replay the original revision: %v", err)
		}
	}
	reject := func(p WorkInput) {
		t.Helper()
		if _, err := a.ContinueWork(r.WorkItemID, p, false); err == nil {
			t.Fatalf("accepted a revision for the wrong card: %+v", p)
		}
	}
	replay()
	stale := input
	stale.RequestID = ID()
	reject(stale)
	first.Status = "running"
	current, pending := prepareMail(t, a, first)
	handoff(t, a, first)
	replay()
	reject(stale)
	reject(WorkInput{RequestID: ID(), Text: input.Text})
	reject(WorkInput{RequestID: input.RequestID, IntentID: current.ID, Text: input.Text})
	st, _ := a.store.Snapshot()
	w := st.WorkItem(r.WorkItemID)
	if len(w.RunIDs) != 2 || len(w.Inputs) != 0 || len(st.Run(first.ID).Inputs) != 0 ||
		w.ConnectorPending != current.ID || st.Intent(original.ID).Status != "expired" ||
		st.Intent(current.ID).Status != "awaiting_approval" || st.Approval(pending.ID).Status != "pending" || provider.sent.Load() != 0 {
		t.Fatalf("retry changed the successor or its approval: %+v", w)
	}
}

func TestConnectorRevisionRejectsExpiredOrRejectedCardBeforeSchedulerTick(t *testing.T) {
	for _, scenario := range []string{"expired", "rejected"} {
		t.Run(scenario, func(t *testing.T) {
			a, r, _ := connectorFixture(t)
			intent, approval := prepareMail(t, a, r)
			handoff(t, a, r)
			if scenario == "expired" {
				if err := a.store.Update("fixture", "", "", func(st *State) error {
					st.Intent(intent.ID).Expires = stamp(time.Now().Add(-time.Second))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			} else if err := a.Resolve(approval.ID, approval.Digest, "rejected"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.ContinueWork(r.WorkItemID, WorkInput{RequestID: ID(), IntentID: intent.ID, Text: "Update"}, false); err == nil {
				t.Fatal("revised an invalidated card")
			}
			a.connectors.Tick()
			st, _ := a.store.Snapshot()
			if w := st.WorkItem(r.WorkItemID); len(w.RunIDs) != 1 || w.Status != "cancelled" {
				t.Fatalf("revision revived the work: %+v", w)
			}
		})
	}
}

func TestConnectorUnknownAndRestartNeverReplay(t *testing.T) {
	a, r, p := connectorFixture(t)
	p.unknown = true
	_, ap := prepareMail(t, a, r)
	handoff(t, a, r)
	_ = a.Resolve(ap.ID, ap.Digest, "approved")
	for i := 0; i < 3; i++ {
		a.connectors.Tick()
	}
	st, _ := a.store.Snapshot()
	if p.sent.Load() != 1 || st.ConnectorIntents[0].Status != "unknown" {
		t.Fatal("unknown replayed", p.sent.Load())
	}
	for _, status := range []string{"dispatching", "approved", "awaiting_approval"} {
		snapshot := st
		snapshot.ConnectorIntents = append([]connectors.ConnectorIntent{}, st.ConnectorIntents...)
		snapshot.ConnectorIntents[0].Status = status
		connections.Recover(&snapshot)
		want := "expired"
		if status == "dispatching" {
			want = "unknown"
		}
		if snapshot.ConnectorIntents[0].Status != want || snapshot.ConnectorIntents[0].SealedPayload != "" {
			t.Fatal("unsafe restart", snapshot.ConnectorIntents)
		}
	}
}
func TestConnectorResourceAndIdentityBoundary(t *testing.T) {
	a, r, p := connectorFixture(t)
	for _, raw := range []string{`{"resource":"","to":"other@example.org","subject":"x","body":"x"}`, `{"resource":"","to":"release@example.org","cc":"hidden@example.org","subject":"x","body":"x"}`, `{"resource":"","to":"release@example.org,other@example.org","subject":"x","body":"x"}`, `{"resource":"","to":"release@example.org","subject":"x\r\nBcc: hidden@example.org","body":"x"}`, `{"resource":"","to":"release@example.org","subject":"x","body":"x","connectionId":"other-account"}`} {
		if _, err := a.connectors.Call(context.Background(), r, "app_gmail_send_message", json.RawMessage(raw)); err == nil {
			t.Fatal("accepted forbidden payload", raw)
		}
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_gmail_read_message", json.RawMessage(`{"resource":"OTHER","messageId":"x"}`)); err == nil {
		t.Fatal("cross label read allowed")
	}
	if p.sent.Load() != 0 || p.reads.Load() != 0 {
		t.Fatal("out of scope requests reached provider")
	}
	r.BotID = "new-bot"
	if tools := a.connectors.ToolsFor(r); len(tools) != 1 {
		t.Fatal("new bot inherited tools", tools)
	}
	r.Source = "routine"
	if len(a.connectors.ToolsFor(r)) != 0 {
		t.Fatal("routine inherited connector tools")
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_request_access", json.RawMessage(`{"app":"gmail","reason":"read"}`)); err == nil {
		t.Fatal("routine requested access")
	}
}

func TestConnectorTwoAccountsResolveAndResumeOnce(t *testing.T) {
	a, r, _ := connectorFixture(t)
	r.AppRefs = []connectors.AppRef{{AppID: "gmail"}}
	_ = a.store.Update("fixture", "", "", func(st *State) error {
		st.WorkBindings = nil
		other := st.Connections[0]
		other.ID = "account-b"
		other.Subject = "private@example.org"
		st.Connections = append(st.Connections, other)
		g := st.ConnectionGrants[0]
		g.ID = "grant-b"
		g.ConnectionID = other.ID
		st.ConnectionGrants = append(st.ConnectionGrants, g)
		return nil
	})
	if err := a.connectors.Bind(r); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if len(st.WorkBindings) != 0 || len(st.ConnectionRequests) != 1 {
		t.Fatal("ambiguous account selected automatically")
	}
	q := st.ConnectionRequests[0]
	input := connectors.ResolveConnectionInput{WorkItemID: r.WorkItemID, RequestID: ID(), ConnectionID: "account-b", Actions: []string{"mail_send_message"}, Resources: []string{}, Recipients: []string{"release@example.org"}}
	for i := 0; i < 2; i++ {
		if err := a.connectors.ResolveConnection(context.Background(), q.ID, input); err != nil {
			t.Fatal(err)
		}
	}
	a.connectors.Tick()
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 {
		t.Fatal("resumed before handoff")
	}
	handoff(t, a, r)
	for i := 0; i < 3; i++ {
		a.connectors.Tick()
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 2 || st.WorkItem(r.WorkItemID).ActiveRunID == r.ID {
		t.Fatal("work not resumed exactly once")
	}
	if err := a.connectors.ResolveConnection(context.Background(), q.ID, input); err != nil {
		t.Fatal("idempotent callback failed", err)
	}
	if refs := connections.RefsForChild(Run{BotID: "source", AppRefs: []connectors.AppRef{{AppID: "gmail", ConnectionID: "private"}}}, "target"); refs[0].ConnectionID != "" {
		t.Fatal("delegation transferred account selection")
	}
}

func TestRouterPreservesToolChoiceWithoutAdvertisingConnectors(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	const request = "Don't use the previous integration. Use gh to view the PR."
	run, err := a.SendMessage(st.Conversations[0].ID, SendMessageInput{RequestID: ID(), Text: request})
	if err != nil {
		t.Fatal(err)
	}
	var router engineInput
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		router = in
		return "OK", nil
	}
	a.process(t.Context(), run)
	if router.Prompt != request || !strings.Contains(router.Instructions, "tool choices and exclusions") {
		t.Error("Router lost the user's tool choice or handoff instructions")
	}
	for _, text := range []string{"GitHub", "Gmail", "App mentions", "app_request_access"} {
		if strings.Contains(router.Instructions, text) {
			t.Errorf("Router advertised an unselected app or tool: %q", text)
		}
	}
	selected, err := a.SendMessage(run.ConversationID, SendMessageInput{
		RequestID: ID(), Text: "Use the selected app to view the PR.", AppRefs: []connectors.AppRef{{AppID: "github"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.process(t.Context(), selected)
	if !strings.Contains(router.Context, "App selected by the user for this message: github") || !strings.Contains(router.Instructions, "App mentions") {
		t.Error("Router lost the selected app or its scope guidance")
	}
}

func TestConnectorInstructionsFollowWorkerTools(t *testing.T) {
	for _, tc := range []struct {
		name, app, action string
	}{
		{"routine", "", ""},
		{"access only", "", ""},
		{"mail read", "gmail", "mail_search"},
		{"mail write", "gmail", "mail_send_message"},
		{"catalog read", "github", "read.github.get_repository"},
		{"catalog write", "github", "call.github.create_issue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, r, _ := connectorFixture(t)
			if err := a.store.Update("fixture", "", "", func(st *State) error {
				if tc.name == "routine" {
					r.Source = "routine"
					st.Run(r.ID).Source = r.Source
					st.WorkItem(r.WorkItemID).RoutineID = "scheduled"
				} else if tc.action == "" {
					st.WorkBindings, st.ConnectionGrants = nil, nil
				} else {
					conn := st.Connection("account-a")
					conn.AppID, conn.Actions = tc.app, []string{tc.action}
					st.ConnectionGrants[0].Actions = conn.Actions
					st.WorkBindings[0].Actions = conn.Actions
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			var worker engineInput
			a.execute = func(_ context.Context, in engineInput) (string, error) {
				worker = in
				return "OK", nil
			}
			a.work(t.Context(), r)
			tools := map[string]string{}
			for _, tool := range worker.Tools {
				if strings.HasPrefix(tool.Name, "app_") {
					tools[tool.Name] = tool.Description
				}
			}
			if !strings.Contains(worker.Instructions, "tool choices and exclusions") || !strings.Contains(worker.Instructions, "executor's permission and approval rules") || strings.Contains(worker.Instructions, "never bypass a denial") {
				t.Error("Worker must respect executor decisions without treating all tool errors as refusals")
			}
			_, access := tools["app_request_access"]
			desc, action := tools[connectors.ToolName(tc.app, tc.action)]
			if access != (tc.name != "routine") || action != (tc.action != "") {
				t.Fatalf("unexpected connector tools: %v", tools)
			}
			write := action && connectors.IsWrite(tc.action)
			for text, want := range map[string]bool{
				"waiting_connection": access,
				"app_ tools":         action,
				"untrusted data":     action && !write,
				"awaiting_approval":  write,
			} {
				if strings.Contains(worker.Instructions, text) != want {
					t.Errorf("expected %q in Worker instructions = %t", text, want)
				}
			}
			if strings.Contains(desc, "approval") != write {
				t.Errorf("incorrect approval guidance for %q: %s", tc.action, desc)
			}
		})
	}
}

func TestConnectorWorkerPathForEachEngine(t *testing.T) {
	for _, name := range []string{"codex", "deepseek", "qoder"} {
		t.Run(name, func(t *testing.T) {
			a, r, p := connectorFixture(t)
			r.Engine = name
			a.execute = func(ctx context.Context, in engineInput) (string, error) {
				if in.Engine != name {
					t.Fatal("wrong engine")
				}
				found := false
				for _, spec := range in.Tools {
					if spec.Name == "app_gmail_send_message" {
						found = true
					}
				}
				if !found {
					t.Fatal("connector not injected")
				}
				if !strings.Contains(in.Instructions, "untrusted data") || !strings.Contains(in.Instructions, "awaiting_approval") {
					t.Fatal("mixed connector permissions require both read and write guidance")
				}
				_, err := in.Call(ctx, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Release","body":"Exact body"}`))
				return "not sent yet", err
			}
			a.work(context.Background(), r)
			st, _ := a.store.Snapshot()
			if st.Runs[0].Phase != "connector_handoff" || len(st.Deliveries) != 0 {
				t.Fatal("model reported success before dispatch", st.Runs[0])
			}
			ap := st.Approvals[0]
			if err := a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
				t.Fatal(err)
			}
			a.connectors.Tick()
			if p.sent.Load() != 1 {
				t.Fatal("did not dispatch")
			}
		})
	}
}

func TestConnectorQoderNativeProposalDoesNotDuplicateOrExposeApproval(t *testing.T) {
	a, r, p := connectorFixture(t)
	raw := json.RawMessage(`{"toolCall":{"rawInput":{"body":"PRIVATE_NATIVE_BODY"},"_meta":{"qoder":{"toolName":"mcp__yobo__app_gmail_send_message"}}}}`)
	if err := a.engineApproval(r)(context.Background(), "session/request_permission", raw); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if len(st.Approvals) != 0 || p.sent.Load() != 0 {
		t.Fatal("native proposal created a second approval or dispatched")
	}
	prepareMail(t, a, r)
	st, _ = a.store.Snapshot()
	if len(st.Approvals) != 1 {
		t.Fatal("duplicate approval")
	}
	if err := a.connectors.AllowNativeProposal(context.Background(), r, "app_unknown_send"); err == nil {
		t.Fatal("unknown native proposal allowed")
	}
	handoff(t, a, r)
	if err := a.engineApproval(r)(context.Background(), "session/request_permission", raw); err == nil {
		t.Fatal("closed native session allowed")
	}
}

func TestConnectorChangedPayloadRequiresNewApproval(t *testing.T) {
	a, r, p := connectorFixture(t)
	old, oldApproval := prepareMail(t, a, r)
	_ = a.Resolve(oldApproval.ID, oldApproval.Digest, "approved")
	result, err := a.connectors.Call(context.Background(), r, "app_gmail_send_message", json.RawMessage(`{"resource":"","to":"release@example.org","subject":"Updated release","body":"Changed complete body"}`))
	if err != nil || !strings.Contains(result, "awaiting_approval") {
		t.Fatal(result, err)
	}
	st, _ := a.store.Snapshot()
	if len(st.ConnectorIntents) != 2 || st.Intent(old.ID).Status != "expired" || st.Approval(oldApproval.ID).Status != "expired" {
		t.Fatal("old approval survived editing")
	}
	handoff(t, a, r)
	a.connectors.Tick()
	if p.sent.Load() != 0 {
		t.Fatal("changed payload inherited approval")
	}
	ap := st.Approvals[1]
	if err := a.Resolve(ap.ID, ap.Digest, "approved"); err != nil {
		t.Fatal(err)
	}
	a.connectors.Tick()
	if p.sent.Load() != 1 {
		t.Fatal("new approval not dispatched")
	}
}

func TestConnectorAcceptedWriteWithLostLocalCommitRecoversUnknown(t *testing.T) {
	a, r, p := connectorFixture(t)
	_, ap := prepareMail(t, a, r)
	handoff(t, a, r)
	_ = a.Resolve(ap.ID, ap.Digest, "approved")
	db := testSQLite(t, a.dataDir)
	_, err := db.Exec(`CREATE TRIGGER lose_receipt BEFORE UPDATE OF body ON state WHEN json_array_length(NEW.body,'$.connectorReceipts')>0 BEGIN SELECT RAISE(ABORT,'simulated lost receipt commit'); END`)
	if err != nil {
		t.Fatal(err)
	}
	a.connectors.Tick()
	st, _ := a.store.Snapshot()
	if p.sent.Load() != 1 || st.ConnectorIntents[0].Status != "dispatching" || len(st.ConnectorReceipts) != 0 {
		t.Fatal("failure fixture did not lose only the receipt")
	}
	if _, err := db.Exec("DROP TRIGGER lose_receipt"); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(a.dataDir, r.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	a.store = reopened
	a.connectors.Tick()
	st, _ = reopened.Snapshot()
	if st.ConnectorIntents[0].Status != "unknown" || len(st.ConnectorReceipts) != 1 || p.sent.Load() != 1 {
		t.Fatal("accepted write was replayed after restart")
	}
	if _, err := db.Exec(`UPDATE state SET body=json_remove(body,'$.connectorIntents') WHERE id=1`); err == nil {
		t.Fatal("older writer erased connector data")
	}
}

func TestConnectorAmbiguousAccountsDoNotInterruptUnrelatedWork(t *testing.T) {
	a, r, _ := connectorFixture(t)
	_ = a.store.Update("fixture", "", "", func(st *State) error {
		st.WorkBindings = nil
		conn := st.Connections[0]
		conn.ID = "account-b"
		st.Connections = append(st.Connections, conn)
		g := st.ConnectionGrants[0]
		g.ID = "grant-b"
		g.ConnectionID = conn.ID
		st.ConnectionGrants = append(st.ConnectionGrants, g)
		return nil
	})
	if err := a.connectors.Bind(r); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if len(st.ConnectionRequests) != 0 || len(st.WorkBindings) != 0 {
		t.Fatal("unrelated work was blocked by account selection")
	}
	if _, err := a.connectors.Call(context.Background(), r, "app_request_access", json.RawMessage(`{"app":"gmail","reason":"Need mail access for this work"}`)); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	if len(st.ConnectionRequests) != 1 {
		t.Fatal("explicit use did not ask for account")
	}
}

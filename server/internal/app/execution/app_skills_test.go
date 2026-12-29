package execution

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"yobo/server/internal/connectors"
)

func TestAppSkillUsesOnlySelectedAccountAndBotGrant(t *testing.T) {
	a, r, provider := connectorFixture(t)
	ctx := context.Background()
	provider.providers["github"] = provider
	skill := connectors.AppSkill{ID: "fixture-skill", Actions: []string{"read.github.get_pull_request", "read.github.list_pull_request_files"}}
	a.skills = connectors.NewSkillCatalog(map[string][]connectors.AppSkill{"github": {skill}})
	r.AppRefs = []connectors.AppRef{{AppID: "github", ConnectionID: "gh-a", SkillID: skill.ID}}
	other := "other-bot"
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: other, Name: "Other"})
		st.WorkBindings = nil
		st.AppInstalls = append(st.AppInstalls, connectors.AppInstall{ID: "github", Enabled: true})
		for _, id := range []string{"gh-a", "gh-b"} {
			st.Connections = append(st.Connections, connectors.Connection{ID: id, AppID: "github", Subject: id,
				Status: "active", CanRead: true, CanSend: true, Revision: 1,
				Actions: append(append([]string{}, skill.Actions...), "call.github.create_issue")})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		bot, account string
		actions      []string
	}{
		{r.BotID, "gh-a", append(append([]string{}, skill.Actions...), "call.github.create_issue")},
		{r.BotID, "gh-b", skill.Actions[:1]},
		{other, "gh-a", skill.Actions[:1]},
	} {
		if err := a.connectors.Grant(ctx, test.bot, test.account, connectors.ConnectionGrantInput{Actions: test.actions}); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := a.store.Snapshot()
	if err := a.skills.Validate(&st.LocalState, other, r.AppRefs); err == nil {
		t.Fatal("second Bot inherited the first Bot's tools")
	}
	wrong := []connectors.AppRef{{AppID: "github", ConnectionID: "gh-b", SkillID: skill.ID}}
	if err := a.skills.Validate(&st.LocalState, r.BotID, wrong); err == nil {
		t.Fatal("second account inherited the first account's tools")
	}
	if err := a.connectors.Bind(r); err != nil {
		t.Fatal(err)
	}
	name := connectors.ToolName("github", skill.Actions[0])
	payload := json.RawMessage(`{"input":{"owner":"org","repo":"repo","pull_number":1}}`)
	if _, err := a.connectors.Call(ctx, r, name, payload); err != nil {
		t.Fatal(err)
	}
	if _, err := a.connectors.Call(ctx, r, connectors.ToolName("github", "call.github.create_issue"), payload); err == nil {
		t.Fatal("read-only skill exposed a write tool")
	}
	if err := a.connectors.Disconnect("gh-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.connectors.Call(ctx, r, name, payload); err == nil || provider.reads.Load() != 1 {
		t.Fatal("revoked read reached the provider")
	}
}

func TestPureAppSkillLoadsAndUninstallsWithoutAnAccount(t *testing.T) {
	a, r, _ := connectorFixture(t)
	ctx := context.Background()
	r.AppRefs = []connectors.AppRef{{AppID: connectors.WritingAppID, SkillID: "meeting-notes"}}
	if err := a.connectors.Install(ctx, connectors.WritingAppID, true); err != nil {
		t.Fatal(err)
	}
	if err := a.connectors.Bind(r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.skills.Instructions(r.AppRefs), "owner and due date only when stated") {
		t.Fatal("bundled notes skill was not loaded")
	}
	st, _ := a.store.Snapshot()
	if len(st.ConnectionRequests) != 0 || len(st.Connections) != 1 {
		t.Fatal("pure skill requested account access")
	}
	if err := a.connectors.Install(ctx, connectors.WritingAppID, false); err != nil {
		t.Fatal(err)
	}
	if err := a.connectors.Bind(r); err == nil {
		t.Fatal("removed skill still ran")
	}
}

func TestAppSkillDraftLoadsInstructionsThroughChat(t *testing.T) {
	a := workApp(t)
	state, _ := a.store.Snapshot()
	path := "/v1/conversations/" + state.Conversations[0].ID + "/messages"
	ctx := context.Background()
	if err := a.connectors.Install(ctx, connectors.WritingAppID, true); err != nil {
		t.Fatal(err)
	}
	send := func(requestID string) int {
		return onboardingPost(a, path, `{"requestId":"`+requestID+`","text":"Notes: Priya will send the proposal tomorrow.","appRefs":[{"appId":"yobo-writing","skillId":"meeting-notes"}]}`).Code
	}
	if code := send("notes"); code != 200 {
		t.Fatal("skill draft failed to send", code)
	}
	called := false
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		called = true
		if !strings.Contains(in.Instructions, "owner and due date only when stated") || !strings.Contains(in.Prompt, "Priya will send the proposal") {
			t.Error("engine did not receive the installed skill and edited draft")
		}
		return "Action: Priya will send the proposal tomorrow.", nil
	}
	st, _ := a.store.Snapshot()
	a.process(ctx, st.Runs[len(st.Runs)-1])
	if !called {
		t.Fatal("skill did not run")
	}
	if err := a.connectors.Install(ctx, connectors.WritingAppID, false); err != nil {
		t.Fatal(err)
	}
	if code := send("removed"); code != 400 {
		t.Fatal("stale draft still loaded a removed skill", code)
	}
}

type reconnectFixture struct {
	fakeConnectorProvider
	next    connectors.Connection
	revoked []connectors.Connection
}

func (p *reconnectFixture) Check(context.Context, connectors.ConnectorLink) (connectors.Connection, bool, error) {
	return p.next, true, nil
}

func (p *reconnectFixture) Revoke(_ context.Context, conn connectors.Connection) error {
	p.revoked = append(p.revoked, conn)
	return nil
}

func TestAppReconnectPreservesAccountAndGrantsUntilVerified(t *testing.T) {
	a, r, backend := connectorFixture(t)
	ctx := context.Background()
	provider := &reconnectFixture{}
	backend.providers["gmail"] = provider
	input := connectors.ConnectorLinkInput{Read: true, Send: true, ReplaceConnectionID: "account-a"}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Connections[0].RemoteID = "old-remote"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	link := func(want string) connectors.ConnectorLinkResult {
		t.Helper()
		attempt, err := a.connectors.Begin(ctx, "gmail", input)
		if err != nil {
			t.Fatal(err)
		}
		result, err := a.connectors.Check(ctx, attempt.ID)
		if err != nil || result.Status != want {
			t.Fatalf("status = %v, error = %v", result, err)
		}
		return result
	}
	provider.next = connectors.Connection{Subject: "wrong@example.org", RemoteID: "wrong-remote", CanRead: true, CanSend: true}
	link("failed")
	provider.next = connectors.Connection{Subject: "work@example.org", RemoteID: "narrow-remote", CanRead: true}
	link("failed")
	st, _ := a.store.Snapshot()
	if c := st.Connection("account-a"); c.Status != "active" || c.RemoteID != "old-remote" || c.Revision != 1 {
		t.Fatal("failed reconnect changed the previous account", c)
	}
	provider.next = connectors.Connection{Subject: "work@example.org", RemoteID: "new-remote", CanRead: true, CanSend: true}
	if got := link("connected"); got.ConnectionID != "account-a" {
		t.Fatal("reconnect changed the stable account ID", got)
	}
	st, _ = a.store.Snapshot()
	if c := st.Connection("account-a"); c.Alias != "Work" || c.RemoteID != "new-remote" || c.Revision != 2 {
		t.Fatal("account was not replaced", c)
	}
	if g := st.ConnectionGrants[0]; g.ConnectionID != "account-a" || g.BotID != r.BotID || len(g.Actions) == 0 {
		t.Fatal("Bot grant was lost", g)
	}
	if len(provider.revoked) != 3 || provider.revoked[2].RemoteID != "old-remote" {
		t.Fatal("superseded credentials were not retired", provider.revoked)
	}
}

func TestAppAuthorizationCancellationAllowsAnotherAttempt(t *testing.T) {
	a, _, _ := connectorFixture(t)
	ctx := context.Background()
	input := connectors.ConnectorLinkInput{Read: true}
	attempt, err := a.connectors.Begin(ctx, "gmail", input)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.connectors.CancelLink(ctx, attempt.ID); err != nil {
		t.Fatal(err)
	}
	if canceled, err := a.connectors.Check(ctx, attempt.ID); err != nil || canceled.Status != "canceled" {
		t.Fatalf("canceled link = %v, error = %v", canceled, err)
	}
	next, err := a.connectors.Begin(ctx, "gmail", input)
	if err != nil {
		t.Fatal(err)
	}
	if connected, err := a.connectors.Check(ctx, next.ID); err != nil || connected.Status != "connected" {
		t.Fatalf("retried link = %v, error = %v", connected, err)
	}
}

package execution

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/state"
)

func TestRouterBotListAfterMigration(t *testing.T) {
	a := workApp(t)
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots[0].Engine = "codex"
		st.Bots = append(st.Bots, Bot{ID: "local", Name: "Local", Engine: "codex"})
		for _, phase := range []string{"recovery", "retired", "frozen"} {
			st.Bots = append(st.Bots, Bot{ID: phase, Name: "Old " + phase, Engine: "qoder"})
			c := st.EnsureBotConversation(phase)
			owner := st.MigrationOwner(phase, c.ID)
			owner.Phase = phase
			st.SetMigrationOwner(phase, owner)
		}
		st.Sync.PeerEnabled, st.Sync.PeerGroupID = true, "group"
		st.Sync.Devices = map[string]state.SyncDevice{
			"desktop": {ID: "desktop", Name: "Mini", PeerGroup: "group", PeerEnvironment: "mini", ShareEpoch: "grant"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.ReadOnly()
	const question = "Which bots do I have now?"
	run, err := a.SendMessage(st.Conversations[0].ID, SendMessageInput{RequestID: ID(), Text: question})
	if err != nil {
		t.Fatal(err)
	}
	var result string
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		if in.Prompt != question {
			t.Errorf("unexpected user input: %q", in.Prompt)
		}
		result, err = in.Call(ctx, getYoboChatContext, json.RawMessage(`{}`))
		return "Checked the current bots.", err
	}
	a.process(t.Context(), run)
	var got struct {
		Bots               []struct{ ID, Name string }
		UnavailableDevices []string
	}
	if err != nil || json.Unmarshal([]byte(result), &got) != nil || len(got.Bots) != 1 || got.Bots[0].ID != "local" ||
		strings.Contains(result, "Old ") || !slices.Equal(got.UnavailableDevices, []string{"Mini"}) {
		t.Fatalf("expected only the current local Bot and an explicit missing peer: %s (%v)", result, err)
	}
}

func TestBotDirectoryUsesCurrentOwnersAndSenderGrants(t *testing.T) {
	st := State{Bots: []Bot{{ID: "self", Name: "Assistant"}, {ID: "local", Name: "Reports"}, {ID: "old", Name: "Old name"}}}
	st.Sync.EnvironmentID, st.Sync.PeerEnabled, st.Sync.PeerGroupID, st.Sync.PeerName = "host", true, "group", "Laptop"
	st.Sync.PeerNames = map[string]string{"grant": "Office Mini"}
	peer := state.SyncDevice{ID: "desktop", Name: "Old device name", PeerGroup: "group", PeerEnvironment: "mini", ShareEpoch: "grant"}
	st.Sync.Devices = map[string]state.SyncDevice{peer.ID: peer}
	c := st.EnsureBotConversation("old")
	owner := st.MigrationOwner("old", c.ID)
	owner.Version, owner.Proof, owner.Phase = 1, "decision", "recovery"
	owner.Address = state.MigrationAddress{Environment: "mini", Conversation: "moved-chat", Bot: "moved"}
	st.SetMigrationOwner("old", owner)
	owner.Phase = "active"
	stale := owner
	stale.Version, stale.Address.Conversation = 0, "stale"
	remote := []state.PeerBot{
		{ID: "self", Name: "Assistant", IsAssistant: true},
		{ID: "stale", Name: "Outdated", ConversationID: "stale", Migration: state.MigrationSummary{Owner: stale}},
		{ID: "moved", Name: "Renamed", Engine: "codex", ConversationID: "moved-chat", Migration: state.MigrationSummary{Owner: owner}},
		{ID: "other", Name: "Reports", Engine: "qoder"},
	}
	calls := 0
	a := Service{PeerBots: func(d state.SyncDevice) ([]state.PeerBot, bool) {
		calls++
		if d.ID != peer.ID {
			t.Fatalf("unexpected peer %s", d.ID)
		}
		return remote, true
	}}
	run := Run{ID: "run", BotID: "self"}
	check := func() {
		t.Helper()
		raw := marshal(a.botDirectory(&st, run))
		var got struct {
			CurrentDevice string
			Bots          []struct {
				ID, Name, Engine, Device string
				IsAssistant, Remote      bool
			}
		}
		if json.Unmarshal([]byte(raw), &got) != nil || got.CurrentDevice != "Laptop" || len(got.Bots) != 4 ||
			got.Bots[0].ID != "local" || !got.Bots[1].IsAssistant || got.Bots[2].Name != "Renamed" ||
			got.Bots[3].Name != "Reports" || got.Bots[3].Engine != "qoder" || strings.Contains(raw, "decision") {
			t.Fatalf("wrong directory: %s", raw)
		}
		for _, b := range got.Bots[1:] {
			if b.Device != "Office Mini" || !b.Remote || b.ID != "" {
				t.Fatalf("a peer must be identified without advertising delegation IDs: %s", raw)
			}
		}
	}
	check()
	// A local turn can gain remote senders before its next tool call.
	st.Runs = []Run{{ID: run.ID, BotID: run.BotID, SyncedInput: true}}
	st.Sync.Receipts = map[string]state.SyncReceipt{"first": {OriginDeviceID: peer.ID, RunID: run.ID}}
	check()
	st.Sync.Enabled, st.Sync.SharedBots = true, []string{"local"}
	st.Sync.Devices["viewer"] = state.SyncDevice{ID: "viewer", ShareEpoch: st.Sync.ShareEpoch,
		Bots: map[string][]string{"local": {state.SyncView, state.SyncSend}}}
	st.Sync.Receipts["second"] = state.SyncReceipt{OriginDeviceID: "viewer", RunID: run.ID}
	if got := marshal(a.botDirectory(&st, run)); calls != 2 || !strings.Contains(got, "Reports") ||
		strings.Contains(got, "Mini") || strings.Contains(got, "Laptop") || strings.Contains(got, "Renamed") {
		t.Fatalf("limited share received paired device data: %s", got)
	}
	delete(st.Sync.Devices, "viewer")
	if got := marshal(a.botDirectory(&st, run)); calls != 2 || got != `{"bots":[]}` {
		t.Fatalf("revoked sender received a Bot list: %s", got)
	}
}

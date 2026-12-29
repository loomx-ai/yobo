package botconfig

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func testCommands(t *testing.T) *Commands {
	t.Helper()
	store, err := state.Open(t.TempDir(), func() state.State {
		return state.State{Bots: []bots.Bot{{ID: "personal", Name: "Yobo", Engine: "codex"}}}
	}, func(*state.State) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return &Commands{Store: store, Wake: func() {}}
}
func TestBotWritesShareModelValidation(t *testing.T) {
	a := testCommands(t)
	st, _ := a.Store.Snapshot()
	original := st.Bots[0]
	for _, model := range []string{"bad\nmodel", "bad\rmodel", "bad\x00model", strings.Repeat("x", 201)} {
		candidate := original
		candidate.Model = model
		if _, err := a.SaveBot(context.Background(), candidate); err == nil {
			t.Fatalf("full save accepted invalid model %q", model)
		}
		if _, err := a.SetBotModel(context.Background(), original.ID, bots.SetModelInput{
			ExpectedEngine: original.Engine, Engine: original.Engine, Model: model,
		}); err == nil {
			t.Fatalf("model selection accepted invalid model %q", model)
		}
		candidate.ID = ""
		if _, err := a.SaveBot(context.Background(), candidate); err == nil {
			t.Fatal("creation accepted invalid model")
		}
	}
	got, _ := a.Store.Snapshot()
	if !reflect.DeepEqual(got, st) {
		t.Fatal("invalid configuration changed durable state")
	}
	original.Model = "  chosen-model  "
	saved, err := a.SaveBot(context.Background(), original)
	if err != nil || saved.Model != "chosen-model" {
		t.Fatalf("full save did not normalize model: %+v, %v", saved, err)
	}
}

func TestUngroupedMovesWithCustomGroups(t *testing.T) {
	a := testCommands(t)
	second, err := a.CreateBotGroup(bots.CreateBotGroupInput{Name: "Second"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.CreateBotGroup(bots.CreateBotGroupInput{Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(ids ...string) {
		t.Helper()
		st, _ := a.Store.Snapshot()
		groups := bots.OrderedGroups(st.BotGroups, st.UngroupedIndex)
		got := []string{}
		for _, g := range groups {
			got = append(got, g.ID)
		}
		if !reflect.DeepEqual(got, ids) {
			t.Fatalf("wrong order: %v, want %v", got, ids)
		}
	}
	move := func(id, direction string) {
		t.Helper()
		if err := a.UpdateBotGroup(id, bots.UpdateBotGroupInput{Direction: direction}); err != nil {
			t.Fatal(err)
		}
	}
	check(first.ID, second.ID, "ungrouped")
	move("ungrouped", "down")
	check(first.ID, second.ID, "ungrouped")
	move("ungrouped", "up")
	check(first.ID, "ungrouped", second.ID)
	move(first.ID, "down")
	check("ungrouped", first.ID, second.ID)
	move("ungrouped", "up")
	check("ungrouped", first.ID, second.ID)
	move(second.ID, "up")
	check("ungrouped", second.ID, first.ID)
	move(second.ID, "up")
	check(second.ID, "ungrouped", first.ID)
	if err := a.DeleteBotGroup(second.ID); err != nil {
		t.Fatal(err)
	}
	check("ungrouped", first.ID)
}

func TestDeleteBotProtectsActiveWorkAndStopsRoutines(t *testing.T) {
	a := testCommands(t)
	if err := a.Store.Update("test", "", "", func(st *state.State) error {
		st.Bots = append(st.Bots, bots.Bot{ID: "coding", Name: "Coding"})
		st.Conversations = append(st.Conversations, chat.Conversation{ID: "coding-chat", BotID: "coding"})
		st.Routines = append(st.Routines, routines.Routine{ID: "daily", BotID: "coding", Enabled: true, StateVersion: 1, NextAt: "2099-01-01T00:00:00Z"})
		st.ConnectionGrants = append(st.ConnectionGrants, connectors.ConnectionGrant{ID: "grant", BotID: "coding"})
		st.Messages = append(st.Messages, chat.Message{ID: "history", Text: "Preserve history"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	initial, _ := a.Store.Snapshot()
	if err := a.DeleteBot(initial.Bots[0].ID); err == nil {
		t.Fatal("deleted the personal assistant")
	}
	for _, mode := range []string{"own-run", "delegated-run", "multi-delegated-run", "outgoing-run", "outgoing-connection", "waiting-input"} {
		if err := a.Store.Update("test", "", "", func(st *state.State) error {
			st.Runs, st.WorkItems = nil, nil
			switch mode {
			case "own-run":
				st.Runs = []state.Run{{BotID: "coding", Status: "running"}}
			case "delegated-run":
				st.Runs = []state.Run{{BotID: st.Bots[0].ID, TargetBotID: "coding", Status: "waiting_dependency"}}
			case "multi-delegated-run":
				st.Runs = []state.Run{{TargetBotIDs: []string{"coding"}, Status: "queued"}}
			case "outgoing-run", "outgoing-connection":
				st.Runs = []state.Run{
					{ID: "router", BotID: "coding", ConversationID: "coding-chat", Status: "completed"},
					{ID: "worker", BotID: st.Bots[0].ID, ConversationID: "coding-chat", ParentID: "router", Status: "queued"},
				}
				if mode == "outgoing-connection" {
					st.Runs[1].Status, st.Runs[1].Phase = "completed", "connector_handoff"
					st.WorkItems = []work.WorkItem{{BotID: st.Bots[0].ID, ConversationID: "coding-chat", ActiveRunID: "worker", Status: "waiting_connection"}}
				}
			case "waiting-input":
				st.WorkItems = []work.WorkItem{{BotID: "coding", Status: "waiting_input"}}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		before, seq := a.Store.Snapshot()
		if err := a.DeleteBot("coding"); err == nil {
			t.Fatalf("deleted a Bot with %s", mode)
		}
		after, afterSeq := a.Store.Snapshot()
		if !reflect.DeepEqual(before, after) || seq != afterSeq {
			t.Fatal("rejected delete mutated state")
		}
	}
	if err := a.Store.Update("test", "", "", func(st *state.State) error { st.WorkItems = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteBot("coding"); err != nil {
		t.Fatal(err)
	}
	st, _ := a.Store.Snapshot()
	if st.Bot("coding") != nil || len(st.ConnectionGrants) != 0 || !st.Routines[0].Deleted || st.Routines[0].Enabled || st.Routines[0].NextAt != "" || len(st.Messages) != 1 {
		t.Fatal("deletion did not remove identity and permissions, stop routines, and preserve history")
	}
}

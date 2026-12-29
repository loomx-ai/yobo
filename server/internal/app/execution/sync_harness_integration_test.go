//go:build integration

package execution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func TestRealCodexBotDirectory(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "codex" {
		t.Skip("set YOBO_TEST_ENGINE=codex to check Bot discovery with the installed CLI")
	}
	a := realApp(t, "codex")
	a.PeerBots = func(d state.SyncDevice) ([]state.PeerBot, bool) {
		return []state.PeerBot{{Name: "ReviewFox", Engine: "codex"}, {Name: "WeeklyOwl", Engine: "qoder"}}, d.PeerEnvironment == "mini"
	}
	if err := a.store.Update("fixture", "", "", func(st *state.State) error {
		st.Sync.PeerEnabled, st.Sync.PeerGroupID, st.Sync.PeerName = true, "group", "Laptop"
		st.Sync.Devices = map[string]state.SyncDevice{
			"peer": {ID: "peer", Name: "OfficeMini", PeerGroup: "group", PeerEnvironment: "mini", ShareEpoch: "grant"},
		}
		st.Bots = append(st.Bots, Bot{ID: "current", Name: "BuildKitten", Engine: "codex"}, Bot{ID: "old", Name: "ObsoleteBear", Engine: "codex"})
		st.EnsureBotConversation("current")
		c := st.EnsureBotConversation("old")
		owner := st.MigrationOwner("old", c.ID)
		owner.Phase = "recovery"
		st.SetMigrationOwner("old", owner)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.ReadOnly()
	r, err := a.SendMessage(st.Conversations[0].ID, SendMessageInput{RequestID: ID(), Text: "Which Bots do I have now?"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(2 * time.Minute)
	for {
		st, _ := a.store.ReadOnly()
		if result := st.Run(r.ID); result != nil && terminal(result.Status) {
			if result.Status != "completed" || result.ChatThread == "" || strings.Contains(result.Result, "ObsoleteBear") {
				t.Fatalf("unexpected chat result: %s %s", result.Status, result.Result)
			}
			for _, name := range []string{"BuildKitten", "OfficeMini", "ReviewFox", "WeeklyOwl"} {
				if !strings.Contains(result.Result, name) {
					t.Fatalf("missing %s in %s", name, result.Result)
				}
			}
			t.Logf("verified local and paired Bots in native thread %s", result.ChatThread)
			return
		}
		select {
		case <-deadline:
			t.Fatal("no Bot list within two minutes")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func TestRealCodexWorkerResultResumesChat(t *testing.T) {
	if os.Getenv("YOBO_TEST_SYNC_HARNESS") != "1" {
		t.Skip("set YOBO_TEST_SYNC_HARNESS=1 to exercise installed native sessions")
	}
	a := realApp(t, "codex")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bot, err := a.BotCommands().SaveBot(ctx, bots.Bot{Name: "Worker result acceptance", Engine: "codex", Model: os.Getenv("YOBO_TEST_CODEX_MODEL")})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	conversation := st.MainConversation(bot.ID)
	marker := "SECOND-" + ID()
	if err := os.WriteFile(filepath.Join(conversation.Workdir, "worker-items.txt"), []byte("1. first item\n2. "+marker+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wait := func(description string, ready func(state.State) bool) {
		t.Helper()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			st, _ := a.store.Snapshot()
			if ready(st) {
				return
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", description)
			}
		}
	}
	send := func(text string) Run {
		t.Helper()
		queued, err := a.SendMessage(conversation.ID, chat.SendMessageInput{RequestID: ID(), Text: text})
		if err != nil {
			t.Fatal(err)
		}
		var finished Run
		wait("the chat turn", func(st state.State) bool {
			r := st.Run(queued.ID)
			if r == nil || !terminal(r.Status) {
				return false
			}
			finished = *r
			return true
		})
		if finished.Status != "completed" || finished.ChatThread == "" || finished.ChatTurn == "" {
			t.Fatalf("chat did not complete with a native checkpoint: status=%s error=%q", finished.Status, finished.Error)
		}
		return finished
	}
	first := send("Use start_work exactly once. Have the Worker read the local file worker-items.txt with its native shell and return only the exact text of its second item. Let the Worker do the file read and acknowledge the dispatch briefly.")
	if first.Phase != "dispatched" || strings.Contains(first.Result, marker) {
		t.Fatalf("the Router should dispatch and let the Worker produce the result: phase=%s result=%q", first.Phase, first.Result)
	}
	wait("the posted Worker result", func(st state.State) bool {
		for _, delivery := range st.Deliveries {
			if delivery.Destination != conversation.ID || delivery.State != "posted" {
				continue
			}
			if r := st.Run(delivery.RunID); r == nil || r.ParentID != first.ID || !strings.Contains(delivery.Text, marker) {
				t.Fatalf("unexpected Worker delivery: status=%s error=%q text=%q", delivery.WorkStatus, delivery.WorkError, delivery.Text)
			}
			return true
		}
		return false
	})
	second := send("What exact text did the completed Worker return? Reply only with the second item's text, using the provided result without calling any tools.")
	third := send("Repeat that exact item again without using any tools.")
	for _, reply := range []Run{second, third} {
		if reply.ChatThread != first.ChatThread || !strings.Contains(reply.Result, marker) {
			t.Fatalf("same-thread follow-up did not use the Worker result: threadMatch=%t reply=%q", reply.ChatThread == first.ChatThread, reply.Result)
		}
	}
	if first.ChatTurn == second.ChatTurn || second.ChatTurn == third.ChatTurn {
		t.Fatal("a follow-up did not open a new native turn")
	}
}

func TestRealSyncHarnessSwitchAndRewind(t *testing.T) {
	if os.Getenv("YOBO_TEST_SYNC_HARNESS") != "1" {
		t.Skip("set YOBO_TEST_SYNC_HARNESS=1 to exercise installed native sessions")
	}
	a := realApp(t, "codex", "deepseek", "qoder")
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	model := func(name string) string { return os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL") }
	bot, err := a.BotCommands().SaveBot(ctx, bots.Bot{Name: "Sync acceptance", Engine: "codex", Model: model("codex")})
	if err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	conversation := st.MainConversation(bot.ID).ID
	change := func(from, to string) {
		t.Helper()
		_, err := a.BotCommands().SetBotModel(ctx, bot.ID, bots.SetModelInput{ExpectedEngine: from, Engine: to, Model: model(to)})
		if err != nil {
			t.Fatalf("switch %s to %s: %v", from, to, err)
		}
	}
	early, discarded, corrected := "SAGE-"+ID(), "EMBER-"+ID(), "MINT-"+ID()
	send := func(name, edit, text string, expect ...string) (Run, string) {
		t.Helper()
		queued, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: text, EditMessageID: edit})
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.NewTimer(90 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(75 * time.Millisecond)
		defer tick.Stop()
		for {
			snapshot, _ := a.store.Snapshot()
			run := snapshot.Run(queued.ID)
			a.mu.Lock()
			active := a.active[queued.ID] != nil
			a.mu.Unlock()
			if run != nil && terminal(run.Status) && !active {
				var messageID, response string
				for _, message := range snapshot.Messages {
					if message.RunID != run.ID {
						continue
					}
					if message.Role == "user" {
						messageID = message.ID
					}
					if message.Role == "assistant" {
						response = message.Text
					}
				}
				if run.Status != "completed" || run.Engine != name || messageID == "" {
					t.Fatalf("%s completion: state=%s engine=%s error=%s", name, run.Status, run.Engine, run.Error)
				}
				if strings.Contains(response, discarded) && !strings.Contains(text, discarded) {
					t.Fatal("reply included discarded history")
				}
				for _, marker := range expect {
					if !strings.Contains(response, marker) {
						t.Fatalf("%s missing %s in %q", name, marker, response)
					}
				}
				t.Logf("%s completed with %d expected markers and native checkpoint=%t", name, len(expect), run.ChatThread != "" && run.ChatTurn != "")
				return *run, messageID
			}
			select {
			case <-tick.C:
			case <-deadline.C:
				t.Fatalf("no %s completion in 90 seconds: %#v", name, run)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	first, _ := send("codex", "", "Remember the first token "+early+". Reply with only that token.", early)
	old, lastMessage := send("codex", "", "Remember the second token "+discarded+". Reply with only that token.", discarded)
	if old.ChatThread == "" || old.ChatThread != first.ChatThread || old.ChatTurn == "" || old.ChatTurn == first.ChatTurn {
		t.Fatalf("ordinary follow-up did not advance the original native thread: threadMatch=%t turnMatch=%t signatureMatch=%t", old.ChatThread == first.ChatThread, old.ChatTurn == first.ChatTurn, old.ChatConfiguration == first.ChatConfiguration)
	}
	change("codex", "deepseek")
	if _, err := a.SendMessage(conversation, chat.SendMessageInput{RequestID: ID(), Text: "replace the last text", EditMessageID: lastMessage}); err == nil || !strings.Contains(err.Error(), "Switch back to codex") {
		t.Fatalf("unexpected result for edit on a different Harness: %v", err)
	}
	change("deepseek", "codex")
	rewound, _ := send("codex", lastMessage, "Remember the second token "+corrected+". Reply with only the first and second tokens, in that order.", early, corrected)
	if rewound.ChatThread == "" || rewound.ChatThread == old.ChatThread || rewound.ChatTurn == old.ChatTurn {
		t.Fatal("rewind did not rebuild the edited history on a new ephemeral thread")
	}
	st, _ = a.store.Snapshot()
	for _, message := range st.Messages {
		if message.ConversationID == conversation && strings.Contains(message.Text, discarded) {
			t.Fatal("discarded text remained in visible history")
		}
	}
	if st.Run(old.ID) == nil {
		t.Fatal("rewind removed the previous execution record")
	}
	change("codex", "deepseek")
	send("deepseek", "", "From the conversation, reply with only the first and current second tokens.", early, corrected)
	change("deepseek", "qoder")
	send("qoder", "", "The following is filler:\n"+strings.Repeat("filler ", 4800)+"\nReply with only the first and current second tokens from conversation history.", early, corrected)
	change("qoder", "codex")
	returned, _ := send("codex", "", "From the history, reply with only the first and current second tokens.", early, corrected)
	if returned.ChatThread == "" || returned.ChatThread == old.ChatThread {
		t.Fatal("switch back did not create a native session from the current product history")
	}
	resumed, _ := send("codex", "", "Repeat only the two current tokens.", early, corrected)
	if resumed.ChatThread != returned.ChatThread {
		t.Fatal("follow-up did not reuse the rebuilt native session")
	}
}

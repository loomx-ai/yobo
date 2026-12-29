package app

import (
	"path/filepath"
	"reflect"
	"testing"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func TestLegacyConversationsMergeOnRestart(t *testing.T) {
	dir := t.TempDir()
	workdir := t.TempDir()
	s, err := OpenStore(dir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.Snapshot()
	old := st.Conversations[0]
	latest := chat.Conversation{ID: state.ID(), BotID: old.BotID, Workdir: filepath.Join(workdir, "latest"), Created: state.Now()}
	other := bots.Bot{ID: state.ID(), Name: "Other", Engine: "codex"}
	otherConversation := chat.Conversation{ID: state.ID(), BotID: other.ID, Workdir: workdir, Created: state.Now()}
	missing := bots.Bot{ID: state.ID(), Name: "No conversation yet", Engine: "codex"}
	r := state.Run{ID: state.ID(), ConversationID: old.ID, BotID: old.BotID, Status: "completed", Workdir: old.Workdir}
	f := state.StoredFile{File: workspace.File{ID: state.ID(), ConversationID: old.ID, RunID: r.ID, Name: "result.txt", Kind: "artifact"}, LocalPath: filepath.Join(dir, "result.txt")}
	err = s.Update("test.legacy", "", "", func(st *state.State) error {
		st.Bots = append(st.Bots, other, missing)
		st.Conversations = append(st.Conversations, latest, otherConversation)
		st.Messages = []chat.Message{
			{ID: "old", ConversationID: old.ID, Role: "user", Text: "old message"},
			{ID: "other", ConversationID: otherConversation.ID, Role: "user", Text: "private to other Bot"},
			{ID: "latest", ConversationID: latest.ID, Role: "assistant", Text: "latest reply", RunID: r.ID},
		}
		st.Runs = []state.Run{r}
		st.Files = []state.StoredFile{f}
		return nil
	})
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	var first state.State
	for i := 0; i < 2; i++ {
		reopened, err := OpenStore(dir, workdir)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := reopened.Snapshot()
		reopened.Close()
		if len(got.Conversations) != len(got.Bots) || len(got.Messages) != 3 || len(got.Runs) != 1 || len(got.Files) != 1 {
			t.Fatal("migration lost records or left multiple conversations per Bot")
		}
		current := got.EnsureBotConversation(old.BotID)
		if current.ID != latest.ID || current.Workdir != latest.Workdir || got.Messages[0].ConversationID != latest.ID || got.Messages[2].ConversationID != latest.ID || got.Messages[1].ConversationID != otherConversation.ID {
			t.Fatal("migration changed Bot boundaries or lost the latest working directory")
		}
		if got.Messages[0].Text != "old message" || got.Messages[2].Text != "latest reply" || got.Runs[0].ID != r.ID || got.Runs[0].ConversationID != latest.ID || got.Runs[0].Workdir != old.Workdir || got.Files[0].ConversationID != latest.ID || got.Files[0].LocalPath != f.LocalPath || got.Files[0].RunID != r.ID {
			t.Fatal("migration changed message content, execution snapshots or file references")
		}
		if i == 0 {
			first = got
		} else if !reflect.DeepEqual(first, got) {
			t.Fatal("repeated restarts changed the migrated conversation")
		}
	}
}

func TestExternalConversationsRemainIsolatedOnRestart(t *testing.T) {
	dir, workdir := t.TempDir(), t.TempDir()
	s, err := OpenStore(dir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.Snapshot()
	desktop := st.Conversations[0]
	external := chat.Conversation{ID: state.ID(), BotID: desktop.BotID, Source: "dingtalk", Workdir: workdir, Created: state.Now()}
	err = s.Update("test.external", "", "", func(st *state.State) error {
		// Put the external conversation first to exercise desktop selection too.
		st.Conversations = append([]chat.Conversation{external}, st.Conversations...)
		st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: external.ID, Text: "external"})
		st.Runs = append(st.Runs, state.Run{ID: state.ID(), ConversationID: external.ID, BotID: desktop.BotID, Status: "completed"})
		st.Files = append(st.Files, state.StoredFile{File: workspace.File{ID: state.ID(), ConversationID: external.ID}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s, err = OpenStore(dir, workdir)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := s.Snapshot()
		if len(got.Conversations) != 2 || got.EnsureBotConversation(desktop.BotID).ID != desktop.ID || got.Conversation(external.ID) == nil || got.Messages[0].ConversationID != external.ID || got.Runs[0].ConversationID != external.ID || got.Files[0].ConversationID != external.ID {
			t.Fatal("restart merged external conversation into desktop history")
		}
		if err = s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStorePreferenceDefaultsOnReopen(t *testing.T) {
	for _, theme := range []string{"", "system", "light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			dir := t.TempDir()
			s, err := OpenStore(dir, dir)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Update("settings.saved", "", "", func(st *state.State) error {
				st.Settings.Theme = theme
				st.Settings.Language = ""
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			s, err = OpenStore(dir, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			st, _ := s.Snapshot()
			want := theme
			if want == "" {
				want = "system"
			}
			if st.Settings.Theme != want || st.Settings.Language != "system" {
				t.Fatalf("preferences after reopen = %+v", st.Settings)
			}
		})
	}
}

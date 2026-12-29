package state

import (
	"errors"
	"path/filepath"
	"testing"

	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/routines"
)

func TestMigrationWatermarkSurvivesOlderBackup(t *testing.T) {
	for _, phase := range []string{"retired", "active"} {
		t.Run(phase, func(t *testing.T) {
			dir := t.TempDir()
			initial := func() State {
				return State{
					Bots:             []bots.Bot{{ID: "bot"}},
					Conversations:    []chat.Conversation{{ID: "conversation", BotID: "bot"}},
					DingTalkAccounts: []dingtalk.Account{{ID: "channel", ClientID: "robot", CredentialVersion: "credential", DefaultBot: "bot"}},
				}
			}
			recover := func(*State) error { return nil }
			store, err := Open(dir, initial, recover)
			if err != nil {
				t.Fatal(err)
			}
			backup := filepath.Join(t.TempDir(), "before.sqlite")
			if _, err := store.db.Exec("VACUUM INTO ?", backup); err != nil {
				t.Fatal(err)
			}
			if err := store.Update("test.ownership", "", "", func(st *State) error {
				address := MigrationAddress{Bot: "bot", Conversation: "conversation", Environment: st.Sync.EnvironmentID}
				if phase == "retired" {
					address.Environment = ID()
				}
				st.SetMigrationOwner("bot", MigrationOwner{Identity: st.Sync.EnvironmentID + "/conversation",
					Phase: phase, Version: 1, Address: address, Proof: "verified decision",
					DingTalk: []MigrationDingTalk{{Account: "channel", ClientID: "robot"}}})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			if err := RestoreDatabase(dir, backup); err != nil {
				t.Fatal(err)
			}
			store, err = Open(dir, initial, recover)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			st, _ := store.ReadOnly()
			m := st.Sync.MigrationOwners["bot"]
			if m.Phase != "recovery" || m.Version != 1 || !st.MigrationLocked("bot") {
				t.Fatalf("restored ownership: %+v", m)
			}
			if st.DingTalkAvailable(&st.DingTalkAccounts[0]) || st.DingTalkRegistrationAllowed(dingtalk.Account{ID: "different", ClientID: "robot"}) {
				t.Fatal("the old backup allowed the migrated robot to reconnect")
			}
			if got := st.DingTalkNeedsOwnershipReview(st.DingTalkAccounts[0]); got != (phase == "active") {
				t.Fatalf("the restored robot's local ownership review status is %v for prior owner phase %q", got, phase)
			}
			var schema int
			if err := store.db.QueryRow("PRAGMA user_version").Scan(&schema); err != nil || schema != entityVersion {
				t.Fatalf("restored schema version %d, want 8: %v", schema, err)
			}
			err = store.Update("message.accepted", "conversation", "", func(st *State) error {
				st.Messages = append(st.Messages, chat.Message{ID: "new", ConversationID: "conversation"})
				return nil
			})
			if !errors.Is(err, ErrMigrationLocked) {
				t.Fatalf("old backup accepted a write: %v", err)
			}
		})
	}
}

func TestDingTalkMigrationRequiresOneExclusiveRobot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*State)
		shared bool
	}{
		{name: "default and rules"},
		{name: "rule only", change: func(s *State) { s.DingTalkAccounts[0].DefaultBot = "" }},
		{name: "foreign default", change: func(s *State) { s.DingTalkAccounts[0].DefaultBot = "foreign" }, shared: true},
		{name: "foreign rule", change: func(s *State) { s.DingTalkAccounts[0].Rules[1].Disabled = false }, shared: true},
		{name: "foreign routine", change: func(s *State) {
			s.DingTalkAccounts[0].NotifyRoutines = []string{"foreign-notification"}
			s.Routines = []routines.Routine{{ID: "foreign-notification", BotID: "foreign"}}
		}, shared: true},
		{name: "assistant observation", change: func(s *State) {
			s.Assistant.DingTalkObservation = &assistant.DingTalkTarget{AccountID: "channel"}
		}, shared: true},
		{name: "assistant delivery", change: func(s *State) {
			s.Assistant.DingTalkTarget = &assistant.DingTalkTarget{AccountID: "channel"}
		}, shared: true},
		{name: "two active robots", change: func(s *State) {
			s.DingTalkAccounts[1].Disabled = false
		}, shared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := State{DingTalkAccounts: []dingtalk.Account{
				{ID: "channel", ClientID: "robot", CredentialVersion: "credential", DefaultBot: "bot",
					Rules: []dingtalk.Rule{{Bot: "bot"}, {Bot: "foreign", Disabled: true}}},
				{ID: "another-channel", ClientID: "another-robot", CredentialVersion: "credential", DefaultBot: "bot", Disabled: true},
			}}
			if tc.change != nil {
				tc.change(&st)
			}
			robot, err := st.MigrationDingTalk("bot")
			if tc.shared {
				if !errors.Is(err, ErrMigrationDingTalkShared) {
					t.Fatalf("expected a shared channel, got %v", err)
				}
			} else if (robot != MigrationDingTalk{Account: "channel", ClientID: "robot"}) || err != nil {
				t.Fatalf("expected the dedicated channel, got %+v %v", robot, err)
			}
		})
	}
}

func TestReboundDingTalkAccountKeepsItsMigrationOwner(t *testing.T) {
	st := State{Sync: SyncState{EnvironmentID: "local"}, DingTalkAccounts: []dingtalk.Account{
		{ID: "channel", ClientID: "robot", CredentialVersion: "credential", DefaultBot: "original"},
	}}
	st.SetMigrationOwner("original", MigrationOwner{Identity: "origin/conversation", Phase: "active", Version: 1,
		Address:  MigrationAddress{Bot: "original", Environment: "local"},
		DingTalk: []MigrationDingTalk{{Account: "channel", ClientID: "robot"}}})
	if _, err := st.MigrationDingTalk("original"); err != nil {
		t.Fatal(err)
	}
	channel := &st.DingTalkAccounts[0]
	channel.DefaultBot = "different"
	if !st.DingTalkAvailable(channel) {
		t.Fatal("editing routes interrupted ordinary channel access")
	}
	for _, bot := range []string{"original", "different"} {
		if _, err := st.MigrationDingTalk(bot); !errors.Is(err, ErrMigrationDingTalkShared) {
			t.Fatalf("the rebound channel allowed %s to migrate: %v", bot, err)
		}
	}
	channel.Disabled = true
	if robot, err := st.MigrationDingTalk("original"); robot.Account != "" || err != nil {
		t.Fatalf("the disconnected account blocked desktop-only migration: %+v %v", robot, err)
	}
}

func TestDingTalkMigrationWaitsForInFlightNotification(t *testing.T) {
	st := State{
		Bots:             []bots.Bot{{ID: "bot"}},
		Conversations:    []chat.Conversation{{ID: "talk", BotID: "bot"}},
		DingTalkAccounts: []dingtalk.Account{{ID: "channel", ClientID: "robot", CredentialVersion: "credential", DefaultBot: "bot"}},
		DingTalkReceipts: []dingtalk.Receipt{{ID: "receipt", Account: "channel"}},
		Runs:             []Run{{ID: "old-routine", BotID: "foreign", DingTalkNotify: "receipt", Status: "running"}},
	}
	if err := st.MigrationBlocker("bot"); !errors.Is(err, ErrMigrationBusy) {
		t.Fatalf("an in-flight notification did not block cutover: %v", err)
	}
	st.Runs[0].Status = "completed"
	if err := st.MigrationBlocker("bot"); err != nil {
		t.Fatalf("a finished notification blocked cutover: %v", err)
	}
	st.DingTalkOutbox = []dingtalk.Delivery{{Receipt: "receipt"}}
	for _, status := range []string{"pending", "sending"} {
		st.DingTalkOutbox[0].State = status
		if err := st.MigrationBlocker("bot"); !errors.Is(err, ErrMigrationBusy) {
			t.Fatalf("a %s notification did not block cutover: %v", status, err)
		}
	}
}

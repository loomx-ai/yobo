package migration

import (
	"errors"
	"strings"
	"testing"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func receivingTarget() (state.State, Receiver, Bundle) {
	m := state.Migration{
		ID: "transfer", Identity: "source/chat", Version: 1, Phase: "receiving",
		Source:      state.MigrationAddress{Environment: "source", Bot: "original", Conversation: "chat"},
		Target:      state.MigrationAddress{Environment: "target", Bot: "copy", Conversation: "new-chat"},
		TargetEpoch: "target-epoch", Size: 10, Checksum: strings.Repeat("a", 64),
		Runtime: &state.MigrationRuntime{Engine: "codex", Model: "selected", SetDefault: true},
	}
	var target state.State
	target.Sync.EnvironmentID, target.Sync.DataEpoch = m.Target.Environment, m.TargetEpoch
	target.SaveMigration(m)
	receiver := Receiver{Request: m, Authorize: func(*state.State) error { return nil }}
	bundle := Bundle{
		Bot:          bots.Bot{ID: m.Target.Bot, Engine: m.Runtime.Engine, Model: m.Runtime.Model},
		Conversation: chat.Conversation{ID: m.Target.Conversation, BotID: m.Target.Bot},
	}
	return target, receiver, bundle
}

func TestMigrationPrepareAndPublishHaveOneWritableOwner(t *testing.T) {
	target, receiver, bundle := receivingTarget()
	m := receiver.Request
	var source state.State
	source.SetMigrationOwner(m.Source.Bot, state.MigrationOwner{Phase: "frozen", Identity: m.Identity, MigrationID: m.ID})
	m.Phase = "transferring"
	source.SaveMigration(m)
	if err := receiver.Prepare(&target, bundle, "signed"); err != nil {
		t.Fatal(err)
	}
	prior := target.Sync.Migrations[m.ID]
	if prior.Phase != "prepared" || target.Bot(m.Target.Bot) != nil || !source.MigrationLocked(m.Source.Bot) {
		t.Fatal("preparation exposed a write owner")
	}
	for _, action := range []string{"offer", "prepare"} {
		for _, available := range []bool{false, true} {
			if Replay(action, prior, func() bool { return available }) != available {
				t.Fatalf("%s mishandled staged credentials (available=%v)", action, available)
			}
		}
	}
	if err := receiver.Publish(&target, bundle); !errors.Is(err, state.ErrSyncConflict) {
		t.Fatalf("publication before a decision: %v", err)
	}
	m.Prepared, m.Decision = prior.Prepared, "decision"
	if err := Decide(&source, m, true, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if source.Sync.MigrationOwners[m.Source.Bot].Phase != "retired" || target.Bot(m.Target.Bot) != nil {
		t.Fatal("decision did not retire the source before publication")
	}
	receiver.Request = m
	if err := receiver.Publish(&target, bundle); err != nil {
		t.Fatal(err)
	}
	if owner := target.Sync.MigrationOwners[m.Target.Bot]; owner.Phase != "active" || owner.Proof != m.Decision ||
		!source.MigrationLocked(m.Source.Bot) || target.AgentDefaultModels[m.Runtime.Engine] != m.Runtime.Model {
		t.Fatal("publication did not transfer ownership")
	}
	target.AgentDefaultModels[m.Runtime.Engine] = "later"
	if err := receiver.Publish(&target, Bundle{}); err != nil || len(target.Bots) != 1 || len(target.Conversations) != 1 ||
		target.AgentDefaultModels[m.Runtime.Engine] != "later" {
		t.Fatalf("lost receipt replay changed the published target: %v", err)
	}
}

func TestMigrationReceiveRevalidatesBeforeCommit(t *testing.T) {
	for _, action := range []string{"prepare", "publish"} {
		for _, change := range []string{"revoked", "epoch", "hold", "aborted", "other-owner", "wrong-bundle"} {
			t.Run(action+"/"+change, func(t *testing.T) {
				target, receiver, bundle := receivingTarget()
				m := receiver.Request
				if action == "publish" {
					if err := receiver.Prepare(&target, bundle, "signed"); err != nil {
						t.Fatal(err)
					}
					receiver.Request.Prepared, receiver.Request.Decision = "signed", "decision"
				}
				if _, err := receiver.Inspect(&target, action); err != nil {
					t.Fatal(err)
				}
				want := state.ErrSyncConflict
				switch change {
				case "revoked":
					receiver.Authorize = func(*state.State) error { return state.ErrSyncForbidden }
					want = state.ErrSyncForbidden
				case "epoch":
					target.Sync.DataEpoch = "new"
				case "hold":
					target.EnvironmentHold = "recovery"
					want = state.ErrMigrationLocked
				case "aborted":
					m.Phase = "aborted"
					target.SaveMigration(m)
				case "other-owner":
					target.SetMigrationOwner("other", state.MigrationOwner{Identity: m.Identity, Phase: "active"})
					want = state.ErrMigrationLocked
				case "wrong-bundle":
					bundle.Conversation.ID = "other-chat"
				}
				prior := target.Sync.Migrations[m.ID]
				var err error
				if action == "prepare" {
					err = receiver.Prepare(&target, bundle, "signed")
				} else {
					err = receiver.Publish(&target, bundle)
				}
				if !errors.Is(err, want) || target.Sync.Migrations[m.ID] != prior || target.Bot(m.Target.Bot) != nil ||
					len(target.AgentDefaultModels) != 0 || target.Sync.MigrationOwners[m.Target.Bot].Phase != "" {
					t.Fatalf("stale %s changed state or returned %v, want %v", action, err, want)
				}
			})
		}
	}
}

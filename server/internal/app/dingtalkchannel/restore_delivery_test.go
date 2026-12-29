package dingtalkchannel_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

func TestBackupRestoreDoesNotRegenerateDingTalkDeliveries(t *testing.T) {
	a, channel, account := assistantDingTalkFixture(t)
	var sent []string
	installAssistantDingTalkTransport(t, channel, account, func(text string) (int, string) {
		sent = append(sent, text)
		return 200, `{"processQueryKey":"send-confirmed"}`
	})
	const oldReply = "old channel result"
	const oldRoutine = "old routine result"
	const uncertainRoutine = "unconfirmed routine result"
	const newRoutine = "new routine result"
	const newReply = "new channel result"
	const routineID = "routine-notification"
	workdir := t.TempDir()
	var receipt, oldRunID string
	if err := a.Store.Update("fixture.completed", "", "", func(st *state.State) error {
		run := &st.Runs[0]
		run.Status, run.Result = "completed", oldReply
		receipt, oldRunID = run.DingTalkReceipt, run.ID
		run.DingTalkDeliveryEpoch = "" // An existing binding written before delivery epochs were introduced.
		dingtalkchannel.Receipt(st, receipt).Proactive = true
		settings := dingtalkchannel.Account(st, account.ID)
		settings.NotifyReceipt, settings.NotifyRoutines = receipt, []string{routineID}
		st.Routines = append(st.Routines, routines.Routine{ID: routineID, BotID: run.BotID, ConversationID: run.ConversationID, Name: "Notify", Workdir: workdir, StateVersion: 1})
		st.DingTalkOutbox = nil
		st.Runs = append(st.Runs,
			state.Run{ID: "old-routine", Status: "completed", Result: oldRoutine, DingTalkNotify: receipt, DingTalkDeliveryEpoch: st.Sync.DataEpoch},
			state.Run{ID: "unconfirmed-routine", Status: "completed", Result: uncertainRoutine, DingTalkNotify: receipt, DingTalkDeliveryEpoch: st.Sync.DataEpoch},
		)
		st.Deliveries = append(st.Deliveries,
			work.Delivery{ID: "old-delivery", RunID: "old-routine", State: "sent"},
			work.Delivery{ID: "unconfirmed-delivery", RunID: "unconfirmed-routine", State: "sent"},
		)
		dingtalkchannel.CollectReplies(st, time.Now())
		st.DingTalkOutbox = slices.DeleteFunc(st.DingTalkOutbox, func(d dingtalk.Delivery) bool {
			return d.ID != receipt+":"+oldRunID+":end"
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(t.TempDir(), "before-send.sqlite")
	db := testSQLite(t, a.dataDir)
	if _, err := db.Exec("VACUUM INTO ?", backup); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	channel.Deliver()
	channel.Deliver()
	if len(sent) != 2 || !strings.Contains(sent[0], oldReply) || !strings.Contains(sent[1], oldRoutine) {
		t.Fatalf("original host did not send both results: %q", sent)
	}
	original, _ := a.Store.Snapshot()
	for _, id := range []string{receipt + ":" + oldRunID + ":end", receipt + ":old-delivery:routine"} {
		i := slices.IndexFunc(original.DingTalkOutbox, func(d dingtalk.Delivery) bool { return d.ID == id && d.State == "sent" })
		if i < 0 {
			t.Fatalf("original host did not record %s as sent", id)
		}
	}
	cloneDir := t.TempDir()
	if err := state.RestoreDatabase(cloneDir, backup); err != nil {
		t.Fatal(err)
	}
	clone, err := app.OpenStore(cloneDir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clone.Close() })
	cloned, _ := clone.Snapshot()
	if cloned.Sync.EnvironmentID == original.Sync.EnvironmentID || cloned.EnvironmentHold == "" {
		t.Fatal("restored clone reused the original environment")
	}
	for _, id := range []string{receipt + ":" + oldRunID + ":end", receipt + ":old-delivery:routine"} {
		if !slices.ContainsFunc(cloned.DingTalkOutbox, func(d dingtalk.Delivery) bool { return d.ID == id && d.State == "unknown" }) {
			t.Errorf("cloned delivery %s has no independent confirmation: %+v", id, cloned.DingTalkOutbox)
		}
	}
	channel.Close()
	if err := a.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := state.RestoreDatabase(a.dataDir, backup); err != nil {
		t.Fatal(err)
	}
	store, err := app.OpenStore(a.dataDir, filepath.Join(a.dataDir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	a.Store, channel.Store = store, store

	channel.Service = a.connect(channel.Vault, channel.Client)
	t.Cleanup(channel.Close)
	restored, _ := store.Snapshot()
	if restored.EnvironmentHold == "" || restored.Sync.RecoveryID == "" {
		t.Fatalf("fixture did not restore the pre-delivery backup: %+v", restored.DingTalkOutbox)
	}
	want := map[string]string{
		receipt + ":" + oldRunID + ":end":         "sent",
		receipt + ":old-delivery:routine":         "sent",
		receipt + ":unconfirmed-delivery:routine": "unknown",
	}
	for id, status := range want {
		i := slices.IndexFunc(restored.DingTalkOutbox, func(d dingtalk.Delivery) bool { return d.ID == id })
		if i < 0 || restored.DingTalkOutbox[i].State != status {
			t.Fatalf("restored delivery %s should be %s: %+v", id, status, restored.DingTalkOutbox)
		}
	}
	channel.Close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = app.OpenStore(a.dataDir, filepath.Join(a.dataDir, "workspace"))
	if err != nil {
		t.Fatal(err)
	}
	a.Store, channel.Store = store, store
	channel.Service = a.connect(channel.Vault, channel.Client)
	for _, delivery := range channel.Channels()[0].Deliveries {
		if status, ok := want[delivery.ID]; ok {
			if delivery.State != status || delivery.CanRetry {
				t.Errorf("historical delivery after restart: %+v, want %s without retry", delivery, status)
			}
			delete(want, delivery.ID)
		}
	}
	if len(want) > 0 {
		t.Errorf("historical deliveries missing from channel after restart: %v", want)
	}
	if err := channel.Retry(receipt + ":unconfirmed-delivery:routine"); err == nil {
		t.Error("delivery without a conclusive receipt could be retried")
	}
	channel.Deliver()
	runs := execution.New(t.Context(), a.dataDir, store, nil, nil, eventtasks.Sources{})
	if err := runs.ClearEnvironmentHold(true, restored.Sync.RecoveryID); err != nil {
		t.Fatal(err)
	}
	channel.Deliver()
	channel.Deliver()
	if len(sent) != 2 {
		t.Errorf("restored host sent historical results again: %q", sent)
	}
	result, err := runs.ControlRoutine(routineID, routines.RoutineControlInput{Action: "run", RequestID: "new-occurrence", ExpectedVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := channel.Accept(channel.Context, account, channeltest.Message(account, "post-restore", false, "owner", "org", "New request")); err != nil {
		t.Fatal(err)
	}
	if err := store.Update("fixture.completed", "", "", func(st *state.State) error {
		fresh := st.Run(st.WorkItem(result.WorkItemID).ActiveRunID)
		if fresh.DingTalkNotify != receipt || fresh.DingTalkDeliveryEpoch != st.Sync.DataEpoch {
			t.Fatalf("new Routine did not authorize the configured target in the restored data epoch: %+v", fresh)
		}
		fresh.Status, fresh.Result = "completed", newRoutine
		st.Deliveries = append(st.Deliveries, work.Delivery{ID: "new-delivery", RunID: fresh.ID, State: "sent"})

		inbound := &st.Runs[len(st.Runs)-1]
		if inbound.ID == fresh.ID || inbound.DingTalkReceipt == "" || inbound.DingTalkReceipt == receipt || inbound.DingTalkDeliveryEpoch != st.Sync.DataEpoch {
			t.Fatalf("new inbound request did not authorize a fresh reply: %+v", inbound)
		}
		inbound.Status, inbound.Result = "completed", newReply

		retry := st.Run(oldRunID).NextAttempt("old-run-retry", "local-retry", "", "router")
		retry.Status, retry.Result = "completed", "old retry result"
		st.Runs = append(st.Runs, retry)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		channel.Deliver()
	}
	if len(sent) != 4 || !strings.Contains(sent[2], newReply) || !strings.Contains(sent[3], newRoutine) {
		t.Errorf("only newly authorized results should send after recovery: %q", sent)
	}
	after, _ := store.Snapshot()
	if after.Run("old-routine").Result != oldRoutine || after.Run(oldRunID).Result != oldReply ||
		slices.ContainsFunc(after.DingTalkOutbox, func(d dingtalk.Delivery) bool { return d.Text == "old retry result" }) ||
		dingtalkchannel.Receipt(&after, receipt) == nil {
		t.Fatalf("restore altered history or generated an old outbound item: %+v", after.DingTalkOutbox)
	}
}

func TestRestoredDingTalkDeliveryRequiresMatchingCompleteReceipt(t *testing.T) {
	receipt := dingtalk.Receipt{
		ID: "receipt", Account: "account", Robot: "robot", CredentialVersion: "credentials", MessageID: "inbound",
		Target: dingtalk.Target{Kind: "group", Conversation: "group"},
	}
	for _, tt := range []struct {
		name   string
		change func(*state.State)
	}{
		{name: "no verified history", change: nil},
		{name: "different destination", change: func(st *state.State) { st.DingTalkReceipts[0].Target.Conversation = "other" }},
		{name: "different organization", change: func(st *state.State) { st.DingTalkReceipts[0].Target.Org = "other" }},
		{name: "different content", change: func(st *state.State) { st.DingTalkOutbox[0].Text = "other" }},
		{name: "partially sent", change: func(st *state.State) { st.DingTalkOutbox[0].State = "pending" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			restored := state.State{
				DingTalkReceipts: []dingtalk.Receipt{receipt},
				Runs:             []state.Run{{ID: "run", Role: "router", Status: "completed", Result: "historic result", DingTalkReceipt: "receipt"}},
			}
			var origin *state.State
			if tt.change != nil {
				origin = &state.State{
					DingTalkReceipts: []dingtalk.Receipt{receipt},
					DingTalkOutbox: []dingtalk.Delivery{
						{ID: "receipt:run:end", Receipt: "receipt", Kind: "end", Text: "historic result", State: "sent", Offset: 1,
							SentParts: []dingtalk.SentPart{{IDs: []string{"part-id"}, Text: "h"}}},
						{ID: "receipt:later-run:end", Receipt: "receipt", Kind: "end", Text: "newer result", State: "sent"},
					},
				}
				tt.change(origin)
			}
			dingtalkchannel.ReconcileRestoredDeliveries(&restored, origin)
			if rows := restored.DingTalkOutbox; len(rows) != 1 || rows[0].ID != "receipt:run:end" || rows[0].State != "unknown" || rows[0].Offset != 0 || len(rows[0].SentParts) != 0 {
				t.Fatalf("restored results: %+v", rows)
			}
		})
	}
}

func TestRestoreReconcilesLegacyAndReactivatableDingTalkRows(t *testing.T) {
	const testKind = "assistant_target_test"
	receipt := dingtalk.Receipt{ID: "receipt", Account: "account", Robot: "robot", Target: dingtalk.Target{Kind: "direct", Staff: "owner"}}
	restored := state.State{
		DingTalkReceipts: []dingtalk.Receipt{receipt},
		DingTalkOutbox: []dingtalk.Delivery{
			{ID: "receipt:run:end", Receipt: "receipt", Kind: "end", Text: "historical result", MessageID: "local-message", State: "pending"},
			{ID: "receipt:test", Receipt: "receipt", Kind: testKind, Text: "test", State: "revoked"},
			{ID: "receipt:unconfirmed-test", Receipt: "receipt", Kind: testKind, Text: "test", State: "revoked"},
			{ID: "receipt:delivery:file:artifact", Receipt: "receipt", Kind: "artifact", WorkDeliveryID: "delivery", FileID: "artifact", State: "unknown"},
		},
		Files: []state.StoredFile{{File: workspace.File{ID: "artifact", Name: "report", Checksum: "backup-checksum"}}},
	}
	origin := state.State{
		DingTalkReceipts: []dingtalk.Receipt{receipt},
		DingTalkOutbox:   slices.Clone(restored.DingTalkOutbox),
		Files:            []state.StoredFile{{File: workspace.File{ID: "artifact", Name: "report", Checksum: "different-checksum"}}},
	}
	origin.DingTalkOutbox[0].Kind, origin.DingTalkOutbox[0].MessageID = "", ""
	origin.DingTalkOutbox[0].State, origin.DingTalkOutbox[1].State, origin.DingTalkOutbox[3].State = "sent", "sent", "sent"
	dingtalkchannel.ReconcileRestoredDeliveries(&restored, &origin)
	for i, want := range []string{"sent", "sent", "unknown", "unknown"} {
		if delivery := restored.DingTalkOutbox[i]; delivery.State != want {
			t.Errorf("restored %s = %s, want %s", delivery.ID, delivery.State, want)
		}
	}
}

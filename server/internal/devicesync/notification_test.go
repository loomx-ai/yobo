package devicesync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func TestLANNotificationsRequireCurrentFieldGrants(t *testing.T) {
	f, full, viewer := newFixture(t), newTestDevice(), newTestDevice()
	f.addDevice(t, full, []string{state.SyncView, state.SyncSend, state.SyncApprove})
	f.addDevice(t, viewer, []string{state.SyncView})
	now := time.Now().UTC()
	stamp := func(offset time.Duration) string { return now.Add(offset).Format(time.RFC3339Nano) }
	conversation, private := state.ID(), state.ID()
	waiting, failed, completed, privateRun := state.ID(), state.ID(), state.ID(), state.ID()
	approval, question, old, exchange := state.ID(), state.ID(), state.ID(), state.ID()
	if err := f.store.Update("test.lan.notifications", "", "", func(st *state.State) error {
		for _, id := range []string{full.id, viewer.id} {
			d := st.Sync.Devices[id]
			d.ApprovedAt = stamp(-time.Minute)
			st.Sync.Devices[id] = d
		}
		st.Conversations = append(st.Conversations, chat.Conversation{ID: conversation, BotID: "bot"}, chat.Conversation{ID: private, BotID: "private"})
		st.Runs = append(st.Runs,
			state.Run{ID: waiting, ConversationID: conversation, BotID: "bot", Status: "waiting_approval"},
			state.Run{ID: failed, ConversationID: conversation, BotID: "bot", Status: "failed", Updated: stamp(-time.Second)},
			state.Run{ID: completed, ConversationID: conversation, BotID: "bot", Status: "completed", Updated: stamp(-time.Second)},
			state.Run{ID: privateRun, ConversationID: private, BotID: "private", Status: "failed", Updated: stamp(-time.Second)})
		st.Approvals = append(st.Approvals, state.Approval{ID: approval, RunID: waiting, Status: "pending", Created: stamp(-2 * time.Second)})
		st.Messages = append(st.Messages,
			chat.Message{ID: question, ConversationID: conversation, Created: stamp(-3 * time.Second), Question: &chat.Question{Text: "private"}},
			chat.Message{ID: old, ConversationID: conversation, Created: stamp(-2 * time.Minute), Question: &chat.Question{Text: "private"}},
			chat.Message{ID: exchange, ConversationID: conversation, Created: stamp(-time.Second), ExchangeKind: "delegation", Question: &chat.Question{Text: "private"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	get := func(d testDevice) *httptest.ResponseRecorder {
		return call(f.remote, d.request("GET", "/sync/v1/lan-notifications", f.environment, nil))
	}
	check := func(d testDevice, ids ...string) {
		t.Helper()
		response := get(d)
		wantStatus(t, response, http.StatusOK)
		want := make([]map[string]string, 0, len(ids))
		for _, id := range ids {
			want = append(want, map[string]string{"conversation": conversation, "item": id})
		}
		got := parseResponse[[]map[string]string](t, response)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("LAN notification locations = %v, want %v", got, want)
		}
	}
	check(full, failed, approval, question)
	check(viewer, failed)
	if err := f.store.Update("test.lan.notifications.handled", conversation, "", func(st *state.State) error {
		st.Approval(approval).Status = "approved"
		st.Message(question).Question.Answer = "handled privately"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(full, failed)
	wantStatus(t, call(f.local, httptest.NewRequest("DELETE", "/v1/device-sync/devices/"+full.id, nil)), http.StatusOK)
	wantStatus(t, get(full), http.StatusForbidden)
}

func TestNotificationItemsShowCurrentOutcomeWithinScope(t *testing.T) {
	f := newFixture(t)
	full, viewer, sender, approver := newTestDevice(), newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, full, []string{state.SyncView, state.SyncSend, state.SyncApprove})
	f.addDevice(t, viewer, []string{state.SyncView})
	f.addDevice(t, sender, []string{state.SyncView, state.SyncSend})
	f.addDevice(t, approver, []string{state.SyncView, state.SyncApprove})

	approval, question, run, otherRun, privateRun, collision, exchange := state.ID(), state.ID(), state.ID(), state.ID(), state.ID(), state.ID(), state.ID()
	if err := f.store.Update("test.notifications", "talk", "", func(st *state.State) error {
		st.Conversations = append(st.Conversations, chat.Conversation{ID: "other", BotID: "bot"})
		st.Runs = []state.Run{
			{ID: run, ConversationID: "talk", BotID: "bot", Status: "waiting_approval", Input: "private run input"},
			{ID: otherRun, ConversationID: "other", BotID: "bot", Status: "completed"},
			{ID: privateRun, ConversationID: "secret", BotID: "private", Status: "completed"},
			{ID: collision, ConversationID: "talk", BotID: "bot", Status: "completed"},
		}
		st.Approvals = []state.Approval{
			{ID: approval, RunID: run, Status: "pending", Arguments: json.RawMessage(`{"private":"approval arguments"}`)},
			{ID: collision, RunID: run, Status: "approved"},
		}
		st.Messages = append(st.Messages,
			chat.Message{ID: question, ConversationID: "talk", Role: "assistant", Question: &chat.Question{Text: "private question"}},
			chat.Message{ID: exchange, ConversationID: "talk", Role: "assistant", ExchangeKind: "delegation", Question: &chat.Question{Text: "private exchange"}},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := func(conversation, item string) string {
		return "/sync/v1/conversations/" + conversation + "/notification-items/" + item
	}
	get := func(device testDevice, conversation, item string) *httptest.ResponseRecorder {
		return call(f.remote, device.request("GET", path(conversation, item), f.environment, nil))
	}
	check := func(device testDevice, item, kind, status string) {
		t.Helper()
		response := get(device, "talk", item)
		wantStatus(t, response, 200)
		if result := parseResponse[map[string]string](t, response); len(result) != 2 || result["kind"] != kind || result["status"] != status {
			t.Fatalf("notification outcome = %v, want only kind=%s status=%s", result, kind, status)
		}
		if response.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("notification outcome must be re-read")
		}
	}
	check(approver, approval, "approval", "pending")
	check(sender, question, "question", "pending")
	check(viewer, run, "run", "waiting_approval")

	if err := f.store.Update("test.notifications.handled", "talk", "", func(st *state.State) error {
		st.Approval(approval).Status = "approved"
		st.Message(question).Question.Answer = "private reply"
		st.Run(run).Status = "completed"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(approver, approval, "approval", "approved")
	check(sender, question, "question", "answered")
	check(viewer, run, "run", "completed")
	if err := f.store.Update("test.notifications.handled_elsewhere", "talk", "", func(st *state.State) error {
		st.Message(question).Question.Resolution = chat.QuestionHandled
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(sender, question, "question", "handled")
	if err := f.store.Update("test.notifications.resolved", "talk", "", func(st *state.State) error {
		st.Message(question).Question.Resolution = chat.QuestionExpired
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	check(sender, question, "question", "expired")

	wantStatus(t, get(viewer, "talk", approval), 404)
	wantStatus(t, get(viewer, "talk", question), 404)
	wantStatus(t, get(full, "talk", collision), 404)
	wantStatus(t, get(viewer, "talk", collision), 404)
	wantStatus(t, get(full, "talk", exchange), 404)
	wantStatus(t, get(full, "talk", otherRun), 404)
	wantStatus(t, get(full, "other", approval), 404)
	wantStatus(t, get(full, "other", question), 404)
	wantStatus(t, get(full, "talk", state.ID()), 404)
	wantStatus(t, get(full, "talk", "gggggggggggggggggggggggggggggggg"), 404)
	wantStatus(t, get(full, "secret", privateRun), 403)
	wantStatus(t, call(f.remote, httptest.NewRequest("GET", path("talk", run), nil)), 403)
	f.addDevice(t, full, nil)
	wantStatus(t, get(full, "talk", approval), 403)
}

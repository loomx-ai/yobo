package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func TestRoutineReceiptIsOnlyAFallbackForItsOwnTurn(t *testing.T) {
	st := state.State{
		Runs: []state.Run{{ID: "delete", Status: "running"}, {ID: "pause", Status: "interrupted"}},
		Messages: []chat.Message{
			{ID: "standalone", Role: "assistant", Source: "routine_receipt"},
			{ID: "paused", RunID: "pause", Role: "assistant", Source: "routine_receipt"},
			{ID: "request", RunID: "delete", Role: "user", Text: "Delete the routine"},
			{ID: "deleted", RunID: "delete", Role: "assistant", Source: "routine_receipt"},
		},
	}
	check := func(want ...string) {
		t.Helper()
		var ids []string
		for _, m := range ProjectState(st).Messages {
			ids = append(ids, m.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("visible messages = %v, want %v", ids, want)
		}
	}
	check("standalone", "paused", "request") // No receipt bubble while the Bot is replying.
	st.Runs[0].Status = "completed"
	check("standalone", "paused", "request", "deleted") // No Bot reply: keep proof of the change.
	st.Messages = append(st.Messages, chat.Message{ID: "reply", RunID: "delete", Role: "assistant", Text: "Deleted the five-minute greeting routine."})
	check("standalone", "paused", "request", "reply") // Also handles existing persisted pairs.
}

func TestSendMessageDigestEncodingRemainsCompatible(t *testing.T) {
	// Old versions persisted the digest of this exact encoding. Nil and empty
	// targets are intentionally different: nil permits legacy name inference.
	for _, targets := range []string{"null", "[]", `["other"]`} {
		body := `{"requestId":"request","text":"hello","workdir":"","files":null,"targetBotId":"","targetBotIds":` + targets + `,"mentions":null,"questionId":""}`
		var input chat.SendMessageInput
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		if string(encoded) != body {
			t.Fatalf("request digest encoding changed:\nwant %s\ngot  %s", body, encoded)
		}
	}
}

func TestPublicDingTalkSenderNameUsesTheSameAccountAndSender(t *testing.T) {
	target := dingtalk.Target{Org: "org", Sender: "owner"}
	st := state.State{
		Messages: []chat.Message{
			{ID: "old", RunID: "old", ConversationID: "channel", Role: "user"},
			{ID: "new", RunID: "new", ConversationID: "channel", Role: "user"},
			{ID: "unnamed", RunID: "unnamed", ConversationID: "channel", Role: "user"},
			{ID: "local", RunID: "old", ConversationID: "local", Role: "user"},
		},
		DingTalkReceipts: []dingtalk.Receipt{
			{Account: "account", Target: target, BindingName: "Bound name"},
			{Account: "account", Target: target, Run: "old", Conversation: "channel"},
			{Account: "account", Target: target, Run: "new", Conversation: "channel", SenderName: "Name from the message"},
			{Account: "other", Target: target, Run: "unnamed", Conversation: "channel"},
		},
	}
	st.DingTalkReceipts[2].Target.Sender = "member"
	messages := ProjectState(st).Messages
	for i, want := range []string{"Bound name", "Name from the message", "", ""} {
		if messages[i].SenderName != want || st.Messages[i].SenderName != "" {
			t.Fatalf("message %s has sender %q, want %q without modifying stored messages", messages[i].ID, messages[i].SenderName, want)
		}
	}
}

func TestEmptyPublicStateHasArrayCollections(t *testing.T) {
	encoded, err := json.Marshal(ProjectState(state.State{}))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &state); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"bots", "conversations", "messages", "runs", "approvals", "tools", "files"} {
		if string(state[key]) != "[]" {
			t.Errorf("%s = %s", key, state[key])
		}
	}
}

func TestPublicRunMatchesWireContract(t *testing.T) {
	b, err := os.ReadFile("../../contracts/openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Components struct {
			Schemas map[string]struct{ Properties map[string]json.RawMessage }
		}
	}
	if err = json.Unmarshal(b, &spec); err != nil {
		t.Fatal(err)
	}
	props := spec.Components.Schemas["Run"].Properties
	var r state.Run
	value := reflect.ValueOf(&r).Elem()
	for i := range value.NumField() {
		f := value.Field(i)
		switch f.Kind() {
		case reflect.String:
			f.SetString("test")
		case reflect.Bool:
			f.SetBool(true)
		case reflect.Int64:
			f.SetInt(1)
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		case reflect.Slice:
			f.Set(reflect.MakeSlice(f.Type(), 1, 1))
		default:
			t.Fatalf("add fixture for %s", value.Type().Field(i).Name)
		}
		field := value.Type().Field(i)
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if _, ok := props[key]; ok != (field.Tag.Get("public") != "-") {
			t.Errorf("unexpected schema visibility of %s", key)
		}
	}
	w := httptest.NewRecorder()
	jsonResponse(w, 200, (snapshotHandler{}).projectSnapshot(state.State{Runs: []state.Run{r}}, Snapshot{}, "", time.Now()))
	var snap struct {
		State struct{ Runs []map[string]json.RawMessage }
	}
	if err = json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	wire := snap.State.Runs[0]
	if len(wire) != len(props) {
		t.Fatalf("wire has %d fields, want %d", len(wire), len(props))
	}
	for key := range wire {
		if _, ok := props[key]; !ok {
			t.Errorf("unexpected Run key %s", key)
		}
	}
}

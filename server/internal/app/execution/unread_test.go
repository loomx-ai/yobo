package execution

import (
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"yobo/server/internal/httpapi"
)

func TestReadMessagesPreservesNewAndOtherConversationReplies(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &Service{store: s}
	defer func() { a.store.Close() }()
	state, _ := s.Snapshot()
	chat := state.Conversations[0].ID
	if err := s.Update("test.seeded", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "peer", Name: "Peer"})
		st.EnsureBotConversation("peer").ID = "other"
		st.Messages = append(st.Messages, Message{ID: "history", ConversationID: chat, Role: "assistant", Text: "Existing history"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ chat, role, text string }{
		{chat, "user", "My message"},
		{chat, "assistant", "Displayed reply"},
		{chat, "assistant", "Arrived before acknowledgment"},
		{"other", "assistant", "Unread in another chat"},
	} {
		if err := a.message(item.chat, "", item.role, item.text); err != nil {
			t.Fatal(err)
		}
	}
	state, _ = s.Snapshot()
	displayed, other := state.Messages[2].ID, state.Messages[4].ID
	r := httptest.NewRequest("POST", "http://localhost:1234/v1/conversations/"+chat+"/read",
		strings.NewReader(`{"messageIds":["`+displayed+`","`+other+`"]}`))
	r.Header.Set("Authorization", "Bearer test")
	w := httptest.NewRecorder()
	a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("mark read: %d %s", w.Code, w.Body)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	a.store = reopened
	state, _ = reopened.Snapshot()
	var unread []string
	for _, m := range httpapi.ProjectState(state).Messages {
		if m.Unread {
			unread = append(unread, m.Text)
		}
	}
	if want := []string{"Arrived before acknowledgment", "Unread in another chat"}; !reflect.DeepEqual(unread, want) {
		t.Fatalf("unread = %v, want %v", unread, want)
	}
}

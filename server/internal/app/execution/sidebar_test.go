package execution

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"yobo/server/internal/bots"
)

func TestSidebarGroupsPersistAndDeletePreservesBots(t *testing.T) {
	dir, workdir := t.TempDir(), t.TempDir()
	s, err := OpenStore(dir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	a := &Service{store: s}
	if err := s.Update("test", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "coding", Name: "Coding", Engine: "deepseek"}, Bot{ID: "news", Name: "News", Engine: "codex"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		r := httptest.NewRequest(method, "http://localhost:1234/v1"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.Bytes()
	}
	var coding, news bots.BotGroup
	json.Unmarshal(request("POST", "/bot-groups", `{"name":" Code ","botId":"coding"}`, 200), &coding)
	json.Unmarshal(request("POST", "/bot-groups", `{"name":"News"}`, 200), &news)
	request("PATCH", "/bots/coding/sidebar", `{"pinned":true}`, 200)
	request("PATCH", "/bots/news/sidebar", `{"groupId":"`+coding.ID+`"}`, 200)
	request("PATCH", "/bot-groups/"+news.ID, `{"direction":"up","name":"News"}`, 200)
	request("PATCH", "/bot-groups/ungrouped", `{"direction":"up"}`, 200)
	st, _ := s.Snapshot()
	if st.BotGroups[0].ID != news.ID || st.BotGroups[1].Name != "Code" || !st.Bot("coding").Pinned || st.Bot("coding").GroupID != coding.ID {
		t.Fatalf("incorrect group state: %+v", st.BotGroups)
	}
	// A full-document profile save from an older view cannot undo sidebar edits.
	old := *st.Bot("coding")
	old.GroupID, old.Pinned, old.Name = "", false, "Renamed"
	if _, err := a.BotCommands().SaveBot(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	before, seq := s.Snapshot()
	for _, invalid := range []struct{ method, path, body string }{
		{"POST", "/bot-groups", `{"name":" "}`},
		{"POST", "/bot-groups", `{"name":"Invalid","botId":"missing"}`},
		{"PATCH", "/bots/coding/sidebar", `{"groupId":"missing"}`},
		{"PATCH", "/bots/missing/sidebar", `{"pinned":true}`},
		{"PATCH", "/bot-groups/" + news.ID, `{"name":"Changed","direction":"sideways"}`},
		{"DELETE", "/bot-groups/missing", ""},
		{"DELETE", "/bot-groups/ungrouped", ""},
		{"PATCH", "/bot-groups/ungrouped", `{"name":"Other"}`},
	} {
		request(invalid.method, invalid.path, invalid.body, 400)
	}
	after, afterSeq := s.Snapshot()
	if !reflect.DeepEqual(before, after) || seq != afterSeq {
		t.Fatal("invalid edit changed durable state")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir, workdir)
	if err != nil {
		t.Fatal(err)
	}
	a.store = s
	st, _ = s.Snapshot()
	if !reflect.DeepEqual(st.BotGroups, before.BotGroups) || !st.Bot("coding").Pinned || st.Bot("coding").GroupID != coding.ID {
		t.Fatal("sidebar settings were lost after restart")
	}
	if st.UngroupedIndex == nil || *st.UngroupedIndex != 1 {
		t.Fatal("Ungrouped position was lost after restart")
	}
	request("DELETE", "/bot-groups/"+coding.ID, "", 200)
	st, _ = s.Snapshot()
	if len(st.Bots) != 3 || len(st.BotGroups) != 1 || st.Bot("coding").GroupID != "" || st.Bot("news").GroupID != "" || !st.Bot("coding").Pinned {
		t.Fatal("group deletion lost Bots, pins, or membership")
	}
	request("PATCH", "/bots/coding/sidebar", `{"pinned":false}`, 200)
	st, _ = s.Snapshot()
	if st.Bot("coding").Pinned {
		t.Fatal("unpin failed")
	}
}

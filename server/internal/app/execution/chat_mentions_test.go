package execution

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMentionMessageSelectionAndReplay(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	if err := a.store.Update("test", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "one", Name: "test", Engine: "codex"}, Bot{ID: "two", Name: "test", Engine: "qoder"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	path := "/v1/conversations/" + c.ID + "/messages"
	ambiguous := onboardingPost(a, path, testChinese["ambiguous mention request"])
	if ambiguous.Code != 400 || !strings.Contains(ambiguous.Body.String(), "same name") {
		t.Fatal(ambiguous.Code, ambiguous.Body)
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 0 || len(st.Messages) != 0 {
		t.Fatal("ambiguous message must not enqueue any work")
	}
	body := testChinese["selected mention request"]
	first := onboardingPost(a, path, body)
	replay := onboardingPost(a, path, body)
	var r Run
	if first.Code != 200 || replay.Code != 200 || first.Body.String() != replay.Body.String() || json.Unmarshal(first.Body.Bytes(), &r) != nil {
		t.Fatal("selection or idempotent retry failed", first.Body, replay.Body)
	}
	st, _ = a.store.Snapshot()
	if r.TargetBotID != "two" || !strings.Contains(r.Goal, "ID: two") || len(st.Runs) != 1 || len(st.Messages) != 1 {
		t.Fatal("selected identity was not persisted exactly once", r)
	}
	if st.Messages[0].Text != testChinese["stored selected mention"] {
		t.Fatal("message must show the mention without internal routing metadata", st.Messages[0])
	}
}

func TestMentionSpansPersistIdentitiesAndRejectInvalidRanges(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	path := "/v1/conversations/" + st.Conversations[0].ID + "/messages"
	a.store.Update("fixture", "", "", func(st *State) error {
		st.Bots = append(st.Bots, Bot{ID: "one", Name: "test", Engine: "codex"}, Bot{ID: "two", Name: "test", Engine: "codex"})
		return nil
	})
	body := `{"requestId":"span","text":"😀 @test @test","targetBotIds":["two","one"],"mentions":[{"botId":"two","start":3,"end":8},{"botId":"one","start":9,"end":14}]}`
	w := onboardingPost(a, path, body)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if len(st.Messages[0].Mentions) != 2 || st.Messages[0].Mentions[0].BotID != "two" {
		t.Fatal("lost mention identity", st.Messages)
	}
	for _, mentions := range [][]BotMention{
		{{BotID: "one", Start: -1, End: 4}},
		{{BotID: "one", Start: 3, End: 999}},
		{{BotID: "missing", Start: 3, End: 8}},
		{{BotID: "one", Start: 2, End: 8}},
		{{BotID: "one", Start: 3, End: 8}, {BotID: "two", Start: 3, End: 8}},
	} {
		payload, _ := json.Marshal(map[string]any{"requestId": ID(), "text": "😀 @test @test", "targetBotIds": []string{"one", "two"}, "mentions": mentions})
		if w := onboardingPost(a, path, string(payload)); w.Code != 400 {
			t.Fatal("invalid span accepted", w.Body)
		}
	}
	after, _ := a.store.Snapshot()
	if len(after.Runs) != len(st.Runs) {
		t.Fatal("invalid spans queued work")
	}
}

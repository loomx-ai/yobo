package execution

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"yobo/server/internal/httpapi"
)

func TestImageOnlyMessageAndNativeAttachmentScope(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	err := a.store.Update("test.files", c.ID, "", func(st *State) error {
		st.Files = []StoredFile{
			{File: File{ID: "image", ConversationID: c.ID, Name: "screenshot.PNG"}, LocalPath: "/private/screenshot.png"},
			{File: File{ID: "other", ConversationID: "other-chat", Name: "private.png"}, LocalPath: "/private/other.png"},
			{File: File{ID: "note", ConversationID: c.ID, Name: "note.txt"}, LocalPath: "/private/note.txt"},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"requestId":"empty","text":" "}`,
		`{"requestId":"foreign","files":["other"]}`,
		`{"requestId":"missing","files":["missing"]}`,
	} {
		if w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", body); w.Code == http.StatusOK {
			t.Fatal("invalid image-only message accepted", body)
		}
	}
	w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", `{"requestId":"image-only","files":["image","note"]}`)
	var r Run
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatal("image-only message rejected", w.Body)
	}
	st, _ = a.store.Snapshot()
	if len(st.Messages) != 1 || st.Messages[0].Text != "" || !reflect.DeepEqual(st.Messages[0].Files, []string{"image", "note"}) {
		t.Fatal("image-only message was not preserved", st.Messages)
	}
	called := false
	a.execute = func(_ context.Context, in engineInput) (string, error) {
		called = true
		if !reflect.DeepEqual(in.ImagePaths, []string{"/private/screenshot.png"}) {
			t.Fatal("incorrect native image scope", in.ImagePaths)
		}
		return "image received", nil
	}
	if _, err := a.executeRun(context.Background(), r, engineInput{}); err != nil || !called {
		t.Fatal("image did not reach the engine", err)
	}
}

func TestFollowUpMessagesKeepOnlySubmittedAttachments(t *testing.T) {
	a := onboardingApp(t)
	a.runtimes = newRuntimes(t.TempDir())
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	if err := a.store.Update("test.files", c.ID, "", func(st *State) error {
		for _, id := range []string{"first-image", "second-image"} {
			st.Files = append(st.Files, StoredFile{File: File{ID: id, ConversationID: c.ID, Name: id + ".png"}})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	steps := []struct {
		body string
		want []string
	}{
		{`{"requestId":"first","text":"Look at this image","files":["first-image"]}`, []string{"first-image"}},
		{`{"requestId":"follow-up","text":"Are there any results?","files":[]}`, nil},
		{`{"requestId":"follow-up-again","text":"Give me more detail"}`, nil},
		{`{"requestId":"second","text":"Look at this other image","files":["second-image"]}`, []string{"second-image"}},
	}
	for i, step := range steps {
		w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", step.body)
		if w.Code != http.StatusOK {
			t.Fatal(w.Body)
		}
		st, _ = a.store.Snapshot()
		message := st.Messages[i]
		if len(message.Files) != len(step.want) || (len(step.want) > 0 && !reflect.DeepEqual(message.Files, step.want)) {
			t.Fatalf("message %d inherited previous attachments: got %v, want %v", i+1, message.Files, step.want)
		}
		var snapshot httpapi.Snapshot
		// The UI reads persisted message attachments from the public snapshot.
		request := httptest.NewRequest(http.MethodGet, "http://localhost:1234/v1/state", nil)
		request.Header.Set("Authorization", "Bearer test")
		response := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(response, request)
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil {
			t.Fatal("snapshot unavailable", response.Body)
		}
		if got := snapshot.State.Messages[i].Files; len(got) != len(step.want) || (len(step.want) > 0 && !reflect.DeepEqual(got, step.want)) {
			t.Fatalf("snapshot message %d contains unexpected attachments: %v", i+1, got)
		}
	}
	if !reflect.DeepEqual(st.Messages[0].Files, []string{"first-image"}) {
		t.Fatal("follow-ups changed the original attachment")
	}
	if len(st.Runs) != 1 || !reflect.DeepEqual(st.Runs[0].Files, []string{"first-image", "second-image"}) || len(st.Runs[0].Inputs) != 3 {
		t.Fatal("follow-up execution lost its image context", st.Runs)
	}
}

func TestNewRunDoesNotReplayHistoricalAttachments(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	if err := a.store.Update("test.files", c.ID, "", func(st *State) error {
		st.Files = []StoredFile{
			{File: File{ID: "old-image", ConversationID: c.ID, Name: "old.png"}, LocalPath: "/private/old.png"},
			{File: File{ID: "old-note", ConversationID: c.ID, Name: "old.txt"}, LocalPath: "/private/old.txt"},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	post := func(body string) Run {
		t.Helper()
		w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", body)
		var r Run
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatal(w.Body)
		}
		return r
	}
	previous := post(`{"requestId":"old","text":"Compare these screenshots","files":["old-image","old-note"]}`)
	if err := a.status(previous.ID, "completed", "done", "", nil); err != nil {
		t.Fatal(err)
	}
	next := post(`{"requestId":"next","text":"Access is enabled"}`)
	called := false
	a.execute = func(ctx context.Context, in engineInput) (string, error) {
		called = true
		if len(in.ImagePaths) != 0 || strings.Contains(in.Context, "old-image") || strings.Contains(in.Context, "old-note") {
			t.Error("the executor received attachments from a completed turn")
		}
		if !strings.Contains(in.Context, "Compare these screenshots") || in.Prompt != "Access is enabled" {
			t.Error("the executor lost the conversation text")
		}
		return in.Call(ctx, "start_work", json.RawMessage(`{"goal":"Verify access","input":"","expected":"Verification result"}`))
	}
	a.process(context.Background(), next)
	st, _ = a.store.Snapshot()
	if !called || len(st.Runs) != 3 || st.Runs[2].ParentID != next.ID {
		t.Fatal("expected a Router call and its delegated Worker")
	}
	if len(next.Files) != 0 || len(st.Runs[2].Files) != 0 {
		t.Error("a new Router or Worker inherited the historical attachments")
	}
	if !slices.Equal(st.Messages[0].Files, []string{"old-image", "old-note"}) {
		t.Error("the historical message lost its attachments")
	}
}

func TestQuestionAnswerKeepsOnlyTheQuestionTurnsAttachments(t *testing.T) {
	a := onboardingApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	if err := a.store.Update("fixture", c.ID, "", func(st *State) error {
		for _, id := range []string{"unrelated", "question-image", "answer-image"} {
			st.Files = append(st.Files, StoredFile{File: File{ID: id, ConversationID: c.ID, Name: id + ".png"}})
		}
		st.Runs = append(st.Runs, Run{ID: "old-run", ConversationID: c.ID, BotID: c.BotID, Status: "completed", Files: []string{"unrelated", "question-image"}})
		st.Messages = append(st.Messages,
			Message{ID: "history", ConversationID: c.ID, Role: "user", Files: []string{"unrelated"}},
			Message{ID: "source", ConversationID: c.ID, RunID: "old-run", Role: "user", Files: []string{"question-image"}},
			Message{ID: "question", ConversationID: c.ID, RunID: "old-run", Role: "assistant", Question: &Question{Text: "Which region should I compare?"}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := onboardingPost(a, "/v1/conversations/"+c.ID+"/messages", `{"requestId":"answer","questionId":"question","text":"The left panel","files":["answer-image"]}`)
	var r Run
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &r) != nil {
		t.Fatal(w.Body)
	}
	if !slices.Equal(r.Files, []string{"answer-image", "question-image"}) {
		t.Fatalf("unexpected attachments for the answer: %v", r.Files)
	}
	st, _ = a.store.Snapshot()
	if !slices.Equal(st.Messages[len(st.Messages)-1].Files, []string{"answer-image"}) {
		t.Fatal("the answer message should only display the file just submitted")
	}
}

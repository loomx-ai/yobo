package execution

import (
	"testing"
	"time"
)

func TestAnswerRequiresOpenQuestionFromOriginalConversation(t *testing.T) {
	a := workApp(t)
	st, _ := a.store.Snapshot()
	c := st.Conversations[0]
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Files = append(st.Files, StoredFile{File: File{ID: "attachment", ConversationID: c.ID, Name: "draft.txt"}})
		st.Messages = append(st.Messages,
			Message{ID: "historical", ConversationID: c.ID, Role: "assistant", Historical: true, Question: &Question{}},
			Message{ID: "resolved", ConversationID: c.ID, Role: "assistant", Question: &Question{Resolution: "handled"}},
			Message{ID: "open", ConversationID: c.ID, Role: "assistant", Question: &Question{PresentedAt: now()}},
			Message{ID: "queued", ConversationID: c.ID, Role: "assistant", Question: &Question{}},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"historical", "resolved", "missing"} {
		if err := a.SelectPendingQuestion(id); err == nil {
			t.Fatal("selected a stale question", id)
		}
		if _, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), QuestionID: id, Text: "answer"}); err == nil {
			t.Fatal("answered a stale question", id)
		}
	}
	if _, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), QuestionID: "open", Files: []string{"attachment"}}); err == nil {
		t.Fatal("stored an empty answer, which would leave the question open")
	}
	if _, err := a.SendMessage(c.ID, SendMessageInput{RequestID: ID(), QuestionID: "open", Text: "answer"}); err != nil {
		t.Fatal(err)
	}
	st, _ = a.store.Snapshot()
	if len(st.Runs) != 1 || st.Messages[2].Question.Answer != "answer" || st.Messages[3].Question.PresentedAt == "" {
		t.Fatal("expected a single answer and promotion of the next open question", st.Messages)
	}
}

func TestOffPageWorkAnswerChecksOriginalCardAndReplaysOnce(t *testing.T) {
	a := workApp(t)
	created := controlTestRoutine(t, a, saveTestRoutine(t, a), "run")
	st, _ := a.store.Snapshot()
	w := st.WorkItem(created.WorkItemID)
	a.status(w.ActiveRunID, "running", "worker", "", nil)
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		st.Run(w.ActiveRunID).Report = &WorkReport{Outcome: "needs_input", Summary: "Ready", Question: "Which branch?"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	a.status(w.ActiveRunID, "completed", "done", "", nil)
	st, _ = a.store.Snapshot()
	w = st.WorkItem(w.ID)
	card := len(st.Messages) - 1
	original := st.Messages[card]
	if original.ID != w.QuestionID || original.Question == nil {
		t.Fatal("missing work question")
	}
	if err := a.SelectPendingQuestion(w.QuestionID); err != nil {
		t.Fatal(err)
	}
	if err := a.store.Update("fixture", "", "", func(st *State) error {
		for range 100 {
			st.Messages = append(st.Messages, Message{ID: ID(), ConversationID: w.ConversationID, Role: "assistant", Text: "Newer"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SendMessage(w.ConversationID, SendMessageInput{RequestID: ID(), Text: "main", QuestionID: w.QuestionID}); err == nil {
		t.Fatal("work answer became a chat message")
	}
	input := WorkInput{RequestID: ID(), QuestionID: w.QuestionID, Text: "main"}
	for _, change := range []string{"missing", "moved", "answered", "expired", "valid"} {
		if err := a.store.Update("fixture", "", "", func(st *State) error {
			m := original
			q := *original.Question
			m.Question = &q
			st.WorkItem(w.ID).InputDeadline = w.InputDeadline
			switch change {
			case "missing":
				m.Question = nil
			case "moved":
				m.ConversationID = "other"
			case "answered":
				q.Answer = "elsewhere"
			case "expired":
				st.WorkItem(w.ID).InputDeadline = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
			}
			st.Messages[card] = m
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if change == "valid" {
			break
		}
		if _, err := a.ContinueWork(w.ID, input, false); err == nil {
			t.Fatal("accepted invalid work answer", change)
		}
		current, _ := a.store.Snapshot()
		if len(current.Runs) != len(st.Runs) || current.WorkItem(w.ID).Status != "waiting_input" {
			t.Fatal("rejected answer changed execution state", change)
		}
	}
	first, err := a.ContinueWork(w.ID, input, false)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := a.ContinueWork(w.ID, input, false)
	if err != nil || replay.ID != first.ID {
		t.Fatal("lost receipt created another continuation", err)
	}
	input.RequestID = ID()
	if _, err := a.ContinueWork(w.ID, input, false); err == nil {
		t.Fatal("accepted a second answer")
	}
	after, _ := a.store.Snapshot()
	if len(after.Runs) != len(st.Runs)+1 || after.WorkItem(w.ID).ActiveRunID != first.ID || after.Messages[card].Question.Answer != input.Text {
		t.Fatal("answer did not continue the original work exactly once")
	}
}

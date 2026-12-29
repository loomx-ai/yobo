package chat

import "time"

func (m *Message) hasOpenQuestion() bool {
	return !m.Historical && m.Question != nil && m.Question.Answer == "" && m.Question.Resolution == ""
}

func OpenQuestion(messages []Message, id string) *Message {
	for i := range messages {
		m := &messages[i]
		if m.ID == id && m.hasOpenQuestion() {
			return m
		}
	}
	return nil
}

// PresentQuestions fills conversations that do not already have an answer target.
func PresentQuestions(messages []Message, at time.Time, wait time.Duration) []*Question {
	occupied := map[string]bool{}
	for _, m := range messages {
		if m.hasOpenQuestion() && m.Question.PresentedAt != "" {
			occupied[m.ConversationID] = true
		}
	}
	var presented []*Question
	for i := range messages {
		m := &messages[i]
		q := m.Question
		if !m.hasOpenQuestion() || q.PresentedAt != "" || occupied[m.ConversationID] {
			continue
		}
		q.present(at, wait)
		presented = append(presented, q)
		occupied[m.ConversationID] = true
	}
	return presented
}

func FocusQuestion(messages []Message, target Message, at time.Time, wait time.Duration) bool {
	firstPresentation := target.Question.FirstPresentedAt == ""
	for i := range messages {
		m := &messages[i]
		q := m.Question
		if m.ConversationID != target.ConversationID || !m.hasOpenQuestion() {
			continue
		}
		if m.ID == target.ID {
			q.present(at, wait)
		} else {
			q.PresentedAt = ""
		}
	}
	return firstPresentation
}

func (q *Question) present(at time.Time, wait time.Duration) {
	q.PresentedAt = at.UTC().Format(time.RFC3339Nano)
	if q.FirstPresentedAt == "" {
		q.FirstPresentedAt = q.PresentedAt
		q.Expires = at.Add(wait).UTC().Format(time.RFC3339Nano)
	}
}

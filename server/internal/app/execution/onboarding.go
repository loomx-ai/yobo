package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

// Introduction and its conversation are created in the same store transaction as the Bot.
func introduce(st *state.State, b bots.Bot) chat.Conversation {
	goal := fmt.Sprintf("The user has just created you. Your name is %s and your role is %s. Use your instructions to introduce yourself briefly, then ask what the user wants help with. Use Chinese if there is no user message and no configured reply language. When choices are useful, use ask_user to generate a question and options from the context, not a generic list of features. If your role is unclear, ask first. Do not invent mail, calendar, browser, or other unavailable capabilities. Only converse in this turn; do not create or delegate work.", b.Name, b.Role)
	for i := range st.Runs {
		r := &st.Runs[i]
		if r.BotID != b.ID || r.RequestID != "introduction:"+b.ID {
			continue
		}
		if r.Status == "failed" || r.Status == "interrupted" || r.Status == "cancelled" {
			hasReply := false
			for _, m := range st.Messages {
				if m.ConversationID == r.ConversationID {
					hasReply = true
				}
			}
			if !hasReply {
				r.Status, r.Phase, r.Error, r.Updated = "queued", "introduction", "", state.Now()
				r.Engine, r.Model, r.Instructions, r.Goal = b.Engine, st.BotModel(b), b.Instructions, goal
				r.ReasoningEffort = b.ReasoningEffort
				r.ServiceTier = b.ServiceTier
				r.ApprovalMode = botApprovalMode(b)
			}
		}
		return *st.Conversation(r.ConversationID)
	}
	c := *st.EnsureBotConversation(b.ID)
	st.Runs = append(st.Runs, state.Run{
		ApprovalMode: botApprovalMode(b),
		ID:           state.ID(), ConversationID: c.ID, BotID: b.ID, RequestID: "introduction:" + b.ID,
		Goal: goal, Workdir: c.Workdir, Engine: b.Engine, Model: st.BotModel(b), ReasoningEffort: b.ReasoningEffort, ServiceTier: b.ServiceTier, Instructions: b.Instructions,
		Status: "queued", Phase: "introduction", Role: "router", Source: "introduction", StartState: "not_started", Files: []string{}, NativeIDs: []string{}, Created: state.Now(), Updated: state.Now(),
	})
	return c
}

func questionTool() engine.ToolSpec {
	return engine.ToolSpec{Name: "ask_user", Description: "Show a question card when the user must provide information or choose an option. Base the question and options on the current conversation. The user can also answer in their own words. In the first interaction, place the brief introduction in message and do not repeat it outside the card. After a successful call, end the turn and wait for the user's reply.", Schema: schema(object{
		"message":     field("Optional short note before the question"),
		"question":    field("Question for the user"),
		"options":     object{"type": "array", "items": field("One possible answer"), "minItems": 2, "maxItems": 6},
		"multiSelect": object{"type": "boolean", "description": "Whether the user can select multiple options"},
	}, "message", "question", "options", "multiSelect")}
}

func (a *Service) askUser(r state.Run, raw json.RawMessage) (string, error) {
	var p struct {
		Message     string   `json:"message"`
		Question    string   `json:"question"`
		Options     []string `json:"options"`
		MultiSelect bool     `json:"multiSelect"`
	}
	if len(raw) > 16000 || json.Unmarshal(raw, &p) != nil {
		return "", errors.New("Invalid question format.")
	}
	p.Question = strings.TrimSpace(p.Question)
	if p.Question == "" || len(p.Question) > 2000 || len(p.Message) > 4000 || len(p.Options) < 2 || len(p.Options) > 6 {
		return "", errors.New("Provide a question with 2 to 6 options.")
	}
	seen := map[string]bool{}
	for i, option := range p.Options {
		option = strings.TrimSpace(option)
		if option == "" || len(option) > 300 || seen[option] {
			return "", errors.New("Question options must be nonempty, unique, and at most 300 bytes.")
		}
		seen[option], p.Options[i] = true, option
	}
	m := chat.Message{ID: state.ID(), ConversationID: r.ConversationID, RunID: r.ID, Role: "assistant", Text: strings.TrimSpace(p.Message), Created: state.Now(), Unread: true, Question: &chat.Question{Text: p.Question, Options: p.Options, MultiSelect: p.MultiSelect}}
	e := a.store.Update("question.created", r.ConversationID, r.ID, func(st *state.State) error {
		current := st.Run(r.ID)
		if current == nil || terminal(current.Status) || current.Status == "cancelling" {
			return errors.New("The conversation has stopped.")
		}
		for _, existing := range st.Messages {
			if existing.RunID == r.ID && existing.Question != nil && existing.Question.Answer == "" {
				return errors.New("A question is already awaiting an answer. Wait for the user to reply.")
			}
		}
		st.Messages = append(st.Messages, m)
		presentQuestions(st, time.Now())
		return nil
	})
	return "Question shown. End this turn and wait for the user's next reply.", e
}

package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

// A null target would otherwise decode to the empty string, silently changing
// an answer, edit or continuation into a new message. Legacy clients send "".
type commandTarget string

func (id *commandTarget) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("Expected a command target.")
	}
	return json.Unmarshal(raw, (*string)(id))
}

func (a *API) sendMessage(w http.ResponseWriter, r *http.Request) {
	var p struct {
		chat.SendMessageInput
		Question commandTarget `json:"questionId"`
		Edit     commandTarget `json:"editMessageId"`
		Reminder commandTarget `json:"reminderId"`
	}
	if err := readJSON(w, r, &p); err != nil {
		respond(w, err, nil)
		return
	}
	p.QuestionID, p.EditMessageID, p.ReminderID = string(p.Question), string(p.Edit), string(p.Reminder)
	out, err := a.execution.SendMessage(r.PathValue("id"), p.SendMessageInput)
	respond(w, err, publicRun(out))
}

func (a *API) markMessagesRead(w http.ResponseWriter, r *http.Request) {
	var input chat.MarkMessagesReadInput
	if err := readJSON(w, r, &input); err != nil {
		respond(w, err, nil)
		return
	}
	respond(w, a.execution.MarkMessagesRead(r.PathValue("id"), input), object{"ok": true})
}

func (a *API) stopConversation(w http.ResponseWriter, r *http.Request) {
	var input state.StopConversationInput
	if err := readJSON(w, r, &input); err != nil {
		respond(w, err, nil)
		return
	}
	err := a.execution.StopConversation(r.PathValue("id"), input, nil)
	if err == state.ErrSyncContext {
		jsonResponse(w, http.StatusConflict, object{"error": "execution_context_changed"})
		return
	}
	respond(w, err, object{"ok": true})
}

package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"yobo/server/internal/routines"
	"yobo/server/internal/work"
)

type EnvironmentCheckInput struct {
	Confirmed  bool   `json:"confirmed" required:"true"`
	RecoveryID string `json:"recoveryId,omitempty"`
}

type SelectQuestionInput struct {
	QuestionID string `json:"questionId" required:"true"`
}

func (a *API) routineRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/conversations/{id}/monitored-messages", func(w http.ResponseWriter, r *http.Request) {
		st := a.store.BusinessView()
		query := r.URL.Query()
		jsonResponse(w, 200, st.MonitoredMessages(r.PathValue("id"), query.Get("routine"), query.Get("before")))
	})
	mux.HandleFunc("POST /v1/routines/{id}/event-account", func(w http.ResponseWriter, r *http.Request) {
		var p routines.EventAccountInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.eventTasks.BindEventAccount(r.Context(), r.PathValue("id"), p.Profile, p.ExpectedVersion), object{"ok": true})
	})
	mux.HandleFunc("PATCH /v1/routines/{id}/migration-directory", func(w http.ResponseWriter, r *http.Request) {
		var input routines.MigratedRoutineDirectoryInput
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.execution.ConfigureMigratedRoutineDirectory(r.PathValue("id"), input), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runs/{id}/summarize", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.execution.Summarize(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.execution.Cancel(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/approvals/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var p ResolveApprovalInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, a.execution.Resolve(r.PathValue("id"), p.Digest, p.Decision), object{"ok": true})
	})

	mux.HandleFunc("POST /v1/questions/{id}/select", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.execution.SelectPendingQuestion(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/routines/{id}/control", func(w http.ResponseWriter, r *http.Request) {
		var p routines.RoutineControlInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		if p.Action != "pause" && p.Action != "resume" {
			respond(w, errors.New("Only pause and resume are available outside chat."), nil)
			return
		}
		out, e := a.execution.ControlRoutine(r.PathValue("id"), p)
		respond(w, e, out)
	})
	mux.HandleFunc("POST /v1/work-items/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.execution.CancelWork(r.PathValue("id")), object{"ok": true})
	})
	continuation := func(retry bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var p struct {
				work.Input
				Question commandTarget   `json:"questionId"`
				Intent   json.RawMessage `json:"intentId"`
			}
			if e := readJSON(w, r, &p); e != nil {
				respond(w, e, nil)
				return
			}
			p.QuestionID = string(p.Question)
			// Omission is a regular work input. An explicit empty or null
			// revision target must never fall back to an ordinary instruction.
			if p.Intent != nil && (json.Unmarshal(p.Intent, &p.IntentID) != nil || p.IntentID == "") {
				respond(w, errors.New("Expected a command target."), nil)
				return
			}
			out, e := a.execution.ContinueWork(r.PathValue("id"), p.Input, retry)
			respond(w, e, publicRun(out))
		}
	}
	mux.HandleFunc("POST /v1/work-items/{id}/inputs", continuation(false))
	mux.HandleFunc("POST /v1/work-items/{id}/retry", continuation(true))
	mux.HandleFunc("POST /v1/work-items/{id}/question", func(w http.ResponseWriter, r *http.Request) {
		var p SelectQuestionInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, a.execution.SelectQuestion(r.PathValue("id"), p.QuestionID), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/environment/check", func(w http.ResponseWriter, r *http.Request) {
		var p EnvironmentCheckInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, a.execution.ClearEnvironmentHold(p.Confirmed, p.RecoveryID), object{"ok": true})
	})
}

package httpapi

import (
	"net/http"
	"strconv"

	"yobo/server/internal/assistant"
)

func (a *API) assistantRoutes(mux *http.ServeMux) {
	if a.Assistant == nil {
		return
	}
	mux.HandleFunc("GET /v1/assistant", func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		view := a.Assistant.View(offset)
		if a.connections != nil {
			view.Sources = a.connections.GitHubSourceViews()
		}
		if a.dingTalk != nil {
			view.DingTalkTarget, view.DingTalkTargets = a.dingTalk.AssistantTargets()
			view.DingTalkObservation, view.DingTalkObservationTargets = a.dingTalk.AssistantObservationTargets()
		}
		respond(w, nil, view)
	})
	mux.HandleFunc("POST /v1/assistant", func(w http.ResponseWriter, r *http.Request) {
		var p assistant.Command
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		if a.connections != nil {
			switch p.Action {
			case "authorize_github":
				_, err := a.connections.AuthorizeGitHubSource(p.ConnectionID, p.Repository)
				respond(w, err, assistant.Result{Settings: a.Assistant.View(0).Settings})
				return
			case "revoke_source":
				respond(w, a.connections.RevokeGitHubSource(p.SourceID), assistant.Result{Settings: a.Assistant.View(0).Settings})
				return
			}
		}
		if a.dingTalk != nil && (p.Action == "set_dingtalk" || p.Action == "test_dingtalk") {
			var err error
			if p.Action == "set_dingtalk" {
				err = a.dingTalk.SetAssistantTarget(p.DingTalkAccountID, p.DingTalkReceiptID)
			} else {
				err = a.dingTalk.TestAssistantTarget(p.DingTalkAccountID, p.DingTalkReceiptID)
			}
			respond(w, err, assistant.Result{Settings: a.Assistant.View(0).Settings})
			return
		}
		if a.dingTalk != nil && p.Action == "set_dingtalk_observation" {
			err := a.dingTalk.SetAssistantObservation(p.DingTalkAccountID, p.DingTalkReceiptID)
			respond(w, err, assistant.Result{Settings: a.Assistant.View(0).Settings})
			return
		}
		if a.AssistantSync != nil && (p.Action == "enable_sync" || p.Action == "disable_sync") {
			err := a.AssistantSync.Configure(r.Context(), p.Action == "enable_sync", p.SyncScopes)
			respond(w, err, assistant.Result{Settings: a.Assistant.View(0).Settings})
			return
		}
		result, err := a.Assistant.Command(p)
		respond(w, err, result)
	})
}

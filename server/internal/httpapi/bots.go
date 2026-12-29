package httpapi

import (
	"errors"
	"net/http"

	"yobo/server/internal/bots"
	"yobo/server/internal/engine"
)

func (a *API) botRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/bot-avatars", func(w http.ResponseWriter, r *http.Request) {
		var input engine.AvatarRequest
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		result, err := a.bots.Engines.GenerateAvatar(r.Context(), input)
		if err != nil {
			respond(w, errors.New("Avatar generation failed."), nil)
			return
		}
		respond(w, nil, result)
	})
	mux.HandleFunc("POST /v1/bots", func(w http.ResponseWriter, r *http.Request) {
		var b bots.Bot
		if e := readJSON(w, r, &b); e != nil {
			jsonResponse(w, 400, object{"error": e.Error()})
			return
		}
		saved, err := a.bots.SaveBot(r.Context(), b)
		respond(w, err, saved)
	})
	mux.HandleFunc("PUT /v1/bots/{id}/model", func(w http.ResponseWriter, r *http.Request) {
		var p bots.SetModelInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		saved, err := a.bots.SetBotModel(r.Context(), r.PathValue("id"), p)
		respond(w, err, saved)
	})
	mux.HandleFunc("PATCH /v1/bots/{id}/identity", func(w http.ResponseWriter, r *http.Request) {
		var p bots.UpdateBotIdentityInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		saved, err := a.bots.UpdateBotIdentity(r.PathValue("id"), p)
		respond(w, err, saved)
	})
	mux.HandleFunc("PATCH /v1/bots/{id}/instructions", func(w http.ResponseWriter, r *http.Request) {
		var p bots.UpdateBotInstructionsInput
		if err := readJSON(w, r, &p); err != nil || p.Instructions == nil {
			respond(w, errors.New("The request is invalid or too large."), nil)
			return
		}
		saved, err := a.bots.UpdateBotInstructions(r.PathValue("id"), *p.Instructions)
		respond(w, err, saved)
	})
	mux.HandleFunc("PUT /v1/bots/{id}/approval-mode", func(w http.ResponseWriter, r *http.Request) {
		var p bots.SetApprovalModeInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		saved, err := a.bots.SetBotApprovalMode(r.PathValue("id"), p)
		respond(w, err, saved)
	})
	mux.HandleFunc("POST /v1/bots/{id}/introduction", func(w http.ResponseWriter, r *http.Request) {
		c, e := a.execution.IntroduceBot(r.PathValue("id"))
		respond(w, e, c)
	})

	mux.HandleFunc("PATCH /v1/bots/{id}/sidebar", func(w http.ResponseWriter, r *http.Request) {
		var input bots.BotSidebarInput
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.bots.UpdateBotSidebar(r.PathValue("id"), input), object{"ok": true})
	})
	mux.HandleFunc("DELETE /v1/bots/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.bots.DeleteBot(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/bot-groups", func(w http.ResponseWriter, r *http.Request) {
		var input bots.CreateBotGroupInput
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		g, err := a.bots.CreateBotGroup(input)
		respond(w, err, g)
	})
	mux.HandleFunc("PATCH /v1/bot-groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		var input bots.UpdateBotGroupInput
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.bots.UpdateBotGroup(r.PathValue("id"), input), object{"ok": true})
	})
	mux.HandleFunc("DELETE /v1/bot-groups/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.bots.DeleteBotGroup(r.PathValue("id")), object{"ok": true})
	})
}

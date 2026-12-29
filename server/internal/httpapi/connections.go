package httpapi

import (
	"net/http"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/catalog"
)

type RenameConnectionInput struct {
	Alias            string `json:"alias" required:"true"`
	ExpectedRevision int    `json:"expectedRevision" required:"true"`
}

type CloseConnectorRecoveryReviewInput struct {
	ReviewID string `json:"reviewId" required:"true"`
}

func (a *API) connectorRoutes(mux *http.ServeMux) {
	a.accountRoutes(mux)
	mux.HandleFunc("GET /v1/connector-apps/dingtalk-personal/runtime", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.DingTalkRuntime(r.Context(), false)
		respond(w, err, out)
	})
	mux.HandleFunc("POST /v1/connector-apps/dingtalk-personal/login", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.DingTalkRuntime(r.Context(), true)
		respond(w, err, out)
	})
	mux.HandleFunc("GET /v1/connector-apps", func(w http.ResponseWriter, r *http.Request) { respond(w, nil, a.connections.Apps(r.Context())) })
	mux.HandleFunc("GET /v1/connector-apps/{appId}/setup", func(w http.ResponseWriter, r *http.Request) {
		setup, err := catalog.Details(r.PathValue("appId"))
		respond(w, err, setup)
	})
	mux.HandleFunc("POST /v1/connector-apps/{appId}/install", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.Install(r.Context(), r.PathValue("appId"), true), object{"ok": true})
	})
	mux.HandleFunc("DELETE /v1/connector-apps/{appId}/install", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.Install(r.Context(), r.PathValue("appId"), false), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/connector-apps/{appId}/links", func(w http.ResponseWriter, r *http.Request) {
		var p connectors.ConnectorLinkInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		out, err := a.connections.Begin(r.Context(), r.PathValue("appId"), p)
		respond(w, err, out)
	})
	mux.HandleFunc("GET /v1/connector-links/{id}", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.Check(r.Context(), r.PathValue("id"))
		respond(w, err, out)
	})
	mux.HandleFunc("DELETE /v1/connector-links/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.CancelLink(r.Context(), r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("GET /v1/connector-links/{id}/authorization", func(w http.ResponseWriter, r *http.Request) {
		u, err := a.connections.LinkAuthorization(r.PathValue("id"))
		respond(w, err, connectors.ConnectorAuthorizationResult{AuthorizationURL: u})
	})
	mux.HandleFunc("DELETE /v1/connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.Disconnect(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("PATCH /v1/connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		var p RenameConnectionInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.connections.Rename(r.PathValue("id"), p.Alias, p.ExpectedRevision), object{"ok": true})
	})
	mux.HandleFunc("GET /v1/connections/{id}/resources", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.Resources(r.Context(), r.PathValue("id"))
		respond(w, err, out)
	})
	mux.HandleFunc("PUT /v1/bots/{botId}/connection-grants/{connectionId}", func(w http.ResponseWriter, r *http.Request) {
		var p connectors.ConnectionGrantInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.connections.Grant(r.Context(), r.PathValue("botId"), r.PathValue("connectionId"), p), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/connection-requests/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		var p connectors.ResolveConnectionInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.connections.ResolveConnection(r.Context(), r.PathValue("id"), p), object{"ok": true})
	})
	mux.HandleFunc("GET /v1/connector-intents/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.Preview(r.PathValue("id"))
		respond(w, err, out)
	})
	mux.HandleFunc("POST /v1/connector-intents/{id}/recovery-review/close", func(w http.ResponseWriter, r *http.Request) {
		var p CloseConnectorRecoveryReviewInput
		if err := readJSON(w, r, &p); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.connections.CloseRecoveryReview(r.PathValue("id"), p.ReviewID), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/connector-intents/{id}/receipt/check", func(w http.ResponseWriter, r *http.Request) {
		out, err := a.connections.CheckReceipt(r.Context(), r.PathValue("id"))
		respond(w, err, out)
	})
}

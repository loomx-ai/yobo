package httpapi

import (
	"net/http"

	"yobo/server/internal/connectors"
)

func (a *API) accountRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/account/connections/sync", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.SyncCloudConnections(r.Context()), object{"ok": true})
	})
	mux.HandleFunc("GET /v1/account", func(w http.ResponseWriter, r *http.Request) { respond(w, nil, a.connections.Account().Status()) })
	mux.HandleFunc("POST /v1/account/login", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.Account().Begin(a.context), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/account/login/cancel", func(w http.ResponseWriter, r *http.Request) {
		a.connections.Account().CancelLogin()
		respond(w, nil, object{"ok": true})
	})
	mux.HandleFunc("GET /v1/account/authorization", func(w http.ResponseWriter, r *http.Request) {
		u, err := a.connections.Account().Authorization()
		respond(w, err, connectors.ConnectorAuthorizationResult{AuthorizationURL: u})
	})
	mux.HandleFunc("POST /v1/account/logout", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.connections.Account().Logout(r.Context()), object{"ok": true})
	})
}

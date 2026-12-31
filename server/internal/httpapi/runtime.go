package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"yobo/server/internal/engine"
	"yobo/server/internal/settings"
)

func (a *API) runtimeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/runtimes/{engine}/models", func(w http.ResponseWriter, r *http.Request) {
		models, e := a.execution.Models(r.Context(), r.PathValue("engine"))
		respond(w, e, models)
	})
	mux.HandleFunc("PUT /v1/settings", func(w http.ResponseWriter, r *http.Request) {
		var p settings.Settings
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		p, e := p.Validated()
		if e != nil {
			respond(w, e, nil)
			return
		}
		e = a.execution.SaveSettings(p)
		respond(w, e, p)
	})
	mux.HandleFunc("POST /v1/runtimes/{engine}/prepare", func(w http.ResponseWriter, r *http.Request) {
		respond(w, a.execution.PrepareRuntime(r.PathValue("engine")), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runtimes/{engine}/cancel-install", func(w http.ResponseWriter, r *http.Request) {
		a.execution.CancelRuntimeInstall(r.PathValue("engine"))
		respond(w, nil, object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runtimes/{engine}/login", func(w http.ResponseWriter, r *http.Request) {
		var options engine.LoginOptions
		if err := readJSON(w, r, &options); err != nil {
			respond(w, err, nil)
			return
		}
		respond(w, a.execution.LoginAgent(r.Context(), r.PathValue("engine"), options), object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runtimes/detect", func(w http.ResponseWriter, r *http.Request) {
		a.execution.DetectRuntimes()
		respond(w, nil, object{"ok": true})
	})
	mux.HandleFunc("POST /v1/runtimes/deepseek/auth", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Key string `json:"key"`
		}
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		if len(p.Key) > 512 {
			respond(w, errors.New("Invalid credential format."), nil)
			return
		}
		a.execution.SetRuntimeKey(strings.TrimSpace(p.Key))
		respond(w, nil, object{"ok": true})
	})
}

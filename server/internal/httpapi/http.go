package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if e := dec.Decode(v); e != nil {
		return errors.New("The request is invalid or too large.")
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return errors.New("The request must contain exactly one JSON object.")
	}
	return nil
}

func (a *API) Handler(token, host, devOrigin, staticDir string) http.Handler {
	mux := http.NewServeMux()
	a.routineRoutes(mux)
	a.assistantRoutes(mux)
	a.connectorRoutes(mux)
	a.botRoutes(mux)
	a.runtimeRoutes(mux)
	if a.Devices != nil {
		a.Devices.RegisterLocal(mux)
	}
	RegisterDingTalk(mux, a.dingTalk)
	mux.HandleFunc("POST /v1/link-preview", linkPreviewHandler())
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { jsonResponse(w, 200, object{"status": "ok"}) })
	mux.HandleFunc("POST /v1/session", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "yobo_session", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		jsonResponse(w, 200, object{"ok": true})
	})
	instance := state.ID()
	mux.HandleFunc("GET /v1/state", func(w http.ResponseWriter, r *http.Request) {
		a.snapshots().serveSnapshot(w, r, instance)
	})
	mux.HandleFunc("POST /v1/conversations/{id}/messages", a.sendMessage)
	mux.HandleFunc("POST /v1/conversations/{id}/read", a.markMessagesRead)
	mux.HandleFunc("POST /v1/conversations/{id}/stop", a.stopConversation)
	a.fileRoutes(mux)
	mux.HandleFunc("GET /v1/events", a.events)
	if staticDir != "" {
		mux.Handle("/", http.FileServer(http.Dir(staticDir)))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if r.Host != host {
			http.Error(w, "invalid host", 403)
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && origin != "http://"+host && origin != devOrigin {
			http.Error(w, "invalid origin", 403)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if credential == "" {
				if c, e := r.Cookie("yobo_session"); e == nil {
					credential = c.Value
				}
			}
			if subtle.ConstantTimeCompare([]byte(credential), []byte(token)) != 1 {
				http.Error(w, "unauthorized", 401)
				return
			}
			if a.Devices != nil && a.Devices.Switching() && r.Method != "GET" && r.URL.Path != "/v1/device-sync/handover" {
				jsonResponse(w, 503, object{"error": "host_switching"})
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func respond(w http.ResponseWriter, e error, v any) {
	if e != nil {
		var conflict *routines.VersionConflict
		if errors.As(e, &conflict) {
			jsonResponse(w, 409, object{"error": e.Error(), "current": conflict.Current})
			return
		}
		jsonResponse(w, 400, object{"error": e.Error()})
		return
	}
	jsonResponse(w, 200, v)
}

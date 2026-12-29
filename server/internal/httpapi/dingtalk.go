package httpapi

import (
	"net/http"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/dingtalk"
)

type DingTalkBindInput struct {
	Candidate string `json:"candidate" required:"true"`
}

func RegisterDingTalk(mux *http.ServeMux, s *dingtalkchannel.Service) {
	if s == nil {
		return
	}
	const path = "/v1/channels/dingtalk"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		respond(w, nil, s.Channels())
	})
	mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		var p dingtalk.Credentials
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		out, e := s.Connect(r.Context(), p)
		respond(w, e, dingtalkchannel.PublicAccount(out))
	})
	mux.HandleFunc("PUT "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		var p dingtalk.Settings
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, s.Save(r.PathValue("id"), p), object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/{id}/match", func(w http.ResponseWriter, r *http.Request) {
		var t dingtalk.Target
		if e := readJSON(w, r, &t); e != nil {
			respond(w, e, nil)
			return
		}
		out, err := s.Match(r.PathValue("id"), t)
		respond(w, err, out)
	})
	mux.HandleFunc("POST "+path+"/{id}/template", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Template string `json:"template"`
		}
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, s.VerifyTemplate(r.Context(), r.PathValue("id"), p.Template), object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/{id}/notifications", func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Target   string   `json:"target"`
			Test     bool     `json:"test"`
			Routines []string `json:"routines"`
		}
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, s.SetNotifications(r.PathValue("id"), p.Target, p.Test, p.Routines), object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/{id}/bind-owner", func(w http.ResponseWriter, r *http.Request) {
		var p DingTalkBindInput
		if e := readJSON(w, r, &p); e != nil {
			respond(w, e, nil)
			return
		}
		respond(w, s.BindOwner(r.PathValue("id"), p.Candidate), object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/{id}/disconnect", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.Disconnect(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("DELETE "+path+"/{id}", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.Delete(r.PathValue("id")), object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/{id}/reconnect", func(w http.ResponseWriter, r *http.Request) {
		s.Reconnect(r.PathValue("id"))
		respond(w, nil, object{"ok": true})
	})
	mux.HandleFunc("POST "+path+"/deliveries/{delivery}/retry", func(w http.ResponseWriter, r *http.Request) {
		respond(w, s.Retry(r.PathValue("delivery")), object{"ok": true})
	})
}

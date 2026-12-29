package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"yobo/server/internal/workspace"
)

func (a *API) fileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/conversations/{id}/files", a.upload)
	mux.HandleFunc("GET /v1/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		f, e := a.execution.File(r.PathValue("id"))
		if e != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(f.Name)))
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, f.LocalPath)
	})
	mux.HandleFunc("GET /v1/files/{id}/preview", func(w http.ResponseWriter, r *http.Request) {
		f, e := a.execution.File(r.PathValue("id"))
		if e != nil {
			respond(w, e, nil)
			return
		}
		fd, e := os.Open(f.LocalPath)
		if e != nil {
			respond(w, e, nil)
			return
		}
		b, e := workspace.ReadLimited(fd, 128<<10)
		if e != nil {
			respond(w, e, nil)
			return
		}
		if strings.IndexByte(string(b), 0) >= 0 {
			respond(w, errors.New("Text preview is unavailable for this file. Open the file to view it."), nil)
			return
		}
		jsonResponse(w, 200, object{"text": string(b), "before": f.Before, "name": f.Name})
	})
	mux.HandleFunc("GET /v1/files/{id}/location", func(w http.ResponseWriter, r *http.Request) {
		f, e := a.execution.File(r.PathValue("id"))
		respond(w, e, object{"path": f.LocalPath})
	})
}

func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 21<<20)
	if e := r.ParseMultipartForm(21 << 20); e != nil {
		respond(w, errors.New("Attachments must not exceed 20 MiB."), nil)
		return
	}
	defer r.MultipartForm.RemoveAll()
	source, header, e := r.FormFile("file")
	if e != nil {
		respond(w, e, nil)
		return
	}
	defer source.Close()
	file, err := a.execution.AttachFile(r.PathValue("id"), header.Filename, source)
	respond(w, err, file)
}

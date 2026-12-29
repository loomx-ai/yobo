package httpapi

import (
	"net/http"

	"yobo/server/internal/linkpreview"
)

func linkPreviewHandler() http.HandlerFunc {
	service := linkpreview.New()
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			URL string `json:"url"`
		}
		if err := readJSON(w, r, &input); err != nil {
			respond(w, err, nil)
			return
		}
		preview, err := service.Preview(r.Context(), input.URL)
		respond(w, err, preview)
	}
}

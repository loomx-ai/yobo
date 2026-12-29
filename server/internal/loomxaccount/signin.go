package loomxaccount

import (
	_ "embed"
	"encoding/base64"
	"html/template"
	"net/http"

	"yobo/server/internal/productcopy"
)

// The callback listener shuts down after this response. Embed every asset
// so the browser never has to make another request, even for the artwork.

//go:embed signin/result.html
var resultHTML string

//go:embed signin/bot.webp
var mascot []byte

//go:embed signin/waves.svg
var waves []byte

var resultPage = template.Must(template.New("result").Parse(resultHTML))

func writeSignInResult(w http.ResponseWriter, language string, err error) {
	status := http.StatusBadRequest
	heading, message := "Sign-in failed", "Return to Yobo to see what happened and try again."
	switch err {
	case nil:
		status = http.StatusOK
		heading, message = "Signed in to Yobo", "You can now close this page and return to Yobo."
	case errSignInCanceled:
		heading, message = "Sign-in canceled", "Return to Yobo to sign in again."
	}

	nonce := randomAccountToken()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'nonce-"+nonce+"'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.WriteHeader(status)
	_ = resultPage.Execute(w, struct {
		Language, Heading, Message string
		Nonce, Mascot, Waves       string
		Success                    bool
	}{
		Language: productcopy.Locale(language),
		Heading:  productcopy.Text(language, heading),
		Message:  productcopy.Text(language, message),
		Nonce:    nonce,
		Mascot:   base64.StdEncoding.EncodeToString(mascot),
		Waves:    base64.StdEncoding.EncodeToString(waves),
		Success:  err == nil,
	})
}

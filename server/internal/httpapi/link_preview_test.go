package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLinkPreviewEndpointRequiresSession(t *testing.T) {
	a := &API{}
	handler := a.Handler("secret", "127.0.0.1:1234", "", "")
	for _, token := range []string{"", "secret"} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:1234/v1/link-preview", strings.NewReader(`{"url":"file:///etc/passwd"}`))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		want := 401
		if token != "" {
			want = 400
		}
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
	}
}

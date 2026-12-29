package execution

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSettingsLanguageValidationAndPersistence(t *testing.T) {
	a := testApp(t)
	db := testSQLite(t, a.dataDir)
	handler := a.Handler("secret", "127.0.0.1:1234", "", "")
	st, _ := a.store.Snapshot()
	if st.Settings.Theme != "system" {
		t.Fatalf("default theme = %q", st.Settings.Theme)
	}
	if st.Settings.Language != "system" {
		t.Fatalf("default language = %q", st.Settings.Language)
	}
	settings := st.Settings
	settings.Theme = "dark"
	for _, language := range []string{"system", "en", "zh-CN", "zh-TW", "", "invalid"} {
		settings.Language = language
		body, _ := json.Marshal(settings)
		r := httptest.NewRequest(http.MethodPut, "http://127.0.0.1:1234/v1/settings", bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer secret")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if language == "invalid" {
			if w.Code == http.StatusOK {
				t.Fatal("unsupported language accepted")
			}
			continue
		}
		if w.Code != http.StatusOK {
			t.Fatalf("save %q: %s", language, w.Body.String())
		}
		want := language
		if want == "" {
			want = "system"
		}
		var persisted []byte
		if err := db.QueryRow("SELECT body FROM state WHERE id=1").Scan(&persisted); err != nil {
			t.Fatal(err)
		}
		var saved State
		if err := json.Unmarshal(persisted, &saved); err != nil {
			t.Fatal(err)
		}
		if saved.Settings.Language != want || saved.Settings.Theme != "dark" {
			t.Fatalf("preferences not persisted: %+v", saved.Settings)
		}
	}
}

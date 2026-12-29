package execution

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestQoderReasoningPersistence(t *testing.T) {
	a, _, _ := fakeACPApp(t, "qoder")
	a.store = onboardingApp(t).store
	if _, err := a.Models(codexTestContext(t), "qoder"); err != nil {
		t.Fatal(err)
	}
	w := onboardingPost(a, "/v1/bots", `{"name":"Qoder reasoner","engine":"qoder","model":"model-one","reasoningEffort":"none"}`)
	if w.Code != 200 {
		t.Fatal(w.Body)
	}
	var b Bot
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	st, _ := a.store.Snapshot()
	if b.ReasoningEffort != "none" || st.Runs[0].ReasoningEffort != "none" {
		t.Fatal("introduction lost the thinking-off selection")
	}
	if err := a.status(st.Runs[0].ID, "completed", "router", "done", nil); err != nil {
		t.Fatal(err)
	}
	put := func(model, effort string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(object{"expectedEngine": "qoder", "engine": "qoder", "model": model, "reasoningEffort": effort})
		r := httptest.NewRequest("PUT", "http://localhost:1234/v1/bots/"+b.ID+"/model", strings.NewReader(string(body)))
		r.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		a.Handler("test", "localhost:1234", "", "").ServeHTTP(w, r)
		return w
	}
	if w := put("model-two", "none"); w.Code != 400 {
		t.Fatal("incompatible model switch was accepted", w.Body)
	}
	if w := put("auto", "high"); w.Code != 400 {
		t.Fatal("Auto accepted an explicit effort", w.Body)
	}
	if w := put("model-two", "max"); w.Code != 200 {
		t.Fatal(w.Body)
	}
	st, _ = a.store.Snapshot()
	if st.Bot(b.ID).ReasoningEffort != "max" || st.Runs[0].ReasoningEffort != "none" {
		t.Fatal("effort update changed previous execution or was not persisted")
	}
	if w := put("model-two", ""); w.Code != 200 {
		t.Fatal("cannot restore native default", w.Body)
	}
}

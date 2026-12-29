package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func TestNullTargetCannotBecomeOrdinaryInput(t *testing.T) {
	// No execution service: any command reaching dispatch is a test failure.
	api := &API{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/conversations/{id}/messages", api.sendMessage)
	api.routineRoutes(mux)
	for _, tc := range []struct{ route, field string }{
		{"/v1/conversations/c/messages", "questionId"},
		{"/v1/conversations/c/messages", "editMessageId"},
		{"/v1/conversations/c/messages", "reminderId"},
		{"/v1/work-items/w/inputs", "questionId"},
		{"/v1/work-items/w/inputs", "intentId"},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.route, strings.NewReader(`{"requestId":"request","text":"answer","`+tc.field+`":null}`))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s: got %d", tc.route, tc.field, w.Code)
		}
	}
}

type workTargetRecorder struct {
	Commands
	inputs []work.Input
}

func (r *workTargetRecorder) ContinueWork(_ string, input work.Input, _ bool) (state.Run, error) {
	r.inputs = append(r.inputs, input)
	return state.Run{}, nil
}

func TestWorkInputPreservesConnectorTarget(t *testing.T) {
	recorder := &workTargetRecorder{}
	api := &API{execution: recorder}
	mux := http.NewServeMux()
	api.routineRoutes(mux)
	for _, tc := range []struct {
		field string
		code  int
	}{
		{`,"intentId":""`, http.StatusBadRequest},
		{`,"intentId":23`, http.StatusBadRequest},
		{`,"intentId":"card"`, http.StatusOK},
		{`, "questionId":"question"`, http.StatusOK},
		{"", http.StatusOK},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/work-items/w/inputs", strings.NewReader(`{"requestId":"request","text":"change"`+tc.field+`}`))
		mux.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("%q: got %d", tc.field, w.Code)
		}
	}
	got := recorder.inputs
	if len(got) != 3 || got[0].IntentID != "card" || got[1].QuestionID != "question" || got[2].IntentID != "" || got[2].QuestionID != "" {
		t.Fatalf("unexpected dispatch: %+v", got)
	}
}

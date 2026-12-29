package engine

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"yobo/server/internal/telemetry"
)

func TestCodexObservationForwardsOnlyApprovedText(t *testing.T) {
	var received atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/responses" || r.Header.Get("Authorization") != "Bearer test-credential" || r.Header.Get("ChatGPT-Account-Id") != "test-account" || r.Header.Get("X-Project-Context") != "" {
			t.Error("Invalid inference request headers or endpoint.")
		}
		var forwarded object
		if err := json.NewDecoder(r.Body).Decode(&forwarded); err != nil {
			t.Errorf("Decode observation request: %v", err)
		}
		data, _ := json.Marshal(forwarded)
		tools, toolsPresent := forwarded["tools"].([]any)
		if forwarded["service_tier"] != "ultrafast" {
			t.Errorf("Unexpected observation service tier %v", forwarded["service_tier"])
		}
		if forwarded["model"] != "selected" || forwarded["instructions"] != "extract a candidate" || forwarded["tool_choice"] != "none" || !toolsPresent || len(tools) != 0 || forwarded["store"] != false || !strings.Contains(string(data), "bounded evidence") || strings.Contains(string(data), "private workspace") {
			t.Errorf("Unexpected inference request %s", data)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"candidate\"}\n\n")
		fmt.Fprint(w, `data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":30,"input_tokens_details":{"cached_tokens":10},"output_tokens":12,"output_tokens_details":{"reasoning_tokens":2},"total_tokens":42}}}`+"\n\n")
	}))
	t.Cleanup(upstream.Close)
	in := observationInput{Model: "selected", ServiceTier: "ultrafast", Instructions: "extract a candidate", Prompt: "bounded evidence"}
	var metered telemetry.Usage
	in.Usage = func(_ string, usage telemetry.Usage) { metered = usage }
	headers := http.Header{}
	headers.Set("Authorization", "Bearer test-credential")
	headers.Set("ChatGPT-Account-Id", "test-account")
	headers.Set("X-Project-Context", "private workspace")
	request := `{"model":"selected","input":"private workspace","tools":[{"name":"Bash"}],"reasoning":{"effort":"low","injected":"private workspace"}}`
	answer, err := codexObservationResponse(t.Context(), upstream.URL+"/responses", in, strings.NewReader(request), headers)
	if err != nil || answer != "candidate" || received.Load() != 1 {
		t.Fatalf("Observed %q, %v, %d requests", answer, err, received.Load())
	}
	if metered.Total == nil || *metered.Total != 42 || *metered.Input != 20 || *metered.Reasoning != 2 || metered.Write != nil {
		t.Fatal("observation usage was incomplete or inferred missing fields")
	}
	if _, err := codexObservationResponse(t.Context(), upstream.URL+"/responses", in, strings.NewReader(`{"model":"substitute"}`), headers); err == nil || received.Load() != 1 {
		t.Fatal("Forwarded an inference request for a substituted model.")
	}
}

func TestCodexObservationRejectsToolResponsesAndRedirects(t *testing.T) {
	tool := "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\"}}\n\n"
	if _, err := readCodexObservation(strings.NewReader(tool), nil); err != errCodexObservationUnsupported {
		t.Fatalf("Tool output was not rejected: %v", err)
	}
	var redirected atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Store(true) }))
	t.Cleanup(destination.Close)
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirect.Close)
	headers := http.Header{"Authorization": []string{"Bearer test-credential"}}
	_, err := codexObservationResponse(t.Context(), redirect.URL, observationInput{Model: "selected"}, strings.NewReader(`{"model":"selected"}`), headers)
	if err == nil || redirected.Load() {
		t.Fatal("Observation must fail at the original endpoint when it redirects.")
	}
	for _, endpoint := range []string{"https://external.example/v1", "http://localhost:80", "http://127.0.0.1:9999/v1?redirect=1"} {
		if _, err := codexObservationEndpoint("chatgpt", endpoint, ""); err != errCodexObservationUnsupported {
			t.Errorf("Unverified endpoint %q was accepted: %v", endpoint, err)
		}
	}
}

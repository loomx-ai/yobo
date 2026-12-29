package devicesync

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"yobo/server/internal/state"
)

func TestSignedApprovalRaceReturnsOneReceiptAndSameDecisionToBothDevices(t *testing.T) {
	f := newFixture(t)
	phone, desktop := newTestDevice(), newTestDevice()
	for _, device := range []testDevice{phone, desktop} {
		f.addDevice(t, device, []string{state.SyncView, state.SyncApprove})
	}
	if err := f.store.Update("test.approval", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "run", BotID: "bot", ConversationID: "talk", Workdir: f.dir, Status: "waiting_approval"})
		st.Approvals = append(st.Approvals, testFileApproval("run", "operation"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(f.remote)
	t.Cleanup(server.Close)
	request := func(device testDevice, method, path string, body any) (*http.Response, error) {
		req := device.request(method, path, f.environment, body)
		req.URL.Scheme, req.URL.Host, req.RequestURI = "https", server.Listener.Addr().String(), ""
		return server.Client().Do(req)
	}
	decisions := []struct {
		device   testDevice
		decision string
		command  command
	}{{device: phone, decision: "approved"}, {device: desktop, decision: "rejected"}}
	type result struct {
		decision string
		response *http.Response
		err      error
	}
	start := make(chan struct{})
	results := make(chan result, len(decisions))
	for i := range decisions {
		entry := &decisions[i]
		entry.command = envelope(t, f, "approval.decide", "approval", map[string]string{"decision": entry.decision, "digest": "operation"})
		go func() {
			<-start
			response, err := request(entry.device, "POST", "/sync/v1/commands", entry.command)
			results <- result{entry.decision, response, err}
		}()
	}
	close(start)
	winner := ""
	for range decisions {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		result.response.Body.Close()
		switch result.response.StatusCode {
		case http.StatusOK:
			if winner != "" {
				t.Fatal("opposing decisions both received successful responses")
			}
			winner = result.decision
		case http.StatusBadRequest:
		default:
			t.Fatalf("%s received HTTP %d", result.decision, result.response.StatusCode)
		}
	}
	st, _ := f.store.Snapshot()
	if winner == "" || st.Approval("approval").Status != winner || len(st.Sync.Receipts) != 1 {
		t.Fatalf("winner %q, approval %q, %d receipts", winner, st.Approval("approval").Status, len(st.Sync.Receipts))
	}
	for _, entry := range decisions {
		response, err := request(entry.device, "GET", "/sync/v1/approvals/approval", nil)
		if err != nil {
			t.Fatal(err)
		}
		var preview struct {
			Status string `json:"status"`
			Digest string `json:"digest"`
		}
		err = json.NewDecoder(response.Body).Decode(&preview)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || err != nil || preview.Status != winner || preview.Digest != "operation" {
			t.Fatalf("%s observes %+v, HTTP %d, %v", entry.decision, preview, response.StatusCode, err)
		}
	}
	t.Logf("%s won with a single receipt and was visible to both signed clients", winner)
}

func TestSignedApprovalCanBeDeferredThenDecidedByAnotherDevice(t *testing.T) {
	f := newFixture(t)
	phone, desktop, viewer := newTestDevice(), newTestDevice(), newTestDevice()
	f.addDevice(t, phone, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, desktop, []string{state.SyncView, state.SyncApprove})
	f.addDevice(t, viewer, []string{state.SyncView})
	if err := f.store.Update("test.approval", "talk", "run", func(st *state.State) error {
		st.Runs = append(st.Runs, state.Run{ID: "run", BotID: "bot", ConversationID: "talk", Workdir: f.dir, Status: "waiting_approval"})
		st.Approvals = append(st.Approvals, testFileApproval("run", "operation"))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	decide := func(device testDevice, decision string, status int) {
		t.Helper()
		cmd := envelope(t, f, "approval.decide", "approval", map[string]string{"decision": decision, "digest": "operation"})
		wantStatus(t, call(f.remote, device.request("POST", "/sync/v1/commands", f.environment, cmd)), status)
	}
	observe := func(device testDevice, status string) {
		t.Helper()
		response := call(f.remote, device.request("GET", "/sync/v1/approvals/approval", f.environment, nil))
		wantStatus(t, response, http.StatusOK)
		var preview struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(response.Body).Decode(&preview); err != nil || preview.Status != status {
			t.Fatalf("approval is %q, want %q, decode error %v", preview.Status, status, err)
		}
	}
	decide(viewer, "deferred", http.StatusForbidden)
	decide(phone, "deferred", http.StatusOK)
	observe(desktop, "deferred")
	st, _ := f.store.Snapshot()
	if st.Run("run").Status != "waiting_approval" || len(st.Sync.Receipts) != 1 {
		t.Fatalf("deferral changed the Run or receipt count: %q, %d", st.Run("run").Status, len(st.Sync.Receipts))
	}
	decide(desktop, "approved", http.StatusOK)
	decide(phone, "deferred", http.StatusBadRequest)
	observe(phone, "approved")
	st, _ = f.store.Snapshot()
	if st.Run("run").Status != "running" || len(st.Sync.Receipts) != 2 {
		t.Fatalf("final approval did not resume the Run once: %q, %d receipts", st.Run("run").Status, len(st.Sync.Receipts))
	}
}

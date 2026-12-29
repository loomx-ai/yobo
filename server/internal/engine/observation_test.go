package engine

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestQoderObservationRequiresSelectedModelBeforeSendingEvidence(t *testing.T) {
	h, info, log := fakeACPHost(t, "qoder")
	info.Version = "1.1.86"
	h.runtimes.entries["qoder"] = info
	_, err := h.Observe(t.Context(), Input{Engine: "qoder", Model: "unavailable", Prompt: "PRIVATE_TEST_EVIDENCE"})
	if !errors.Is(err, errQoderObservationUnsupported) {
		t.Fatalf("Unexpected observation error: %v", err)
	}
	frames, err := os.ReadFile(log + ".sdk")
	if err != nil || strings.Contains(string(frames), "PRIVATE_TEST_EVIDENCE") || strings.Contains(string(frames), `"type":"user"`) {
		t.Fatal("Unverified model received observation evidence", err)
	}
}

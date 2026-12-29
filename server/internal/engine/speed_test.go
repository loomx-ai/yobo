package engine

import "testing"

func TestCodexServiceTierPerExecution(t *testing.T) {
	a, _, _ := fakeCodexHost(t)
	ctx := codexTestContext(t)
	for _, tier := range []string{"priority", "", "ultrafast", ""} {
		want := tier
		if want == "" {
			want = "default"
		}
		got, err := a.Execute(ctx, Input{Engine: "codex", Prompt: "speed", ServiceTier: tier})
		if err != nil || got != want {
			t.Fatalf("speed %q: %q %v", tier, got, err)
		}
	}
}

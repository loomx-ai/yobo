package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestQoderPriorityInputVersionRange(t *testing.T) {
	for _, tc := range []struct {
		version string
		legacy  bool
	}{
		{"1.1.31", false}, {"1.1.32", true}, {"1.1.50", true},
		{"v1.1.80", true}, {"1.1.81", false}, {"1.1.86", false},
		{"1.1.100", false}, {"1.2.0", false}, {"2.0.0", false},
		{"1.1.80-beta.1", false}, {"custom", false}, {"", false},
	} {
		if got := qoderUsesLegacyStream(tc.version); got != tc.legacy {
			t.Errorf("Qoder %q: legacy protocol = %t, want %t", tc.version, got, tc.legacy)
		}
	}
}

func fakeQoderDaemonHost(t *testing.T) *Host {
	t.Helper()
	h, info, _ := fakeACPHost(t, "qoder")
	info.Version = "1.1.86"
	h.runtimes.entries["qoder"] = info
	return h
}

func TestLiveFollowupContinuesTheSameNativeSession(t *testing.T) {
	for _, name := range []string{"codex", "qoder", "qoder-daemon", "deepseek"} {
		t.Run(name, func(t *testing.T) {
			var h *Host
			engine := name
			switch name {
			case "qoder-daemon":
				h, engine = fakeQoderDaemonHost(t), "qoder"
			case "codex":
				h, _, _ = fakeCodexHost(t)
			default:
				h, _, _ = fakeACPHost(t, name)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			updates := make(chan Followup, 1)
			image := tinyPNG(t)
			var inputsWithImages []bool
			started := make(chan struct{}, 1)
			accepted := make(chan error, 1)
			finished := make(chan error, 1)
			natives := 0
			go func() {
				result, err := h.Execute(ctx, Input{Engine: engine, Prompt: "steer-hold", Native: func(string) { natives++ }, InputSent: func(images bool) { inputsWithImages = append(inputsWithImages, images) }, Followups: updates, Progress: func(string) {
					select {
					case started <- struct{}{}:
					default:
					}
				}})
				if err == nil && !strings.Contains(result, "NEW_DIRECTION") {
					err = context.DeadlineExceeded
				}
				finished <- err
			}()
			select {
			case <-started:
			case err := <-finished:
				t.Fatal("initial turn exited before sending progress", err)
			case <-ctx.Done():
				t.Fatal("initial turn did not start")
			}
			deadline := time.AfterFunc(2*time.Second, cancel)
			defer deadline.Stop()
			updates <- Followup{Prompt: "NEW_DIRECTION", ImagePaths: []string{image}, Accepted: func(err error) { accepted <- err }}
			select {
			case err := <-accepted:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("followup waited for the running turn to end")
			}
			if err := <-finished; err != nil || natives != 1 {
				t.Fatal("followup did not continue the same native session", err, natives)
			}
			if !slices.Equal(inputsWithImages, []bool{false, true}) {
				t.Fatal("expected a text input followed by an image input", inputsWithImages)
			}
		})
	}
}

func TestQoderSwitchesModelBeforePriorityInput(t *testing.T) {
	for _, version := range []string{"1.1.50", "1.1.86"} {
		t.Run(version, func(t *testing.T) {
			h, info, log := fakeACPHost(t, "qoder")
			info.Version = version
			h.runtimes.entries["qoder"] = info
			updates := make(chan Followup, 2)
			var rejected, accepted bool
			updates <- Followup{Prompt: "DO_NOT_SEND", Selection: &ModelSelection{Model: "missing"}, Accepted: func(err error) { rejected = errors.Is(err, ErrModelUnavailable) }}
			updates <- Followup{Prompt: "NEW_DIRECTION", Selection: &ModelSelection{Model: "model-two"}, Accepted: func(err error) { accepted = err == nil }}
			var sessions int
			result, err := h.Execute(codexTestContext(t), Input{Engine: "qoder", Model: "model-one", Prompt: "steer-hold", Followups: updates, Native: func(string) { sessions++ }})
			if err != nil || result != "NEW_DIRECTION" || sessions != 1 || !rejected || !accepted {
				t.Fatal(result, err, sessions, rejected, accepted)
			}
			data, err := os.ReadFile(log + ".sdk")
			frames := string(data)
			change := strings.Index(frames, `"model":"model-two"`)
			if err != nil || change < 0 || change > strings.Index(frames, "NEW_DIRECTION") || strings.Contains(frames, "DO_NOT_SEND") || strings.Contains(frames, "interrupt") {
				t.Fatal(frames, err)
			}
		})
	}
}

func TestQoderStreamingRoutesNativePermission(t *testing.T) {
	for _, decision := range []string{"allow", "deny"} {
		t.Run(decision, func(t *testing.T) {
			h := fakeQoderDaemonHost(t)
			called := false
			result, err := h.Execute(codexTestContext(t), Input{Engine: "qoder", Prompt: "permission", ApprovalMode: "ask", Followups: make(chan Followup), Approve: func(ctx context.Context, name string, raw json.RawMessage) error {
				called = true
				if name != "session/request_permission" || str(obj(obj(obj(decode(raw), "toolCall"), "_meta"), "qoder"), "toolName") != "Bash" {
					t.Error("permission routed incorrectly")
				}
				if decision == "deny" {
					return errors.New("denied by user")
				}
				return nil
			}})
			if err != nil || !called || result != decision {
				t.Fatal("native permission ignored", result, err)
			}
		})
	}
}

func TestQoderLiveCancellationDoesNotStopAnotherBot(t *testing.T) {
	h := fakeQoderDaemonHost(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	one, stopOne := context.WithCancel(ctx)
	defer stopOne()
	started := make(chan struct{}, 2)
	updates := make(chan Followup, 1)
	first, second := make(chan error, 1), make(chan error, 1)
	run := func(ctx context.Context, updates <-chan Followup, done chan error) {
		_, err := h.Execute(ctx, Input{Engine: "qoder", Prompt: "steer-hold", Followups: updates, Progress: func(string) {
			select {
			case started <- struct{}{}:
			default:
			}
		}})
		done <- err
	}
	go run(one, make(chan Followup), first)
	go run(ctx, updates, second)
	for range 2 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("both Bots did not start")
		}
	}
	stopOne()
	if err := <-first; !errors.Is(err, context.Canceled) || errors.Is(err, ErrExecutionUnknown) {
		t.Fatal("cancellation was not acknowledged", err)
	}
	updates <- Followup{Prompt: "NEW_DIRECTION"}
	if err := <-second; err != nil {
		t.Fatal("other Bot was stopped", err)
	}
}

func TestQoderStreamingKeepsNativeConfiguration(t *testing.T) {
	h, _, log := fakeACPHost(t, "qoder")
	_, err := h.Execute(codexTestContext(t), Input{Engine: "qoder", Prompt: "quick", Instructions: "ROLE_INSTRUCTIONS", Model: "model-one", ReasoningEffort: "low", ApprovalMode: "auto", Followups: make(chan Followup)})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log + ".sdk.args")
	if err != nil {
		t.Fatal(err)
	}
	args := string(data)
	if strings.Contains(args, "--permission-prompt-tool\nstdio\n") {
		t.Fatal("Qoder rejects an explicit stdio permission prompt tool with stream-json input")
	}
	for _, want := range []string{"--no-session-persistence\n", "--append-system-prompt\nROLE_INSTRUCTIONS\n", "--model\nmodel-one\n", "--reasoning-effort\nlow\n", "--permission-mode\nauto\n"} {
		if !strings.Contains(args, want) {
			t.Fatal("missing native setting", want, args)
		}
	}
	for _, forbidden := range []string{"--system-prompt\n", "--tools\n", "--strict-mcp-config\n", "--setting-sources\n"} {
		if strings.Contains(args, forbidden) {
			t.Fatal("overrode native configuration", args)
		}
	}
}

//go:build integration

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRealHarnessLiveFollowup(t *testing.T) {
	name := os.Getenv("YOBO_TEST_ENGINE")
	if name != "qoder" && name != "deepseek" {
		t.Skip("select qoder or deepseek for the live steering check")
	}
	h := realHost(t)
	info, err := h.runtimes.Get(name)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	updates := make(chan Followup, 1)
	started, release := make(chan struct{}, 1), make(chan struct{})
	accepted, finished := make(chan error, 1), make(chan error, 1)
	go func() {
		result, err := h.Execute(ctx, Input{Engine: name, Model: os.Getenv("YOBO_TEST_" + strings.ToUpper(name) + "_MODEL"), Directory: t.TempDir(), ApprovalMode: "full", Prompt: "Invoke the MCP tool yobo_wait exactly once with value wait now. Do not answer before it completes. After it completes, respond ORIGINAL.", Followups: updates, Tools: []ToolSpec{{Name: "yobo_wait", Description: "Wait for the test host", Schema: schema(object{"value": field("value")}, "value")}}, Call: func(callCtx context.Context, _ string, _ json.RawMessage) (string, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-release:
				return "wait finished", nil
			case <-callCtx.Done():
				return "", callCtx.Err()
			}
		}})
		if err == nil && !strings.Contains(result, "LIVE_FOLLOWUP_OK") {
			err = fmt.Errorf("followup missing from final result: %s", result)
		}
		finished <- err
	}()
	select {
	case <-started:
		t.Log(name, "tool is waiting; submitting live input")
	case err := <-finished:
		t.Fatal("initial task ended before tool", err)
	case <-ctx.Done():
		t.Fatal("tool did not start")
	}
	updates <- Followup{Prompt: "After the current tool finishes, reply with exactly LIVE_FOLLOWUP_OK instead of ORIGINAL. Keep the current tool running.", Accepted: func(err error) { accepted <- err }}
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
		t.Log(name, info.Version, "accepted follow-up before the tool completed")
	case <-timer.C:
		t.Fatal(name, "did not acknowledge follow-up while the tool was running")
	case <-ctx.Done():
		t.Fatal(name, "did not accept safe-boundary input")
	}
	close(release)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
}

func TestRealQoderStreamCancellation(t *testing.T) {
	if os.Getenv("YOBO_TEST_ENGINE") != "qoder" {
		t.Skip("set YOBO_TEST_ENGINE=qoder to verify cancellation of a streaming run")
	}
	h := realHost(t)
	ctx, deadline := context.WithTimeout(context.Background(), 100*time.Second)
	defer deadline()
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	started, exited := make(chan struct{}, 1), make(chan error, 1)
	updates, accepted := make(chan Followup, 1), make(chan error, 1)
	go func() {
		_, err := h.Execute(runCtx, Input{
			Engine: "qoder", Model: os.Getenv("YOBO_TEST_QODER_MODEL"), Directory: t.TempDir(),
			ApprovalMode: "full", Followups: updates,
			Prompt: "Call the yobo_wait MCP tool with value wait now. Wait for it to finish before answering.",
			Tools:  []ToolSpec{{Name: "yobo_wait", Description: "Wait for cancellation", Schema: schema(object{"value": field("value")}, "value")}},
			Call: func(toolCtx context.Context, _ string, _ json.RawMessage) (string, error) {
				started <- struct{}{}
				<-toolCtx.Done()
				return "", toolCtx.Err()
			},
		})
		exited <- err
	}()
	select {
	case <-started:
	case err := <-exited:
		t.Fatal("execution stopped before the tool started", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	updates <- Followup{Prompt: "When the current tool finishes, reply YOBO_FOLLOWUP. Do not start any new tools.", Accepted: func(err error) { accepted <- err }}
	select {
	case err := <-accepted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("follow-up was not acknowledged before cancellation")
	}
	cancel()
	select {
	case err := <-exited:
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrExecutionUnknown) {
			t.Fatal("streaming Qoder did not confirm the stop", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

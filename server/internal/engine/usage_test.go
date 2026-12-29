package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"yobo/server/internal/telemetry"
)

type testUsage map[string]telemetry.Usage

func (reports testUsage) record(key string, usage telemetry.Usage) {
	reports[key] = usage
}

func (reports testUsage) verify(test *testing.T, expectedSteps int) {
	test.Helper()
	if len(reports) != expectedSteps {
		test.Fatalf("got %d usage records, want %d", len(reports), expectedSteps)
	}
	expected := deepseekUsage(decode([]byte(`{"inputTokens":600,"cacheReadTokens":300,"cacheWriteTokens":100,"outputTokens":250,"reasoningTokens":80,"totalTokens":1250}`)))
	found := false
	for _, usage := range reports {
		if reflect.DeepEqual(usage, expected) {
			found = true
		} else if usage.Total == nil || *usage.Total != 15 || usage.Input != nil {
			test.Fatal("unexpected usage, incorrect normalization or duplicate accounting")
		}
	}
	if !found {
		test.Fatal("missing complete usage")
	}
}

func TestNativeExecutionUsage(test *testing.T) {
	for _, name := range []string{"deepseek", "deepseek-legacy", "antigravity", "qoder", "qoder-daemon", "opencode"} {
		test.Run(name, func(test *testing.T) {
			reports := testUsage{}
			input := Input{Engine: name, Prompt: "metered", Usage: reports.record, Followups: make(chan Followup)}
			var host *Host
			steps := 1
			switch name {
			case "qoder-daemon":
				input.Engine = "qoder"
				host = fakeQoderDaemonHost(test)
			case "opencode":
				input.Model, input.Prompt = "p/m1", "quick"
				host, _, _ = fakeOpencodeHost(test)
			case "deepseek", "deepseek-legacy":
				test.Setenv("YOBO_FAKE_DSH_EVENTS", map[string]string{"deepseek": "1"}[name])
				input.Engine, steps = "deepseek", 2
				host, _, _ = fakeACPHost(test, "deepseek")
			default:
				host, _, _ = fakeACPHost(test, name)
			}
			result, err := host.Execute(codexTestContext(test), input)
			if err != nil || result == "" {
				test.Fatal("execution failed", err)
			}
			reports.verify(test, steps)
		})
	}
}

func TestOpencodeCancelledUsage(test *testing.T) {
	host, _, _ := fakeOpencodeHost(test)
	ctx, cancel := context.WithCancel(codexTestContext(test))
	defer cancel()
	reports := testUsage{}
	_, err := host.Execute(ctx, Input{Engine: "opencode", Model: "p/m1", Prompt: "hold", Usage: reports.record, InputSent: func(bool) { cancel() }})
	if !errors.Is(err, context.Canceled) {
		test.Fatal("interruption not confirmed", err)
	}
	reports.verify(test, 1)
	reportOpencodeUsage(reports.record, "expected", object{"id": "other", "tokens": object{"input": 1.0}})
	reports.verify(test, 1)
}

func TestUsageMissingAndRepeated(test *testing.T) {
	reports := testUsage{}
	meter := newQoderMeter(reports.record)
	for range 2 {
		meter.receive(decode([]byte(`{"type":"assistant","message":{"id":"local","usage":{"input_tokens":10,"output_tokens":5}}}`)))
	}
	meter.receive(decode([]byte(`{"type":"assistant","parent_tool_use_id":"local","message":{"id":"child","usage":{"total_tokens":90}}}`)))
	meter.receive(decode([]byte(`{"type":"result","uuid":"result","usage":{"input_tokens":0,"output_tokens":0}}`)))
	meter.receive(decode([]byte(`{"type":"result","uuid":"result","usage":{"total_tokens":90}}`)))
	meter.flushMessages()
	if len(reports) != 1 || reports["message-1"].Total == nil || *reports["message-1"].Total != 15 || reports["message-1"].Input != nil {
		test.Fatal("masked result, child usage or duplicate frame")
	}
	clear(reports)
	meter = newQoderMeter(reports.record)
	meter.receive(decode([]byte(`{"type":"result","usage":{"total_tokens":15}}`)))
	if len(reports) != 1 || *reports["result-1"].Total != 15 {
		test.Fatal("missing singleton result")
	}
	meter.receive(decode([]byte(`{"type":"result","usage":{"total_tokens":15}}`)))
	if _, unknown := reports["unattributed"]; !unknown {
		test.Fatal("unidentified repeated result should prevent double counting")
	}
	if opencodeUsage(decode([]byte(`{"input":0,"cache":{"read":0,"write":0},"output":0,"reasoning":0}`))) != (telemetry.Usage{}) {
		test.Fatal("empty provider usage accepted")
	}
	if *qoderUsage(decode([]byte(`{"input_tokens":9,"cache_read_input_tokens":10}`))).Input >= 0 {
		test.Fatal("invalid cache accounting accepted")
	}
	clear(reports)
	deepseekPageUsage(reports.record, decode([]byte(`{"records":[{"event":{"seq":1,"type":"assistant/attempt","data":{"stream":[]}}},{"event":{"seq":2,"type":"assistant/message","data":{"usage":{"totalTokens":15}}}}]}`)))
	if len(reports) != 2 || reports["1"] != (telemetry.Usage{}) || *reports["2"].Total != 15 {
		test.Fatal("missing attempt was ignored")
	}
}

func TestACPTurnUsage(test *testing.T) {
	var meter acpMeter
	reports := testUsage{}
	meter.update(decode([]byte(`{"sessionUpdate":"usage_update","used":12000,"size":20000}`)))
	meter.finishTurn(object{})
	meter.flush(reports.record)
	if len(reports) != 1 || reports["0"] != (telemetry.Usage{}) {
		test.Fatal("context size treated as spend")
	}
	meter = acpMeter{}
	clear(reports)
	for range 2 {
		meter.update(decode([]byte(`{"sessionUpdate":"token_usage","usage":{"totalTokens":10}}`)))
	}
	meter.finishTurn(decode([]byte(`{"usage":{"totalTokens":20}}`)))
	meter.flush(reports.record)
	if len(reports) != 2 || *reports["0"].Total+*reports["1"].Total != 20 {
		test.Fatal("token deltas counted together with the prompt result")
	}
	clear(reports)
	for range 2 {
		meter.update(decode([]byte(`{"sessionUpdate":"usage_update","cumulativeUsage":{"totalTokens":40}}`)))
	}
	meter.finishTurn(object{})
	meter.flush(reports.record)
	if len(reports) != 1 || *reports["session"].Total != 40 {
		test.Fatal("duplicated session total")
	}
	meter.hasCumulative = false
	meter.finishTurn(decode([]byte(`{"usage":{"totalTokens":10}}`)))
	clear(reports)
	meter.flush(reports.record)
	if len(reports) != 2 || *reports["0"].Total+*reports["1"].Total != 50 {
		test.Fatal("previous session snapshot lost")
	}
	meter.update(decode([]byte(`{"sessionUpdate":"usage_update","cumulativeUsage":{"totalTokens":30}}`)))
	clear(reports)
	meter.flush(reports.record)
	if *reports["session"].Total != -1 {
		test.Fatal("decreasing cumulative total accepted")
	}
}

func TestScopedCodexUsage(test *testing.T) {
	total := codexUsage(decode([]byte(`{"inputTokens":1000,"cachedInputTokens":300,"cacheWriteInputTokens":100,"outputTokens":250,"reasoningOutputTokens":80,"totalTokens":1250}`)))
	if *total.Input != 600 || *total.Total != 1250 || *total.Write != 100 || *total.Output != 250 {
		test.Fatal("cache or reasoning double counted")
	}
	if codexDelta(total, telemetry.Usage{}, false).Total != nil {
		test.Fatal("unscoped history")
	}
	previous := codexUsage(decode([]byte(`{"totalTokens":1050}`)))
	if *codexDelta(total, previous, false).Total != 200 || *codexDelta(previous, total, false).Total != -1 {
		test.Fatal("unsafe cumulative delta")
	}
}

package engine

import (
	"strconv"

	"yobo/server/internal/telemetry"
)

type usageSink = func(string, telemetry.Usage)

func usageNumber(frame object, key string) *int64 {
	raw, ok := frame[key]
	if !ok || raw == nil {
		return nil
	}
	value, ok := raw.(float64)
	if !ok || value < 0 || value > 1e12 || float64(int64(value)) != value {
		value = -1
	}
	result := int64(value)
	return &result
}

func inclusiveUsage(input *int64, usage telemetry.Usage) telemetry.Usage {
	if input == nil {
		return usage
	}
	remaining := *input
	for _, cached := range []*int64{usage.Read, usage.Write} {
		if cached != nil {
			remaining -= *cached
		}
	}
	if *input < 0 || remaining < 0 || usage.Total != nil && (*usage.Total < *input || usage.Output != nil && *usage.Total != *input+*usage.Output) {
		invalid := int64(-1)
		usage.Input = &invalid
		return usage
	}
	if usage.Read != nil && usage.Write != nil {
		usage.Input = &remaining
	}
	if usage.Total == nil && usage.Output != nil {
		total := *input + *usage.Output
		usage.Total = &total
	}
	return usage
}

func deepseekUsage(frame object) telemetry.Usage {
	return telemetry.Usage{
		Input: usageNumber(frame, "inputTokens"), Read: usageNumber(frame, "cacheReadTokens"),
		Write: usageNumber(frame, "cacheWriteTokens"), Output: usageNumber(frame, "outputTokens"),
		Reasoning: usageNumber(frame, "reasoningTokens"), Total: usageNumber(frame, "totalTokens"),
	}
}

func deepseekPageUsage(report usageSink, page object) {
	if report == nil {
		return
	}
	for _, value := range array(page, "records") {
		record, _ := value.(object)
		deepseekEventUsage(report, obj(record, "event"))
	}
}

func deepseekEventUsage(report usageSink, event object) {
	if report == nil || str(event, "type") != "assistant/message" && str(event, "type") != "assistant/attempt" {
		return
	}
	seq := usageNumber(event, "seq")
	if seq == nil || *seq < 0 {
		report("unattributed", telemetry.Usage{})
		return
	}
	data := obj(event, "data")
	frame := obj(data, "usage")
	if frame == nil {
		stream := array(data, "stream")
		for index := len(stream) - 1; index >= 0; index-- {
			record, _ := stream[index].(object)
			if chunk := obj(record, "chunk"); str(chunk, "type") == "usage" {
				frame = obj(chunk, "usage")
				break
			}
		}
	}
	report(strconv.FormatInt(*seq, 10), deepseekUsage(frame))
}

func qoderUsage(frame object) telemetry.Usage {
	input := usageNumber(frame, "input_tokens")
	usage := inclusiveUsage(input, telemetry.Usage{
		Read: usageNumber(frame, "cache_read_input_tokens"), Write: usageNumber(frame, "cache_creation_input_tokens"),
		Output: usageNumber(frame, "output_tokens"), Reasoning: usageNumber(frame, "reasoning_tokens"),
		Total: usageNumber(frame, "total_tokens"),
	})
	if input != nil && *input == 0 && usage.Total != nil && *usage.Total == 0 && usage.Output != nil && *usage.Output == 0 &&
		(usage.Read == nil || *usage.Read == 0) && (usage.Write == nil || *usage.Write == 0) && (usage.Reasoning == nil || *usage.Reasoning == 0) {
		return telemetry.Usage{}
	}
	return usage
}

type qoderMeter struct {
	report   usageSink
	results  map[string]bool
	messages map[string]telemetry.Usage
	steps    int
}

func newQoderMeter(report usageSink) qoderMeter {
	return qoderMeter{report: report, results: map[string]bool{}, messages: map[string]telemetry.Usage{}}
}

func (meter *qoderMeter) receive(frame object) {
	if meter.report == nil || str(frame, "parent_tool_use_id") != "" {
		return
	}
	switch str(frame, "type") {
	case "assistant":
		message := obj(frame, "message")
		id := str(message, "id")
		if id == "" || len(id) > 256 || len(meter.messages) >= 1024 {
			meter.messages[""] = telemetry.Usage{}
			return
		}
		meter.messages[id] = qoderUsage(obj(message, "usage"))
	case "result":
		id := str(frame, "uuid")
		if id != "" && meter.results[id] {
			return
		}
		if len(id) > 256 || len(meter.results) >= 1024 || meter.results[""] || id == "" && len(meter.results) != 0 {
			meter.report("unattributed", telemetry.Usage{})
			clear(meter.messages)
			return
		}
		meter.results[id] = true
		usage := qoderUsage(obj(frame, "usage"))
		if usage == (telemetry.Usage{}) && len(meter.messages) > 0 {
			meter.flushMessages()
		} else {
			meter.report("result-"+strconv.Itoa(len(meter.results)), usage)
		}
		clear(meter.messages)
	}
}

func (meter *qoderMeter) flushMessages() {
	for _, usage := range meter.messages {
		meter.steps++
		meter.report("message-"+strconv.Itoa(meter.steps), usage)
	}
	clear(meter.messages)
}

func acpUsage(frame object) telemetry.Usage {
	return inclusiveUsage(usageNumber(frame, "inputTokens"), telemetry.Usage{
		Read: usageNumber(frame, "cachedReadTokens"), Write: usageNumber(frame, "cachedWriteTokens"),
		Output: usageNumber(frame, "outputTokens"), Reasoning: usageNumber(frame, "thoughtTokens"),
		Total: usageNumber(frame, "totalTokens"),
	})
}

type acpMeter struct {
	calls                  []telemetry.Usage
	turnStart              int
	cumulative             telemetry.Usage
	hasCumulative, invalid bool
}

func (meter *acpMeter) append(usage telemetry.Usage) {
	if len(meter.calls) >= 1024 {
		meter.invalid = true
		return
	}
	meter.calls = append(meter.calls, usage)
}

func (meter *acpMeter) update(frame object) {
	if meter == nil {
		return
	}
	switch str(frame, "sessionUpdate") {
	case "token_usage":
		meter.append(acpUsage(obj(frame, "usage")))
	case "usage_update":
		if raw, present := frame["cumulativeUsage"]; present {
			current := acpUsage(obj(frame, "cumulativeUsage"))
			previous := meter.cumulative
			for _, pair := range [][2]*int64{{previous.Input, current.Input}, {previous.Output, current.Output}, {previous.Total, current.Total}, {previous.Read, current.Read}, {previous.Write, current.Write}, {previous.Reasoning, current.Reasoning}} {
				if pair[0] != nil && pair[1] != nil && *pair[1] < *pair[0] {
					meter.invalid = true
				}
			}
			meter.cumulative, meter.hasCumulative = current, raw != nil && current.Total != nil
		}
	}
}

func (meter *acpMeter) finishTurn(response object) {
	if meter == nil {
		return
	}
	if meter.hasCumulative {
		meter.calls = []telemetry.Usage{meter.cumulative}
	} else if len(meter.calls) == meter.turnStart {
		meter.append(acpUsage(obj(response, "usage")))
	}
	meter.turnStart = len(meter.calls)
}

func (meter *acpMeter) flush(report usageSink) {
	if meter == nil || report == nil {
		return
	}
	if meter.invalid {
		invalid := int64(-1)
		report("session", telemetry.Usage{Total: &invalid})
		return
	}
	if meter.hasCumulative {
		report("session", meter.cumulative)
		return
	}
	for index, usage := range meter.calls {
		report(strconv.Itoa(index), usage)
	}
}

func reportOpencodeUsage(report usageSink, sid string, session object) {
	if report == nil || sid == "" || str(session, "id") != sid {
		return
	}
	if usage := opencodeUsage(obj(session, "tokens")); usage != (telemetry.Usage{}) {
		report("session", usage)
	}
}

func opencodeUsage(tokens object) telemetry.Usage {
	cache := obj(tokens, "cache")
	usage := telemetry.Usage{
		Input: usageNumber(tokens, "input"), Read: usageNumber(cache, "read"), Write: usageNumber(cache, "write"),
		Reasoning: usageNumber(tokens, "reasoning"),
	}
	if visible := usageNumber(tokens, "output"); visible != nil {
		if *visible < 0 {
			usage.Output = visible
		} else if usage.Reasoning != nil {
			output := *visible + *usage.Reasoning
			usage.Output = &output
		}
	}
	if usage.Input != nil && usage.Read != nil && usage.Write != nil && usage.Output != nil {
		total := *usage.Input + *usage.Read + *usage.Write + *usage.Output
		if total == 0 && *usage.Input == 0 && *usage.Output == 0 && *usage.Read == 0 && *usage.Write == 0 {
			return telemetry.Usage{}
		}
		usage.Total = &total
	}
	return usage
}

func codexUsage(frame object) telemetry.Usage {
	usage := telemetry.Usage{Read: usageNumber(frame, "cachedInputTokens"), Write: usageNumber(frame, "cacheWriteInputTokens"), Output: usageNumber(frame, "outputTokens"), Reasoning: usageNumber(frame, "reasoningOutputTokens"), Total: usageNumber(frame, "totalTokens")}
	if input := usageNumber(frame, "inputTokens"); input != nil && usage.Read != nil {
		uncached := *input - *usage.Read
		if usage.Write != nil {
			if usage.Total == nil || usage.Output == nil {
				return usage
			}
			if *usage.Total == *input+*usage.Output {
				uncached -= *usage.Write
			} else if *usage.Total != *input+*usage.Output+*usage.Write {
				uncached = -1
			}
		}
		usage.Input = &uncached
	}
	return usage
}

func codexDelta(total, base telemetry.Usage, newThread bool) telemetry.Usage {
	if newThread {
		return total
	}
	diff := func(current, previous *int64) *int64 {
		if current == nil || previous == nil {
			return nil
		}
		change := *current - *previous
		if *previous < 0 || *current < 0 || change < 0 {
			change = -1
		}
		return &change
	}
	return telemetry.Usage{Input: diff(total.Input, base.Input), Read: diff(total.Read, base.Read), Write: diff(total.Write, base.Write), Output: diff(total.Output, base.Output), Reasoning: diff(total.Reasoning, base.Reasoning), Total: diff(total.Total, base.Total)}
}

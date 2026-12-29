package telemetry

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"
)

type Usage struct {
	Input, Read, Write, Output, Reasoning, Total *int64
}
type Attempt struct {
	called                                  int
	firstVisible                            int64
	mu                                      sync.Mutex
	active                                  *lease
	started                                 time.Time
	sent, streamed, image, sampled, invalid bool
	selection                               fields
	turns                                   map[string]Usage
	run, dim                                string
}

func model(name string) (string, string) {
	switch name {
	case "gpt-5", "gpt-5.1", "gpt-5.2", "gpt-5.4", "gpt-5.5":
		return "openai", "gpt"
	case "gpt-5-codex", "gpt-5.1-codex", "gpt-5.2-codex", "gpt-5.3-codex":
		return "openai", "codex"
	case "claude-sonnet-4-5", "claude-opus-4-6", "claude-sonnet-4-6":
		return "anthropic", "claude"
	case "gemini-2.5-pro", "gemini-2.5-flash":
		return "google", "gemini"
	case "deepseek-chat", "deepseek-reasoner", "deepseek-v4-pro", "deepseek-v4-flash", "deepseek-pro", "deepseek-flash", "deepseek-v4.1-flash":
		return "deepseek", "deepseek"
	case "qwen-plus", "qwen-max":
		return "alibaba", "qwen"
	case "", "default":
		return "unknown", "unknown"
	}
	return "other", "other"
}
func enum(key, value string) string {
	if in(choices[key], value) {
		return value
	}
	return "unknown"
}
func ModelFamily(selection string) string {
	_, family := model(selection)
	return family
}
func Begin(run, engine, role, selection, effort, tier, approval string, tools int) *Attempt {
	active := current.Load()
	if !active.live() || !in(choices["role"], role) {
		return nil
	}
	provider, family := model(selection)
	engine = Engine(engine)
	attempt := &Attempt{run: run, started: time.Now(), active: active, dim: engine + " " + role, turns: map[string]Usage{}, selection: fields{"sample_pct": 1, "engine": engine, "role": role, "provider": provider, "model_family": family, "effort": enum("effort", effort), "tier": enum("tier", tier), "approval_mode": enum("approval_mode", approval), "enabled_tools_bucket": bucket("attachments_hist", int64(tools))}}
	active.record(func(book *ledger) {
		if run != "" {
			if book.attempts == nil {
				book.attempts = map[string]*Attempt{}
			}
			book.attempts[run] = attempt
		}
		book.add("generation", attempt.dim, "started", 1)
		use := "explicit_used"
		if selection == "" {
			use = "default_used"
		}
		book.add("model", engine+" "+family, use, 1)
		if tier == "fast" {
			book.add("model", engine+" "+family, "fast_used", 1)
		}
		if root := book.links[run]; root != nil {
			root.attempts++
			if root.origin == "desktop" {
				book.flag("run_started")
			}
		}
		attempt.sampled = role != "observer" && book.sample("generation", 1, 30)
	})
	return attempt
}
func (attempt *Attempt) Sent(image bool) {
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	attempt.image = attempt.image || image
	if attempt.sent {
		return
	}
	attempt.sent = true
	attempt.active.record(func(book *ledger) {
		book.add("generation", attempt.dim, "input_sent", 1)
		if root := book.links[attempt.run]; root != nil {
			book.first("engine_accepted", root.origin)
		}
	})
}
func (attempt *Attempt) Visible() {
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	if attempt.streamed {
		return
	}
	attempt.streamed = true
	elapsed := time.Since(attempt.started).Milliseconds()
	attempt.firstVisible = elapsed
	attempt.active.record(func(book *ledger) {
		book.add("generation", attempt.dim, "streamed", 1)
		book.add("generation", attempt.dim, "first_visible_hist", elapsed)
		if root := book.links[attempt.run]; root != nil && !root.visible && attempt.selection["role"] == "router" {
			root.visible = true
			wait := book.now.Sub(root.at).Milliseconds()
			book.add("request", root.origin, "first_visible_hist", wait)
			if root.sample != nil && wait >= 0 && wait <= 604800000 {
				root.sample["first_visible_ms"] = wait
			}
		}
	})
}
func (attempt *Attempt) Usage(turn string, usage Usage) {
	if attempt == nil || turn == "" {
		return
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	previous, exists := attempt.turns[turn]
	if !exists && len(attempt.turns) >= 1024 {
		attempt.invalid = true
		return
	}
	if exists {
		for _, pair := range [][2]*int64{{previous.Input, usage.Input}, {previous.Read, usage.Read}, {previous.Write, usage.Write}, {previous.Output, usage.Output}, {previous.Reasoning, usage.Reasoning}, {previous.Total, usage.Total}} {
			if pair[0] != nil && pair[1] != nil && *pair[1] < *pair[0] {
				attempt.invalid = true
				return
			}
		}
	}
	attempt.turns[turn] = usage
}
func usageTotals(turns map[string]Usage) (fields, string) {
	sums := fields{}
	for _, usage := range turns {
		values := []*int64{usage.Input, usage.Read, usage.Write, usage.Output, usage.Reasoning, usage.Total}
		if usage.Output != nil && usage.Reasoning != nil && *usage.Output < *usage.Reasoning {
			return nil, "invalid"
		}
		var known int64
		knownParts := 0
		for _, part := range values[:4] {
			if part != nil {
				known += *part
				knownParts++
			}
		}
		if usage.Output == nil && usage.Reasoning != nil {
			known += *usage.Reasoning
		}
		if usage.Total != nil && (known > *usage.Total || knownParts == 4 && known != *usage.Total) {
			return nil, "invalid"
		}
		if usage.Total == nil && knownParts == 4 {
			values[5] = &known
		}
		for index, value := range values {
			key := tokenParts[index] + "_tokens"
			if value == nil {
				sums[key] = nil
				continue
			}
			if *value < 0 || *value > 1e12 {
				return nil, "invalid"
			}
			if old, ok := sums[key]; ok && old == nil {
				continue
			}
			sum := max(0, number(sums[key])) + *value
			if sum > 1e12 {
				return nil, "invalid"
			}
			sums[key] = sum
		}
	}
	for key, value := range sums {
		if value == nil {
			delete(sums, key)
		}
	}
	switch len(sums) {
	case 0:
		return nil, "unavailable"
	case 6:
		return sums, "complete"
	}
	return sums, "partial"
}
func (attempt *Attempt) End(err error, interrupted bool) {
	if attempt == nil {
		return
	}
	attempt.mu.Lock()
	defer attempt.mu.Unlock()
	elapsed := time.Since(attempt.started).Milliseconds()
	tokens, state := usageTotals(attempt.turns)
	if attempt.invalid {
		tokens = nil
		state = "invalid"
	}
	props := maps.Clone(attempt.selection)
	props["streamed"] = attempt.streamed
	props["has_image"] = attempt.image
	if attempt.streamed {
		props["first_visible_ms"] = attempt.firstVisible
	}
	result, failure := "completed", "unknown"
	if interrupted {
		result = "interrupted"
	} else if errors.Is(err, context.Canceled) {
		result = "cancelled"
	} else if err != nil {
		result = "failed"
		if errors.Is(err, context.DeadlineExceeded) {
			failure = "timeout"
		}
	}
	attempt.active.record(func(book *ledger) {
		if book.attempts[attempt.run] == attempt {
			delete(book.attempts, attempt.run)
			props["called_tools_bucket"] = bucket("tool_calls_hist", int64(attempt.called))
			book.add("generation", attempt.dim, "tool_calls_hist", int64(attempt.called))
			if attempt.called > 0 {
				book.add("generation", attempt.dim, "with_tools", 1)
			}
		}
		if root := book.links[attempt.run]; root != nil {
			retries := root.retries[attempt.run]
			props["retry_bucket"] = bucket("attachments_hist", int64(retries))
			if retries > 0 {
				book.add("generation", attempt.dim, "with_retry", 1)
			}
		}
		book.add("generation", attempt.dim, result, 1)
		book.add("generation", attempt.dim, "execution_hist", elapsed)
		dim := strings.Join([]string{props["engine"].(string), props["provider"].(string), props["model_family"].(string)}, " ")
		book.add("usage", dim, "attempts", 1)
		book.add("usage", dim, state, 1)
		key := book.day() + "/usage/" + dim
		row := maps.Clone(book.Rows[key].Props)
		if row != nil && len(tokens) > 0 {
			for name, value := range tokens {
				known := strings.TrimSuffix(name, "_tokens") + "_known"
				row[known] = min(1000000, number(row[known])+1)
				sum := max(0, number(row[name])) + number(value)
				if sum > 1e12 {
					row["saturated"] = true
				}
				row[name] = min(1000000000000, sum)
			}
			book.put(key, "usage_day", row, false)
		}
		if result == "failed" {
			book.add("error", "generate "+failure, "occurrences", 1)
			if root := book.links[attempt.run]; root != nil && book.distinct("failure-"+failure, root.at.String()) {
				book.add("error", "generate "+failure, "affected_requests", 1)
			}
			marker := "day/" + book.day() + "/generate/" + failure
			if book.Marks[marker] == 0 && book.sample("fault", 100, 5) {
				book.Marks[marker] = 1
				fault := fields{"stage": "generate", "failure": failure, "engine": props["engine"], "role": props["role"], "sample_rule": "first_per_day", "elapsed_bucket": bucket("execution_hist", elapsed)}
				if root := book.links[attempt.run]; root != nil {
					fault["origin"] = root.origin
				}
				book.put("", "fault_sample", fault, true)
			}
		}
		if attempt.sampled {
			root := book.links[attempt.run]
			if root == nil {
				return
			}
			props["origin"] = root.origin
			props["result"] = result
			props["usage_state"] = state
			props["execution_ms"] = elapsed
			if result == "failed" {
				props["failure"] = failure
				props["stage"] = "generate"
			}
			maps.Copy(props, tokens)
			book.put("", "generation_sample", props, true)
		}
	})
}
func Probe(engine, status string, authenticated bool) {
	current.Load().record(func(book *ledger) {
		switch status {
		case "ready":
			if authenticated {
				book.activate("ready", "")
				book.first("agent_ready", "desktop")
			} else {
				status = "auth_required"
			}
		case "authentication_required":
			status = "auth_required"
		case "failed":
			status = "probe_failed"
		}
		book.add("runtime", Engine(engine), status, 1)
	})
}

func Scan(statuses []string) {
	current.Load().record(func(book *ledger) {
		for _, status := range statuses {
			if status == "detecting" || status == "installing" {
				return
			}
		}
		for _, target := range []string{"ready", "authentication_required", "unsupported", "failed", "missing"} {
			for _, status := range statuses {
				if target != status {
					continue
				}
				if status == "authentication_required" {
					status = "auth_required"
				}
				if status == "ready" {
					book.activate("ready", "")
					book.first("agent_ready", "desktop")
				}
				book.activate("first_probe", status)
				book.add("setup", "", "probe_completed", 1)
				return
			}
		}
	})
}

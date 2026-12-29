package telemetry

import (
	"encoding/json"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

type fields map[string]any
type event struct {
	Name      string `json:"event"`
	UUID      string `json:"uuid"`
	ID        string `json:"distinct_id"`
	Timestamp string `json:"timestamp"`
	Options   struct {
		Profile bool `json:"process_person_profile"`
	} `json:"options"`
	Props fields `json:"properties"`
}

const stamp = "2006-01-02T15:04:05.000Z"
const platform = runtime.GOOS
const arch = runtime.GOARCH

var release = regexp.MustCompile(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}$`)
var choices = map[string]string{
	"engine":       "codex deepseek qoder antigravity opencode other",
	"origin":       "desktop paired dingtalk manual schedule event proactive system",
	"role":         "router worker observer",
	"provider":     "openai anthropic google deepseek alibaba other unknown",
	"model_family": "gpt codex claude gemini deepseek qwen other unknown",
	"tool_class":   "file_read file_write command search web history delegate question report publish connector routine reminder image other",
	"action_class": "read write execute network send delete authorize other",
	"surface":      "chat assistant bots routines files connectors channels devices settings account",
	"feature":      "new_chat model_picker bot_editor delegation attach preview approval connector_link routine_editor reminder device_pair channel_setup search history",
	"host":         "child background", "kind": "assistant question approval result device other",
	"trigger": "manual schedule event", "source": "chat delegation manual schedule event",
	"category":  "mail calendar chat docs storage development productivity other",
	"file_kind": "image document audio video archive other", "transport": "lan account other", "direction": "send receive", "channel": "dingtalk", "source_kind": "channel webhook app other",
	"stage":   "startup detect auth admit queue launch generate tool approval connector settle deliver sync load update unknown",
	"failure": "auth permission quota rate_limit network timeout unavailable unsupported invalid_input protocol conflict storage process_exit other unknown",
	"cohort":  "fresh existing", "enable_source": "default_new default_upgrade explicit restored", "first_probe": "pending ready auth_required unsupported failed missing", "first_result": "none reply work", "wait_bucket": "none lt_10s 10s_30s 30s_2m 2m_10m ge_10m unknown",
	"milestone":  "agent_ready request_accepted engine_accepted first_reply first_work_result bot_created second_bot_used delegated multi_bot_result attachment_sent artifact_delivered artifact_opened connector_linked connector_succeeded approval_resolved routine_enabled routine_succeeded event_succeeded reminder_acted account_linked device_paired paired_input channel_delivered",
	"age_bucket": "lt_1m 1m_10m 10m_1h 1h_24h d1_7 d7_30 ge_30d", "launch_kind": "new upgrade reopen", "locale": "zh en other",
	"effort": "default minimal low medium high xhigh other unknown", "tier": "default fast other unknown", "approval_mode": "ask auto full unsupported unknown",
	"usage_state": "complete partial unavailable invalid", "route": "direct delegated mixed unresolved", "input_kind": "new continued", "bot_kind": "assistant custom", "sample_rule": "first_per_day",
}
var dimensions = map[string]string{
	"surface": "surface", "feature": "feature", "runtime": "engine", "message": "origin", "request": "origin", "work": "source", "file": "file_kind", "generation": "engine role", "usage": "engine provider model_family", "model": "engine model_family", "tool": "tool_class", "approval": "action_class", "error": "stage failure", "connector": "category", "connector_action": "action_class", "routine": "trigger", "event_source": "source_kind", "notification": "kind", "pairing": "transport", "migration": "direction", "channel": "channel", "host": "host",
}
var counters = map[string]string{
	"activity":         "requests followups direct_replies posted_results",
	"session":          "sessions_started sessions_active foreground_minutes active_minutes interactions session_duration_hist actions_per_session_hist",
	"setup":            "agent_selected probe_completed install_started install_completed auth_started auth_completed",
	"surface":          "views visible_seconds visible_hist",
	"feature":          "invoked",
	"settings":         "language_changed appearance_changed agent_changed model_changed approval_changed assistant_changed background_changed effort_changed tier_changed",
	"account":          "sign_in_started sign_in_ok sign_in_failed sign_in_cancelled sign_out_started sign_out_ok sign_out_failed",
	"update":           "checks available downloaded failed",
	"runtime":          "selected ready missing unsupported auth_required probe_failed install_started install_ok install_failed login_started login_ok login_failed model_list_started model_list_ok model_list_failed model_list_cancelled",
	"bot":              "created identity_changed instructions_changed engine_changed model_changed approval_changed distinct_used assistant_requests custom_requests",
	"conversation":     "created first_input continued switched history_loaded history_failed distinct_active",
	"message":          "accepted edited followup question_answer retried with_files with_image with_app_ref multi_target text_length_hist attachments_hist",
	"request":          "direct dispatched first_result all_results partial none_failed cancelled still_waiting recovered_after_retry first_visible_hist first_result_hist all_results_hist",
	"delegation":       "roots targets children_created all_posted some_posted none_posted fanout_hist",
	"work":             "created started wait_input wait_approval wait_connection recovered cancelled interrupted",
	"file":             "attached sent published delivered previewed preview_failed opened open_failed size_hist",
	"generation":       "started input_sent completed failed cancelled interrupted streamed with_tools with_retry first_visible_hist execution_hist tool_calls_hist",
	"usage":            "attempts complete partial unavailable invalid input_uncached_known cache_read_known cache_write_known output_known reasoning_known total_known",
	"model":            "selected default_used explicit_used fast_used effort_changed tier_changed",
	"tool":             "started completed failed cancelled denied unknown execution_hist",
	"approval":         "requested approved rejected deferred expired decision_hist",
	"error":            "occurrences affected_requests",
	"connector":        "viewed link_started linked expired",
	"connector_action": "requested blocked waiting_approval dispatched confirmed failed unknown",
	"routine":          "created edited enabled disabled deleted dispatched skipped missed duplicate cancelled completed failed quiet posted",
	"event_source":     "received matched filtered deduplicated queued",
	"assistant":        "enabled disabled observation_started observation_succeeded observation_failed candidates scheduled published done ignored snoozed",
	"notification":     "requested shown failed clicked",
	"pairing":          "started confirmed permission_changed",
	"sync":             "resumes cursor_resets replay_resets authority_resets write_timeouts buffer_overflows command_replays command_conflicts inputs_accepted cursor_lag_hist buffer_size_hist",
	"migration":        "started cancelled verified applied failed",
	"channel":          "configured received accepted sent failed unknown",
	"performance":      "launches workspace_loads conversation_loads slow_loads conversation_hist",
	"host":             "started reused reconnected switched",
}
var outcomes = map[string]string{"run": "completed failed cancelled interrupted missed", "settlement": "completed failed cancelled interrupted missed", "delivery": "posted_result posted_other quiet failed unknown", "occurrence": "dispatched skipped missed duplicate cancelled"}
var singles = map[string]string{
	"activation":        "cohort enable_source first_probe ready submitted first_result wait_bucket before_result revision",
	"milestone":         "milestone origin age_bucket engine",
	"launch":            "launch_kind host result os_major locale service_ms workspace_ms interactive_ms stage failure",
	"request_sample":    "sample_pct origin engine bot_kind input_kind length_bucket attachments_bucket has_image has_app_ref route targets_bucket work_count_bucket run_count_bucket attempts_bucket tools_bucket approvals_bucket followups_bucket posted_bucket waited_input waited_connection retried result first_visible_ms first_result_ms all_results_ms elapsed_ms failure",
	"generation_sample": "sample_pct origin engine role provider model_family effort tier approval_mode streamed has_image enabled_tools_bucket called_tools_bucket retry_bucket queue_ms first_visible_ms execution_ms result stage failure usage_state",
	"fault_sample":      "stage failure engine role origin retryable recovered elapsed_bucket sample_rule",
}
var tokenParts = strings.Fields("input_uncached cache_read cache_write output reasoning total")
var required = map[string]string{
	"activation":        singles["activation"],
	"milestone":         "milestone origin age_bucket",
	"launch":            "launch_kind host locale result",
	"request_sample":    "sample_pct origin engine bot_kind input_kind length_bucket attachments_bucket has_image has_app_ref route targets_bucket work_count_bucket run_count_bucket attempts_bucket tools_bucket approvals_bucket followups_bucket posted_bucket waited_input waited_connection retried result elapsed_ms",
	"generation_sample": "sample_pct origin engine role provider model_family effort tier approval_mode streamed has_image enabled_tools_bucket called_tools_bucket retry_bucket execution_ms result usage_state",
	"fault_sample":      "stage failure sample_rule elapsed_bucket",
}

func in(list string, value any) bool {
	word, ok := value.(string)
	return ok && slices.Contains(strings.Fields(list), word)
}
func number(value any) int64 {
	switch val := value.(type) {
	case int:
		return int64(val)
	case int64:
		return val
	case float64:
		if float64(int64(val)) == val {
			return int64(val)
		}
	}
	return -1
}
func bounds(key string) []int64 {
	switch key {
	case "text_length_hist":
		return []int64{1, 21, 101, 501, 2001, 8001, 32001}
	case "size_hist", "bytes_hist", "buffer_size_hist":
		return []int64{1024, 65536, 1048576, 10485760, 104857600}
	case "attachments_hist", "fanout_hist", "depth_hist", "tool_calls_hist", "actions_per_session_hist", "inputs_per_chat_hist", "cursor_lag_hist", "files_hist":
		return []int64{1, 2, 4, 8, 16, 32}
	case "session_duration_hist", "visible_hist", "decision_hist", "input_wait_hist", "connection_wait_hist", "elapsed_hist", "click_hist", "action_hist":
		return []int64{10000, 30000, 120000, 600000, 1800000, 7200000, 86400000}
	case "effort_hist":
		return []int64{1, 2, 3, 4, 5, 6, 7}
	}
	return []int64{100, 300, 1000, 3000, 10000, 30000, 120000, 600000}
}
func bucket(key string, value int64) int {
	for index, bound := range bounds(key) {
		if value < bound {
			return index
		}
	}
	return len(bounds(key))
}
func validID(raw string, version uuid.Version) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id.Version() == version && id.Variant() == uuid.RFC4122 && id.String() == raw
}
func valid(ev event) bool {
	props := ev.Props
	version, _ := props["app_version"].(string)
	day, _ := props["stat_day"].(string)
	if !validID(ev.UUID, 7) || !validID(ev.ID, 4) || ev.Options.Profile || !release.MatchString(version) || props["platform"] != runtime.GOOS || props["arch"] != runtime.GOARCH || number(props["schema_version"]) != 1 {
		return false
	}
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return false
	}
	if _, err := time.Parse(stamp, ev.Timestamp); err != nil {
		return false
	}
	name := strings.TrimPrefix(ev.Name, "yobo_")
	if ev.Name != "yobo_"+name {
		return false
	}
	allowed, single := singles[name]
	for _, key := range strings.Fields(required[name]) {
		if props[key] == nil {
			return false
		}
	}
	if name == "generation_sample" {
		known := 0
		for _, part := range tokenParts {
			if props[part+"_tokens"] != nil {
				known++
			}
		}
		if (props["usage_state"] == "complete") != (known == len(tokenParts)) ||
			(props["usage_state"] == "partial") != (known > 0 && known < len(tokenParts)) {
			return false
		}
	}
	if name == "request_sample" && (props["result"] == "all") != (props["all_results_ms"] != nil) {
		return false
	}
	if !single {
		if !strings.HasSuffix(name, "_day") {
			return false
		}
		name = strings.TrimSuffix(name, "_day")
		counts := counters[name]
		if name == "outcome" {
			metric, _ := props["metric"].(string)
			dim, _ := props["dimension"].(string)
			counts = outcomes[metric]
			if metric == "run" {
				engine, role, _ := strings.Cut(dim, "_")
				if !in(choices["engine"], engine) || !in("router worker", role) {
					return false
				}
			} else if !in(choices["source"], dim) || metric == "occurrence" && !in(choices["trigger"], dim) {
				return false
			}
		} else {
			for _, key := range strings.Fields(dimensions[name]) {
				if !in(choices[key], props[key]) {
					return false
				}
			}
		}
		if counts == "" || number(props["revision"]) < 1 {
			return false
		}
		for _, key := range strings.Fields(counts) {
			if props[key] == nil {
				return false
			}
		}
		allowed = counts + " " + dimensions[name] + " revision saturated invalid_timing"
		if name == "activity" {
			allowed += " opened"
		}
		if name == "outcome" {
			allowed += " metric dimension"
		}
	}
	if name == "activation" && (number(props["revision"]) < 1 || props["first_result"] != "none" && props["submitted"] != true) {
		return false
	}
	for key, value := range props {
		if in("platform arch app_version schema_version stat_day", key) {
			continue
		}
		if (name == "usage" || name == "generation_sample") && strings.HasSuffix(key, "_tokens") && slices.Contains(tokenParts, strings.TrimSuffix(key, "_tokens")) {
			if number(value) < 0 || number(value) > 1e12 {
				return false
			}
			continue
		}
		if !in(allowed, key) {
			return false
		}
		if !single && in(dimensions[name], key) || name == "outcome" && in("metric dimension", key) {
			continue
		}
		if single && choices[key] != "" {
			if !in(choices[key], value) {
				return false
			}
			continue
		}
		if single && key == "result" {
			if !in(map[string]string{"launch": "ready failed", "request_sample": "all partial failed cancelled open_at_24h", "generation_sample": "completed failed cancelled interrupted"}[name], value) {
				return false
			}
			continue
		}
		if key == "before_result" {
			list, ok := value.([]any)
			if !ok || len(list) > 9 {
				return false
			}
			for _, flag := range list {
				if !in("run_started waiting_input waiting_approval waiting_connection run_failed cancelled interrupted work_completed post_failed", flag) {
					return false
				}
			}
			continue
		}
		if name == "activity" && key == "opened" || key == "saturated" || single && in("ready submitted has_image has_app_ref waited_input waited_connection retried streamed retryable recovered", key) {
			if _, ok := value.(bool); !ok {
				return false
			}
			continue
		}
		if strings.HasSuffix(key, "_hist") {
			list, ok := value.([]any)
			if !ok || len(list) != len(bounds(key))+1 {
				return false
			}
			for _, count := range list {
				if number(count) < 0 || number(count) > 1e6 {
					return false
				}
			}
			continue
		}
		limit := int64(1e6)
		if strings.HasSuffix(key, "_ms") {
			limit = 604800000
		}
		if strings.HasSuffix(key, "_bucket") {
			limit = 6
			if key == "length_bucket" {
				limit = 7
			}
			if key == "elapsed_bucket" {
				limit = 8
			}
		}
		if key == "sample_pct" && number(value) != map[string]int64{"request_sample": 5, "generation_sample": 1}[name] {
			return false
		}
		if number(value) < 0 || number(value) > limit {
			return false
		}
	}
	raw, err := json.Marshal(ev)
	return err == nil && len(raw) <= 8192
}

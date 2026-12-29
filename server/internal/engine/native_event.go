package engine

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"unicode"
)

type ToolEvent struct {
	ID, Label, Status, Kind, Target string
	Started, Progress, Image        bool
	Payload                         json.RawMessage
}

func ParseToolEvent(harness, name string, raw json.RawMessage) ToolEvent {
	item, id, label, status := nativeToolEvent(name, raw)
	if id == "" {
		return ToolEvent{}
	}
	payload, _ := json.Marshal(item)
	e := ToolEvent{ID: id, Label: label, Status: status, Payload: payload, Progress: isProgressCall(harness, item),
		Started: name == "item/started" || name == "tool_call", Image: harness == "codex" && label == "imageView" && (name == "item/started" || name == "item/completed")}
	if status == "running" || name == "item/completed" && harness == "codex" {
		e.Kind, e.Target = NativeActivity(item)
	}
	return e
}

// NativePermission decodes tool identity only. Authorization stays with
// the application that owns the Bot, current Run and connector policy.
func NativePermission(name string, raw json.RawMessage) string {
	if name != "session/request_permission" {
		return ""
	}
	return str(obj(obj(obj(decode(raw), "toolCall"), "_meta"), "qoder"), "toolName")
}

func nativeToolEvent(name string, raw json.RawMessage) (item object, id, label, status string) {
	p := decode(raw)
	item = obj(p, "item")
	id = str(item, "id")
	label = str(item, "type")
	if name == "tool_call" || name == "tool_call_update" {
		item = obj(p, "update")
		id = str(item, "toolCallId")
		label = str(item, "title")
	}
	status = "running"
	if name == "item/completed" || str(item, "status") == "completed" {
		status = "completed"
	}
	if str(item, "status") == "failed" {
		status = "failed"
	}
	if label == "" {
		label = "tool"
	}
	return
}

func isProgressCall(engine string, item object) bool {
	var tool string
	switch engine {
	case "qoder":
		tool = str(item, "name")
		if tool == "" {
			tool = str(obj(obj(item, "_meta"), "qoder"), "toolName")
		}
	case "deepseek":
		tool = str(item, "title")
	case "antigravity":
		return str(item, "name") == "mcp_yobo_report_progress"
	case "opencode":
		tool = strings.TrimPrefix(str(item, "name"), "yobo_")
	default:
		return false
	}
	if tool == "mcp_call" {
		tool = str(obj(item, "input"), "toolName")
		if tool == "" {
			tool = str(obj(item, "rawInput"), "toolName")
		}
	}
	return tool == "mcp__yobo__report_progress" || tool == "report_progress"
}

func ProgressText(value string, limit int) string {
	value = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, value)), " ")
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return value
}

func fileTarget(value string) string {
	if value == "" || value == "." || strings.HasPrefix(value, "attachment:") {
		return ""
	}
	return ProgressText(path.Base(strings.ReplaceAll(value, "\\", "/")), 80)
}

func ToolActivity(name string, args object) (string, string) {
	file := fileTarget(str(args, "path"))
	if file == "" {
		file = fileTarget(str(args, "file_path"))
	}
	switch strings.ToLower(name) {
	case "read", "read_file", "read_batch":
		return "read", file
	case "write", "write_file":
		return "write", file
	case "edit", "apply_patch", "str_replace":
		return "edit", file
	case "ls", "list_files":
		return "list", file
	case "grep", "glob", "search":
		return "search", ""
	case "bash", "execute", "run_command":
		return "command", ""
	case "websearch", "web_search":
		return "web", ProgressText(str(args, "query"), 80)
	case "fetch", "webfetch", "web_fetch":
		u, err := url.Parse(str(args, "url"))
		if err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			return "fetch", ProgressText(u.Hostname(), 80)
		}
		return "fetch", ""
	case "imageview", "view_image":
		return "image", file
	case "publish_file":
		return "publish", file
	case "routine_save":
		return name, ProgressText(str(args, "name"), 80)
	case "app_request_access":
		return name, ProgressText(str(args, "app"), 80)
	case "start_work", "delegate", "ask_user", "report_work", "routine_list", "routine_control", "schedule_follow_up", "resolve_work_question", "app_describe_action":
		return name, ""
	}
	if strings.HasPrefix(name, "app_") {
		app, operation, _ := strings.Cut(strings.TrimPrefix(name, "app_"), "_")
		if app == "gmail" || app == "126" || app == "163" {
			switch operation {
			case "search":
				return "mail_search", ""
			case "read_message":
				return "mail_read", ""
			}
		}
		return "app", ""
	}
	return "tool", ""
}

func NativeActivity(item object) (string, string) {
	switch str(item, "type") {
	case "imageView":
		return "image", fileTarget(str(item, "path"))
	case "webSearch":
		action := obj(item, "action")
		if str(action, "url") != "" {
			return ToolActivity("fetch", action)
		}
		if str(action, "query") != "" {
			return ToolActivity("web_search", action)
		}
		return ToolActivity("web_search", item)
	case "fileChange":
		changes, _ := item["changes"].([]any)
		if len(changes) > 0 {
			change, _ := changes[0].(object)
			kind := "edit"
			if str(obj(change, "kind"), "type") == "add" {
				kind = "write"
			}
			return kind, fileTarget(str(change, "path"))
		}
		return "edit", ""
	case "commandExecution":
		if name := str(item, "name"); name != "" { // Qoder tool_use
			return ToolActivity(name, obj(item, "input"))
		}
		actions, _ := item["commandActions"].([]any)
		if len(actions) == 1 {
			action, _ := actions[0].(object)
			switch str(action, "type") {
			case "read":
				return "read", fileTarget(str(action, "path"))
			case "listFiles":
				return "list", fileTarget(str(action, "path"))
			case "search":
				return "search", fileTarget(str(action, "path"))
			}
		}
		return ToolActivity("run_command", item)
	case "mcpToolCall":
		return "tool", ""
	}
	// ACP titles may be free-form and include arguments. Only interpret
	// recognized names or protocol kinds, never render a title verbatim.
	kind, target := ToolActivity(str(item, "title"), obj(item, "rawInput"))
	if kind == "tool" {
		kind, target = ToolActivity(str(item, "kind"), obj(item, "rawInput"))
	}
	if locations, ok := item["locations"].([]any); ok && len(locations) > 0 && target == "" && (kind == "read" || kind == "edit" || kind == "write") {
		location, _ := locations[0].(object)
		target = fileTarget(str(location, "path"))
	}
	return kind, target
}

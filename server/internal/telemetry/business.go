package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"strings"
	"time"
)

type Fact struct {
	Chat                                   string
	Bytes                                  int64
	Domain, Dim, Key                       string
	Run, Parent, Work, Bot, Engine, Origin string
	Length, Files, Targets                 int
	Assistant, Refs, Image, Continued      bool
}
type request struct {
	waitRecorded                                                        bool
	retries                                                             map[string]int
	recoveries                                                          map[string]bool
	delegated                                                           int
	visible                                                             bool
	at                                                                  time.Time
	origin, bot, engine                                                 string
	targets, posted, ended, runs, attempts, tools, approvals, followups int
	sample                                                              fields
	closed                                                              bool
}

func (book *ledger) distinct(kind, id string) bool {
	if id == "" {
		return false
	}
	digest := sha256.Sum256([]byte(book.ID + "/" + id))
	key := "day/" + book.day() + "/" + kind + "/" + hex.EncodeToString(digest[:16])
	if book.Marks[key] != 0 || len(book.Marks) > 20000 {
		return false
	}
	book.Marks[key] = 1
	return true
}

func (book *ledger) expireLinks() bool {
	changed := false
	for id, at := range book.chats {
		if book.now.Sub(at) >= 7*dayLength {
			delete(book.chats, id)
		}
	}
	for id, root := range book.links {
		age := book.now.Sub(root.at)
		if age >= dayLength && !root.closed && !root.waitRecorded {
			root.waitRecorded = true
			book.finish(root, "timeout24")
			root.closed = false
			changed = true
		}
		if age >= 7*dayLength || age < 0 {
			delete(book.links, id)
			delete(book.sources, id)
		}
	}
	for id, start := range book.automatic {
		if book.now.Sub(start) >= 7*dayLength {
			delete(book.automatic, id)
			delete(book.sources, id)
		}
	}
	for id, attempt := range book.attempts {
		if book.now.Sub(attempt.started) >= 7*dayLength {
			delete(book.attempts, id)
		}
	}
	return changed
}

func Engine(name string) string {
	if in(choices["engine"], name) {
		return name
	}
	return "other"
}
func Commit(facts []Fact) {
	if len(facts) == 0 {
		return
	}
	current.Load().record(func(book *ledger) {
		for _, fact := range facts {
			book.business(fact)
		}
	})
}
func (book *ledger) sample(kind string, pct, limit int) bool {
	key := "day/" + book.day() + "/" + kind
	draw := book.draw
	if draw == nil {
		draw = random
	}
	if book.Marks[key] >= limit || draw(100) >= pct {
		return false
	}
	book.Marks[key]++
	return true
}
func (book *ledger) business(fact Fact) {
	if book.links == nil {
		book.links = map[string]*request{}
		book.sources = map[string]string{}
	}
	root := book.links[fact.Run]
	if root == nil {
		root = book.links[fact.Work]
	}
	if root == nil {
		root = book.links[fact.Parent]
	}
	if root != nil && book.now.Sub(root.at) > 7*dayLength {
		root = nil
	}
	switch fact.Domain {
	case "size":
		book.add("file", fact.Dim, "size_hist", fact.Bytes)
	case "accepted":
		if root != nil || fact.Run == "" || !in("desktop paired dingtalk", fact.Origin) {
			return
		}
		origin := fact.Origin
		root = &request{at: book.now, origin: origin, bot: fact.Bot, engine: Engine(fact.Engine), runs: 1}
		book.links[fact.Run] = root
		if fact.Work != "" {
			book.links[fact.Work] = root
			root.targets = 1
			book.sources[fact.Work] = "chat"
		}
		if origin == "desktop" {
			book.activate("submitted", "")
			book.add("activity", "", "requests", 1)
			book.first("request_accepted", origin)
		}
		if origin == "paired" {
			book.add("sync", "", "inputs_accepted", 1)
			book.first("paired_input", origin)
		}
		if origin == "dingtalk" {
			book.add("channel", "dingtalk", "accepted", 1)
		}
		book.add("message", origin, "accepted", 1)
		if origin != "dingtalk" {
			book.add("message", origin, "text_length_hist", int64(fact.Length))
		}
		book.add("message", origin, "attachments_hist", int64(fact.Files))
		if fact.Files > 0 {
			book.add("message", origin, "with_files", 1)
			book.first("attachment_sent", origin)
		}
		if fact.Image {
			book.add("message", origin, "with_image", 1)
		}
		if fact.Refs {
			book.add("message", origin, "with_app_ref", 1)
		}
		if fact.Targets > 1 {
			book.add("message", origin, "multi_target", 1)
		}
		bot := "custom"
		if fact.Assistant {
			bot = "assistant"
		}
		book.add("bot", "", bot+"_requests", 1)
		if book.distinct("bot", fact.Bot) {
			book.add("bot", "", "distinct_used", 1)
		}
		if book.distinct("conversation", fact.Chat) {
			book.add("conversation", "", "distinct_active", 1)
		}
		if fact.Chat != "" {
			if book.chats == nil {
				book.chats = map[string]time.Time{}
			}
			_, seen := book.chats[fact.Chat]
			fact.Continued = fact.Continued || seen
			book.chats[fact.Chat] = book.now
		}
		input := "new"
		if fact.Continued {
			input = "continued"
			book.add("conversation", "", "continued", 1)
		} else {
			book.add("conversation", "", "first_input", 1)
		}
		if origin != "dingtalk" && book.sample("request", 5, 20) {
			root.sample = fields{"sample_pct": 5, "engine": root.engine, "origin": origin, "bot_kind": bot, "input_kind": input, "length_bucket": bucket("text_length_hist", int64(fact.Length)), "attachments_bucket": bucket("attachments_hist", int64(fact.Files)), "has_image": fact.Image, "has_app_ref": fact.Refs, "waited_input": false, "waited_connection": false, "retried": false}
		}
	case "child":
		if root == nil {
			return
		}
		book.links[fact.Run] = root
		root.runs++
		if fact.Work != "" && book.links[fact.Work] == nil {
			book.links[fact.Work] = root
			root.targets++
			source := "chat"
			if fact.Bot != root.bot {
				source = "delegation"
				root.delegated++
				book.first("delegated", root.origin)
				book.add("delegation", "", "targets", 1)
				book.add("delegation", "", "children_created", 1)
				if root.delegated == 1 {
					book.add("delegation", "", "roots", 1)
				}
			}
			book.sources[fact.Work] = source
			if root.targets == 1 {
				book.add("request", root.origin, "dispatched", 1)
			}
		}
	case "follow":
		origin := fact.Origin
		if origin == "" && root != nil {
			origin = root.origin
		}
		if !in("desktop paired dingtalk", origin) {
			return
		}
		book.add("message", origin, fact.Key, 1)
		if origin == "desktop" && fact.Key != "retried" {
			book.add("activity", "", "followups", 1)
		}
		if root != nil {
			if fact.Run != "" {
				book.links[fact.Run] = root
			}
			root.followups++
			if fact.Key == "retried" {
				if root.retries == nil {
					root.retries = map[string]int{}
					root.recoveries = map[string]bool{}
				}
				root.retries[fact.Run] = root.retries[fact.Parent] + 1
				if root.sample != nil {
					root.sample["retried"] = true
				}
			}
		}
	case "run":
		if root != nil && root.origin != "desktop" {
			return
		}
		if root == nil && !in(choices["trigger"], book.sources[fact.Work]) {
			return
		}
		book.add("outcome", "run "+fact.Dim, fact.Key, 1)
		if root != nil && root.origin == "desktop" {
			if flag := map[string]string{"failed": "run_failed", "cancelled": "cancelled", "interrupted": "interrupted"}[fact.Key]; flag != "" {
				book.flag(flag)
			}
		}
		if root != nil && root.targets == 0 && fact.Key != "completed" {
			book.finish(root, fact.Key)
		}
	case "reply":
		if root != nil && root.targets == 0 && !root.closed {
			book.add("request", root.origin, "direct", 1)
			book.result(root, "reply")
			book.finish(root, "completed")
		}
	case "occurrence":
		if !in(choices["trigger"], fact.Dim) {
			return
		}
		if fact.Work != "" {
			book.sources[fact.Work] = fact.Dim
			if book.automatic == nil {
				book.automatic = map[string]time.Time{}
			}
			book.automatic[fact.Work] = book.now
		}
		book.add("routine", fact.Dim, fact.Key, 1)
		book.add("outcome", "occurrence "+fact.Dim, fact.Key, 1)
	case "work", "settlement", "delivery":
		source := book.sources[fact.Work]
		if source == "" {
			return
		}
		if fact.Domain == "work" {
			book.add("work", source, fact.Key, 1)
			if root != nil && root.origin == "desktop" {
				if flag := map[string]string{"wait_input": "waiting_input", "wait_approval": "waiting_approval", "wait_connection": "waiting_connection"}[fact.Key]; flag != "" {
					book.flag(flag)
				}
			}
			if root != nil && root.sample != nil {
				if fact.Key == "wait_input" {
					root.sample["waited_input"] = true
				}
				if fact.Key == "wait_connection" {
					root.sample["waited_connection"] = true
				}
			}
			return
		}
		if root == nil || root.origin == "desktop" {
			book.add("outcome", fact.Domain+" "+source, fact.Key, 1)
			if root != nil {
				if fact.Domain == "settlement" && fact.Key == "completed" {
					book.flag("work_completed")
				}
				if fact.Domain == "delivery" && fact.Key == "failed" {
					book.flag("post_failed")
				}
			}
		}
		if in(choices["trigger"], source) {
			if fact.Key == "posted_result" || fact.Key == "posted_other" {
				book.add("routine", source, "posted", 1)
			} else if fact.Domain == "settlement" || fact.Key == "quiet" {
				book.add("routine", source, fact.Key, 1)
			}
			if fact.Key == "completed" && source != "manual" {
				book.first("routine_succeeded", source)
				if source == "event" {
					book.first("event_succeeded", source)
				}
			}
		}
		if fact.Domain == "delivery" && root != nil && root.closed && fact.Key == "posted_result" && root.recoveries != nil && !root.recoveries[fact.Work] {
			root.recoveries[fact.Work] = true
			book.add("request", root.origin, "recovered_after_retry", 1)
			book.add("work", source, "recovered", 1)
		}
		if fact.Domain == "delivery" && root != nil && !root.closed {
			root.ended++
			if fact.Key == "posted_result" {
				book.result(root, "work")
			}
			if root.ended >= root.targets {
				book.finish(root, fact.Key)
			}
		}
	case "milestone":
		book.first(fact.Key, fact.Origin)
	default:
		if strings.HasSuffix(fact.Key, "_hist") {
			book.add(fact.Domain, fact.Dim, fact.Key, fact.Bytes)
			return
		}
		if fact.Domain == "tool" && fact.Key == "started" && book.attempts[fact.Run] != nil {
			book.attempts[fact.Run].called++
		}
		if root != nil && fact.Domain == "tool" && fact.Key == "started" {
			root.tools++
		}
		if root != nil && fact.Domain == "approval" && fact.Key == "requested" {
			root.approvals++
		}
		book.add(fact.Domain, fact.Dim, fact.Key, 1)
	}
}
func (book *ledger) result(root *request, kind string) {
	root.posted++
	if root.origin == "desktop" {
		key := "posted_results"
		if kind == "reply" {
			key = "direct_replies"
			book.first("first_reply", root.origin)
		} else {
			book.first("first_work_result", root.origin)
		}
		book.add("activity", "", key, 1)
		book.activate("first_result", kind)
	}
	if root.posted == 1 {
		elapsed := book.now.Sub(root.at).Milliseconds()
		book.add("request", root.origin, "first_result", 1)
		book.add("request", root.origin, "first_result_hist", elapsed)
		if root.sample != nil && elapsed >= 0 {
			root.sample["first_result_ms"] = elapsed
		}
	}
}
func (book *ledger) finish(root *request, status string) {
	if root.closed {
		return
	}
	root.closed = true
	result, key := "failed", "none_failed"
	switch {
	case status == "timeout24":
		result, key = "open_at_24h", "still_waiting"
	case root.posted >= max(1, root.targets):
		result, key = "all", "all_results"
	case root.posted > 0:
		result, key = "partial", "partial"
	case status == "cancelled":
		result, key = "cancelled", "cancelled"
	}
	if key != "" {
		book.add("request", root.origin, key, 1)
	}
	if result == "all" {
		book.add("request", root.origin, "all_results_hist", book.now.Sub(root.at).Milliseconds())
	}
	if root.delegated > 0 && status != "timeout24" {
		book.add("delegation", "", "fanout_hist", int64(root.delegated))
		if root.delegated == root.targets {
			outcome := "none_posted"
			if result == "all" {
				outcome = "all_posted"
			} else if result == "partial" {
				outcome = "some_posted"
			}
			book.add("delegation", "", outcome, 1)
			if root.posted > 1 {
				book.first("multi_bot_result", root.origin)
			}
		}
	}
	if root.sample == nil {
		return
	}
	props := maps.Clone(root.sample)
	root.sample = nil
	props["result"] = result
	props["route"] = "direct"
	if root.targets > 0 {
		props["route"] = "delegated"
		if root.delegated > 0 && root.delegated < root.targets {
			props["route"] = "mixed"
		}
	} else if root.posted == 0 {
		props["route"] = "unresolved"
	}
	for name, count := range map[string]int{"targets": root.targets, "work_count": root.targets, "run_count": root.runs, "attempts": root.attempts, "tools": root.tools, "approvals": root.approvals, "followups": root.followups, "posted": root.posted} {
		props[name+"_bucket"] = bucket("attachments_hist", int64(count))
	}
	props["elapsed_ms"] = book.now.Sub(root.at).Milliseconds()
	if result == "all" {
		props["all_results_ms"] = props["elapsed_ms"]
	}
	book.put("", "request_sample", props, true)
}
func ConnectorCategory(app string) string {
	switch app {
	case "gmail", "126", "163", "qq_mail", "outlook":
		return "mail"
	case "googlecalendar":
		return "calendar"
	case "slack", "discord", "feishu", "microsoft_teams", "microsoft_teams_bot":
		return "chat"
	case "notion", "confluence", "googledocs", "googlesheets":
		return "docs"
	case "googledrive", "one_drive", "dropbox", "box":
		return "storage"
	case "github", "gitlab", "bitbucket":
		return "development"
	case "linear", "jira", "todoist", "trello", "asana", "clickup", "airtable", "microsoft_todo":
		return "productivity"
	}
	return "other"
}

func Tool(name string) string {
	name = strings.TrimPrefix(name, "native.")
	switch name {
	case "read_file", "list_files", "read", "read_batch", "ls", "Read":
		return "file_read"
	case "write_file", "edit_file", "apply_patch", "write", "edit", "str_replace", "Write", "Edit":
		return "file_write"
	case "grep", "glob", "search", "Grep", "Glob":
		return "search"
	case "exec_command", "shell", "commandExecution", "run_command", "bash", "Bash", "execute":
		return "command"
	case "ask_user", "resolve_work_question":
		return "question"
	case "schedule_follow_up":
		return "reminder"
	case "routine_list", "routine_save", "routine_control", "routine_save_event":
		return "routine"
	case "start_work", "delegate":
		return "delegate"
	case "report_work":
		return "report"
	case "publish_file", "publish_artifact":
		return "publish"
	case "search_history", "read_history":
		return "history"
	case "web_search", "webSearch", "web_fetch", "webfetch", "fetch", "WebSearch", "WebFetch":
		return "web"
	case "imageView", "imageGeneration":
		return "image"
	case "fileChange":
		return "file_write"
	}
	if strings.HasPrefix(name, "app_") {
		return "connector"
	}
	if strings.HasSuffix(name, "_routine") {
		return "routine"
	}
	return "other"
}

func Action(name string) string {
	switch name {
	case "read_file", "list_files", "mail_read_message", "mail_search", "mail_download_attachment", "mail_folder_status", "mail_list_folders":
		return "read"
	case "write_file", "apply_patch", "item/fileChange/requestApproval", "mail_mark_read", "mail_mark_unread", "mail_move_message":
		return "write"
	case "run_command", "item/commandExecution/requestApproval":
		return "execute"
	case "item/permissions/requestApproval":
		return "authorize"
	case "send", "send_email", "send_message", "mail_send_message", "mail_reply_message", "mail_forward_message":
		return "send"
	case "delete", "delete_file", "mail_delete_message":
		return "delete"
	}
	if strings.HasPrefix(name, "read.") {
		return "read"
	}
	if strings.HasPrefix(name, "call.") {
		return "write"
	}
	return "other"
}

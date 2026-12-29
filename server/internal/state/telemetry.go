package state

import (
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"yobo/server/internal/bots"
	"yobo/server/internal/telemetry"
)

type inputObservation struct {
	run, parent, kind, origin string
	length                    int
}

func (st *State) MarkInput(run, parent, kind, text string, paired bool) {
	if !telemetry.Enabled() {
		return
	}
	origin := "desktop"
	if paired {
		origin = "paired"
	}
	length := 0
	for _, char := range text {
		length += utf16.RuneLen(char)
		if length >= 32001 {
			break
		}
	}
	st.inputObservation = &inputObservation{run, parent, kind, origin, length}
}

func (st *State) MarkDirectReply(id string) { st.directReply = id }
func observeCommit(old, next *State, rows []historyChange) {
	if !telemetry.Enabled() {
		if len(next.Runs) > len(old.Runs) {
			telemetry.Existing()
		}
		return
	}
	var facts []telemetry.Fact
	add := func(domain, dim, key string) {
		if key != "" {
			facts = append(facts, telemetry.Fact{Domain: domain, Dim: dim, Key: key})
		}
	}
	first := func(key string) {
		facts = append(facts, telemetry.Fact{Domain: "milestone", Origin: "desktop", Key: key})
	}
	duration := func(domain, dim, key, created string) {
		if at, err := time.Parse(time.RFC3339Nano, created); err == nil {
			elapsed := time.Since(at).Milliseconds()
			if elapsed >= 0 && elapsed <= 604800000 {
				facts = append(facts, telemetry.Fact{Domain: domain, Dim: dim, Key: key, Bytes: elapsed})
			}
		}
	}
	input := next.inputObservation
	if input != nil && input.kind != "new" {
		facts = append(facts, telemetry.Fact{Domain: "follow", Key: input.kind, Run: input.run, Parent: input.parent, Origin: input.origin})
	}
	for _, change := range rows {
		index := change.ordinal
		switch record := change.record.(type) {
		case *Run:
			if record.Historical || index < len(old.Runs) && old.Runs[index].ID != record.ID {
				continue
			}
			if index >= len(old.Runs) {
				if record.ParentID != "" || record.RetryOf != "" {
					facts = append(facts, telemetry.Fact{Domain: "child", Run: record.ID, Parent: record.ParentID, Work: record.WorkItemID, Bot: record.BotID})
				} else if (input != nil && input.run == record.ID && input.kind == "new" || record.Source == "dingtalk") && !IsTerminal(record.Status) {
					origin := "desktop"
					if record.SyncedInput {
						origin = "paired"
					} else if record.Source == "dingtalk" {
						origin = "dingtalk"
					}
					length := 0
					if input != nil {
						length = input.length
					}
					fact := telemetry.Fact{Domain: "accepted", Origin: origin, Run: record.ID, Work: record.WorkItemID, Bot: record.BotID, Engine: record.Engine, Assistant: record.BotID == next.Assistant.BotID, Files: len(record.Files), Refs: len(record.AppRefs) > 0, Length: length, Targets: len(record.TargetBotIDs)}
					for _, id := range record.Files {
						for _, file := range next.Files {
							if file.ID == id {
								kind := fileType(file.Name)
								fact.Image = fact.Image || kind == "image"
								add("file", kind, "sent")
								break
							}
						}
					}
					fact.Chat = record.ConversationID
					for prior := len(old.Runs) - 1; prior >= 0; prior-- {
						if old.Runs[prior].ConversationID == fact.Chat && old.Runs[prior].ParentID == "" && !old.Runs[prior].Historical {
							fact.Continued = true
							break
						}
					}
					facts = append(facts, fact)
				}
			} else if input == nil && len(record.Inputs) > len(old.Runs[index].Inputs) {
				facts = append(facts, telemetry.Fact{Domain: "follow", Run: record.ID, Key: "followup"})
			}
			if IsTerminal(record.Status) && (index >= len(old.Runs) || !IsTerminal(old.Runs[index].Status)) {
				role := record.Role
				if role == "router_summary" {
					role = "router"
				}
				facts = append(facts, telemetry.Fact{Domain: "run", Run: record.ID, Work: record.WorkItemID, Dim: telemetry.Engine(record.Engine) + "_" + role, Key: record.Status})
				if next.directReply == record.ID && record.Status == "completed" && record.Phase == "done" {
					facts = append(facts, telemetry.Fact{Domain: "reply", Run: record.ID})
				}
			}
		case *ToolRecord:
			if index < len(old.Tools) && (old.Tools[index].ID != record.ID || old.Tools[index].Status == record.Status) {
				continue
			}
			if record.Name == "report_progress" || record.Name == "native.agentMessage" || record.Name == "native.reasoning" || record.Name == "native.dynamicToolCall" || record.Name == "native.userMessage" {
				continue
			}
			status := record.Status
			if status == "running" {
				status = "started"
			} else if index < len(old.Tools) && old.Tools[index].Status == "running" {
				duration("tool", telemetry.Tool(record.Name), "execution_hist", record.Created)
			}
			facts = append(facts, telemetry.Fact{Domain: "tool", Run: record.RunID, Dim: telemetry.Tool(record.Name), Key: status})
		}
	}
	for index, item := range next.Occurrences {
		if item.Disposition == "pending" || index < len(old.Occurrences) && (old.Occurrences[index].ID != item.ID || old.Occurrences[index].Disposition != "pending") {
			continue
		}
		trigger := "schedule"
		if item.Source == "manual" {
			trigger = "manual"
		} else if item.Event != nil {
			trigger = "event"
		}
		facts = append(facts, telemetry.Fact{Domain: "occurrence", Dim: trigger, Key: item.Disposition, Work: item.WorkItemID})
	}
	for index, item := range next.WorkItems {
		if item.Historical {
			continue
		}
		if index >= len(old.WorkItems) {
			facts = append(facts, telemetry.Fact{Domain: "work", Work: item.ID, Key: "created"})
		} else if old.WorkItems[index].ID != item.ID || old.WorkItems[index].Status == item.Status {
			continue
		}
		key := map[string]string{"active": "started", "waiting_input": "wait_input", "waiting_approval": "wait_approval", "waiting_connection": "wait_connection", "cancelled": "cancelled", "interrupted": "interrupted"}[item.Status]
		if key != "" {
			facts = append(facts, telemetry.Fact{Domain: "work", Work: item.ID, Key: key})
		}
	}
	for index, item := range next.Deliveries {
		if index >= len(old.Deliveries) {
			facts = append(facts, telemetry.Fact{Domain: "settlement", Work: item.WorkItemID, Key: item.WorkStatus})
		} else if old.Deliveries[index].ID != item.ID || old.Deliveries[index].State != "pending" {
			continue
		}
		if item.State == "pending" {
			continue
		}
		key := item.State
		if key == "posted" {
			key = "posted_other"
			if item.WorkStatus == "completed" && !item.Quiet && (len(item.Files) > 0 || strings.TrimSpace(item.Text) != "") {
				key = "posted_result"
				if len(item.Files) > 0 {
					first("artifact_delivered")
					for range item.Files {
						add("file", "other", "delivered")
					}
				}
			}
		}
		facts = append(facts, telemetry.Fact{Domain: "delivery", Work: item.WorkItemID, Key: key})
	}
	for index, item := range next.Approvals {
		if index < len(old.Approvals) && (old.Approvals[index].ID != item.ID || old.Approvals[index].Status == item.Status) {
			continue
		}
		key := item.Status
		action := item.Tool
		if item.IntentID != "" {
			if intent := next.Intent(item.IntentID); intent != nil {
				action = intent.Action
			}
		}
		class := telemetry.Action(action)
		if key == "pending" {
			key = "requested"
		} else if key == "approved" || key == "rejected" {
			first("approval_resolved")
			duration("approval", class, "decision_hist", item.Created)
		}
		facts = append(facts, telemetry.Fact{Domain: "approval", Run: item.RunID, Dim: class, Key: key})
	}
	for index, item := range next.Routines {
		trigger := "schedule"
		if item.EventTrigger != nil {
			trigger = "event"
		}
		if index >= len(old.Routines) {
			add("routine", trigger, "created")
			if !item.Enabled {
				continue
			}
		} else {
			prior := old.Routines[index]
			if prior.ID != item.ID {
				continue
			}
			if item.Deleted && !prior.Deleted {
				add("routine", trigger, "deleted")
				continue
			}
			if item.Enabled == prior.Enabled {
				if item.Revision != prior.Revision {
					add("routine", trigger, "edited")
				}
				continue
			}
		}
		if item.Enabled {
			add("routine", trigger, "enabled")
			first("routine_enabled")
		} else {
			add("routine", trigger, "disabled")
		}
	}
	for index, bot := range next.Bots {
		var prior *bots.Bot
		if index < len(old.Bots) && old.Bots[index].ID == bot.ID {
			prior = &old.Bots[index]
		} else {
			prior = old.Bot(bot.ID)
		}
		if prior == nil {
			add("bot", "", "created")
			first("bot_created")
			continue
		}
		if prior.Engine != bot.Engine {
			add("bot", "", "engine_changed")
			add("settings", "", "agent_changed")
			add("runtime", telemetry.Engine(bot.Engine), "selected")
			add("setup", "", "agent_selected")
		}
		if prior.Name != bot.Name || prior.Role != bot.Role {
			add("bot", "", "identity_changed")
		}
		if prior.Instructions != bot.Instructions {
			add("bot", "", "instructions_changed")
		}
		if prior.Model != bot.Model {
			add("bot", "", "model_changed")
			add("settings", "", "model_changed")
			add("model", telemetry.Engine(bot.Engine)+" "+telemetry.ModelFamily(bot.Model), "selected")
		}
		if prior.ApprovalMode != bot.ApprovalMode {
			add("bot", "", "approval_changed")
			add("settings", "", "approval_changed")
		}
		if prior.ReasoningEffort != bot.ReasoningEffort {
			add("settings", "", "effort_changed")
			add("model", telemetry.Engine(bot.Engine)+" "+telemetry.ModelFamily(bot.Model), "effort_changed")
		}
		if prior.ServiceTier != bot.ServiceTier {
			add("settings", "", "tier_changed")
			add("model", telemetry.Engine(bot.Engine)+" "+telemetry.ModelFamily(bot.Model), "tier_changed")
		}
	}
	if old.Settings.Language != next.Settings.Language {
		add("settings", "", "language_changed")
	}
	if old.Settings.Theme != next.Settings.Theme {
		add("settings", "", "appearance_changed")
	}
	if len(next.Conversations) > len(old.Conversations) {
		add("conversation", "", "created")
	}
	if len(next.Files) > len(old.Files) {
		for _, file := range next.Files[len(old.Files):] {
			key := "attached"
			if file.Kind == "artifact" {
				key = "published"
			}
			kind := fileType(file.Name)
			add("file", kind, key)
			facts = append(facts, telemetry.Fact{Domain: "size", Dim: kind, Bytes: file.Size})
		}
	}
	for index, link := range next.ConnectorLinks {
		if index < len(old.ConnectorLinks) && old.ConnectorLinks[index].ID == link.ID {
			if old.ConnectorLinks[index].Status == "pending" && link.Status == "expired" {
				add("connector", telemetry.ConnectorCategory(link.AppID), "expired")
			}
		} else if index >= len(old.ConnectorLinks) && link.Status == "pending" {
			add("connector", telemetry.ConnectorCategory(link.AppID), "link_started")
		}
	}
	for index, item := range next.Connections {
		if index < len(old.Connections) && (old.Connections[index].ID != item.ID || old.Connections[index].Status == item.Status) {
			continue
		}
		if item.Status == "active" {
			add("connector", telemetry.ConnectorCategory(item.AppID), "linked")
			first("connector_linked")
		} else if item.Status == "expired" {
			add("connector", telemetry.ConnectorCategory(item.AppID), "expired")
		}
	}
	for index, item := range next.ConnectorIntents {
		if index >= len(old.ConnectorIntents) {
			add("connector_action", telemetry.Action(item.Action), "requested")
		} else if old.ConnectorIntents[index].Status == item.Status {
			continue
		}
		add("connector_action", telemetry.Action(item.Action), map[string]string{"dispatching": "dispatched", "succeeded": "confirmed", "unknown": "unknown", "failed": "failed", "awaiting_approval": "waiting_approval", "rejected": "blocked"}[item.Status])
		if item.Status == "succeeded" {
			first("connector_succeeded")
		}
	}
	if old.Assistant.Enabled != next.Assistant.Enabled {
		add("settings", "", "assistant_changed")
		if next.Assistant.Enabled {
			add("assistant", "", "enabled")
		} else {
			add("assistant", "", "disabled")
		}
	}
	for index, item := range next.Assistant.Items {
		if index < len(old.Assistant.Items) && old.Assistant.Items[index].Status == item.Status {
			continue
		}
		status := string(item.Status)
		switch status {
		case "done", "ignored", "snoozed":
			first("reminder_acted")
			add("assistant", "", status)
		case "waiting":
			add("assistant", "", "scheduled")
		case "notified":
			add("assistant", "", "published")
		}
	}
	if len(next.DingTalkAccounts) > len(old.DingTalkAccounts) {
		add("channel", "dingtalk", "configured")
	}
	if len(next.DingTalkReceipts) > len(old.DingTalkReceipts) {
		add("channel", "dingtalk", "received")
	}
	for index, item := range next.DingTalkOutbox {
		if index < len(old.DingTalkOutbox) && old.DingTalkOutbox[index].State == item.State {
			continue
		}
		switch item.State {
		case "sent":
			add("channel", "dingtalk", "sent")
			first("channel_delivered")
		case "failed", "unknown":
			add("channel", "dingtalk", item.State)
		}
	}
	for id, device := range next.Sync.Devices {
		prior := old.Sync.Devices[id]
		transport := "other"
		if device.Subject != "" || device.PeerGroup != "" {
			transport = "account"
		} else if device.Origin != "" {
			transport = "lan"
		}
		if prior.ID == "" && device.Pending {
			add("pairing", transport, "started")
		}
		if prior.ApprovedAt == "" && device.ApprovedAt != "" {
			add("pairing", transport, "confirmed")
			first("device_paired")
		} else if prior.ID != "" && device.AuthorizationVersion != prior.AuthorizationVersion {
			add("pairing", transport, "permission_changed")
		}
	}
	for id, item := range next.Sync.Migrations {
		if item.Phase == old.Sync.Migrations[id].Phase {
			continue
		}
		direction := "send"
		if item.Target.Environment == next.Sync.EnvironmentID {
			direction = "receive"
		}
		add("migration", direction, map[string]string{"transferring": "started", "receiving": "started", "prepared": "verified", "published": "applied", "aborted": "cancelled", "cancelled": "cancelled", "recovery": "failed"}[item.Phase])
	}
	telemetry.Commit(facts)
}
func fileType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".avif", ".ico", ".svg":
		return "image"
	case ".txt", ".md", ".pdf", ".doc", ".docx", ".pptx", ".xlsx", ".csv":
		return "document"
	case ".mp3", ".wav", ".aac", ".m4a", ".flac":
		return "audio"
	case ".mp4", ".mov", ".avi", ".webm":
		return "video"
	case ".zip", ".gz", ".tar", ".7z", ".rar":
		return "archive"
	}
	return "other"
}

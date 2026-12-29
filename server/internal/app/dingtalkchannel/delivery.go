package dingtalkchannel

import (
	"slices"
	"strings"
	"time"

	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func dingTalkResult(r state.Run, d work.Delivery) dingtalk.Delivery {
	out := dingtalk.Delivery{Kind: "result", WorkDeliveryID: d.ID}
	if r.Report != nil && r.Report.Outcome == "result" {
		out.At = r.DingTalkAt
	}
	return out
}

func dingTalkDeliveryStatuses(st state.State) map[string][]DingTalkDeliveryStatus {
	out := map[string][]DingTalkDeliveryStatus{}
	receipts := make(map[string]dingtalk.Receipt, len(st.DingTalkReceipts))
	for _, p := range st.DingTalkReceipts {
		receipts[p.ID] = p
	}
	messages := make(map[string]chat.Message, len(st.Messages))
	for _, m := range st.Messages {
		if m.Role == "assistant" {
			messages[m.ID] = m
		}
	}
	workMessages := make(map[string]string, len(st.Deliveries))
	for _, d := range st.Deliveries {
		workMessages[d.ID] = d.MessageID
	}
	var legacy map[string]chat.Message
	for _, d := range st.DingTalkOutbox {
		p, ok := receipts[d.Receipt]
		if !ok {
			continue
		}
		kind := d.Purpose()
		m := messages[d.MessageID]
		if id := d.WorkDelivery(); id != "" {
			m = messages[workMessages[id]]
		} else if d.Kind == "" && (kind == "question" || kind == "end" || kind == "accepted") {
			if legacy == nil {
				legacy = legacyDingTalkDeliveryMessages(st)
			}
			m = legacy[strings.TrimPrefix(d.ID, d.Receipt+":")]
		}
		if m.ConversationID != p.Conversation || d.FileID != "" && !slices.Contains(m.Files, d.FileID) {
			m = chat.Message{}
		}
		status := DingTalkDeliveryStatus{ID: d.ID, Conversation: p.Conversation, State: d.State, MessageID: m.ID, FileID: d.FileID, FailureReason: d.FailureReason}
		a := Account(&st, p.Account)
		status.CanRetry = d.State == "failed" && (kind != assistantNotice || !st.Assistant.SyncEnabled) &&
			st.DingTalkAvailable(a) && !st.DingTalkMigrationFrozen(a.ID) && a.AllowsDelivery(&p) && assistantDeliveryAllowed(&st, d, time.Now())
		if kind == "notification_test" {
			status.NotificationTarget = p.ID
		}
		out[d.Receipt] = append(out[d.Receipt], status)
	}
	return out
}

func legacyDingTalkDeliveryMessages(st state.State) map[string]chat.Message {
	routers := make(map[string]state.Run)
	for _, r := range st.Runs {
		if r.DingTalkReceipt != "" && r.Role == "router" && r.Status == "completed" {
			routers[r.ID] = r
		}
	}
	messages := make(map[string]chat.Message, len(st.Messages))
	for _, m := range st.Messages {
		if m.Role != "assistant" {
			continue
		}
		if m.Question != nil {
			messages[m.ID+":question"] = m
		} else if r, ok := routers[m.RunID]; ok && m.Text == r.Result {
			if r.Phase == "dispatched" {
				messages[r.ID+":accepted"] = m
			} else {
				messages[r.ID+":end"] = m
			}
		}
	}
	return messages
}

// A restore invalidates the old Run's authority to create new sends. Legacy
// bindings are usable only before the environment's first recovery.
func runCanDeliver(st *state.State, r *state.Run) bool {
	if r.DingTalkDeliveryEpoch == "" {
		return st.Sync.RecoveryID == ""
	}
	return r.DingTalkDeliveryEpoch == st.Sync.DataEpoch
}

func CollectReplies(st *state.State, at time.Time) bool {
	return collectReplies(st, at, dingtalk.IndexDeliveries(&st.DingTalkOutbox))
}

func collectReplies(st *state.State, at time.Time, queue func(receipt, id, text string, delivery dingtalk.Delivery) *dingtalk.Delivery) (needsTick bool) {
	blocked := make(map[string]bool)
	for _, a := range st.DingTalkAccounts {
		if !st.DingTalkOwned(&a) || st.DingTalkMigrationFrozen(a.ID) {
			blocked[a.ID] = true
		}
	}
	receipts := make(map[string]*dingtalk.Receipt, len(st.DingTalkReceipts))
	for i := range st.DingTalkReceipts {
		p := &st.DingTalkReceipts[i]
		receipts[p.ID] = p
	}
	appendDelivery := queue
	queue = func(receipt, id, text string, delivery dingtalk.Delivery) *dingtalk.Delivery {
		if p := receipts[receipt]; p != nil && blocked[p.Account] {
			return nil
		}
		return appendDelivery(receipt, id, text, delivery)
	}
	notice := func(receipt, id, text string) {
		queue(receipt, id, text, dingtalk.Delivery{Kind: "notice"})
	}
	runs := make(map[string]*state.Run, len(st.Runs))
	for i := range st.Runs {
		r := &st.Runs[i]
		if runCanDeliver(st, r) {
			runs[r.ID] = r
		}
	}
	previousTool := map[string]string{}
	progressCount := map[string]int{}
	for _, tool := range st.Tools {
		r := runs[tool.RunID]
		if r == nil || r.DingTalkReceipt == "" {
			continue
		}
		p := receipts[r.DingTalkReceipt]
		if p == nil || p.Revoked {
			continue
		}
		a := Account(st, p.Account)
		if a == nil || a.Reply.Progress == "" || a.Reply.Progress == "off" {
			continue
		}
		label := ""
		switch tool.Name {
		case "list_files", "read_file":
			label = dingTalkCopy("Reading work materials")
		case "write_file", "publish_file":
			label = dingTalkCopy("Preparing a file")
		}
		// No tool arguments, paths, output or native diagnostic details are public.
		if label == "" || progressCount[p.ID] >= 12 || a.Reply.Progress == "switch" && previousTool[p.ID] == tool.Name {
			continue
		}
		previousTool[p.ID] = tool.Name
		progressCount[p.ID]++
		notice(p.ID, tool.ID+":progress", label)
	}
	var legacy map[string]chat.Message
	for _, r := range st.Runs {
		if r.DingTalkReceipt == "" || !runCanDeliver(st, &r) {
			continue
		}
		if r.Status == "waiting_approval" {
			notice(r.DingTalkReceipt, r.ID+":approval", dingTalkCopy("Waiting for approval in Yobo."))
		}
		if r.Phase == "connector_handoff" {
			if w := st.WorkItem(r.WorkItemID); w != nil && w.ActiveRunID == r.ID {
				switch w.Status {
				case "waiting_connection":
					notice(r.DingTalkReceipt, r.ID+":connection", dingTalkCopy("Choose an app connection in Yobo to continue."))
				case "waiting_approval":
					if in := st.Intent(w.ConnectorPending); in != nil && (in.Status == "awaiting_approval" || in.Status == "deferred") {
						notice(r.DingTalkReceipt, r.ID+":approval", dingTalkCopy("Waiting for approval in Yobo."))
					}
				}
			}
		}
		if r.Status == "queued" {
			if at.Sub(instant(r.Created)) > 15*time.Second {
				notice(r.DingTalkReceipt, r.ID+":queued", dingTalkCopy("Waiting to start."))
			} else {
				needsTick = true
			}
		}
		if r.Status == "running" && r.Role == "router" {
			needsTick = true
		}
		if !state.IsTerminal(r.Status) {
			continue
		}
		if r.Status != "completed" {
			queue(r.DingTalkReceipt, r.ID+":end", dingTalkCopy("The task did not complete. See Yobo for details."), dingtalk.Delivery{Kind: "end"})
			continue
		}
		if r.Role == "router" && r.Phase != "dispatched" && strings.TrimSpace(r.Result) != "" {
			out := queue(r.DingTalkReceipt, r.ID+":end", r.Result, dingtalk.Delivery{Kind: "end", MessageID: r.DingTalkReplyMessage})
			if out != nil && out.MessageID == "" {
				if legacy == nil {
					legacy = legacyDingTalkDeliveryMessages(*st)
				}
				out.MessageID = legacy[r.ID+":end"].ID
			}
		}
	}
	for _, m := range st.Messages {
		if m.Question == nil || m.Question.Resolution != "" {
			continue
		}
		r := runs[m.RunID]
		if r == nil || r.DingTalkReceipt == "" {
			continue
		}
		queue(r.DingTalkReceipt, m.ID+":question", dingTalkQuestionText(m.Question), dingtalk.Delivery{Kind: "question", MessageID: m.ID})
	}
	for _, d := range st.Deliveries {
		if d.Quiet {
			continue
		}
		r := runs[d.RunID]
		if r == nil || r.Status != "completed" {
			continue
		}
		if d.WorkStatus != "" && d.WorkStatus != "completed" {
			continue
		}
		text := deliveryBody(r, d)
		if strings.TrimSpace(text) == "" {
			if r.Report != nil && len(r.Report.ArtifactIDs) > 0 {
				continue
			}
			text = dingTalkCopy("Task completed. See Yobo for details.")
		}
		if r.DingTalkReceipt != "" {
			queue(r.DingTalkReceipt, d.ID+":result", text, dingTalkResult(*r, d))
		}
		if r.DingTalkNotify != "" {
			queue(r.DingTalkNotify, d.ID+":routine", text, dingtalk.Delivery{Kind: "notice", Proactive: true})
		}
	}
	return needsTick
}

func (s *Service) PublicUpdate(r state.Run, kind, text string) {
	text = strings.TrimSpace(truncateRunes(text, 1200))
	if text == "" {
		return
	}
	_ = s.store.Update("dingtalk.progress", r.ConversationID, r.ID, func(st *state.State) error {
		current := st.Run(r.ID)
		if current == nil || !runCanDeliver(st, current) {
			return nil
		}
		p := Receipt(st, current.DingTalkReceipt)
		if p == nil || !RunAllowed(st, *current) {
			return nil
		}
		settings := Account(st, p.Account).Reply
		if kind == "interim" && settings.Interim || kind == "reasoning" && settings.Reasoning {
			dingtalk.QueueNotice(&st.DingTalkOutbox, p.ID, kind+":"+hash(text), text)
		}
		return nil
	})
}

func (s *Service) Deliver() {
	if s.store.SyncRecoveryPending() {
		return
	}
	st, sequence, changed := s.store.SnapshotAfter(s.idleDeliverySequence)
	if !changed {
		return
	}
	s.idleDeliverySequence = 0
	if st.Sync.RecoveryID != "" && st.EnvironmentHold != "" {
		s.idleDeliverySequence = sequence
		return
	}
	if len(st.DingTalkReceipts) == 0 {
		s.idleDeliverySequence = sequence
		return
	}
	s.streamCard(&st)
	var picked dingtalk.Delivery
	var account dingtalk.Account
	var receipt dingtalk.Receipt
	var react, needsTick bool
	e := s.store.Update("dingtalk.delivery", "", "", func(st *state.State) error {
		if st.Sync.RecoveryID != "" && st.EnvironmentHold != "" {
			return nil
		}
		needsTick = CollectReplies(st, time.Now())
		for i := range st.DingTalkOutbox {
			d := &st.DingTalkOutbox[i]
			if d.State != "pending" {
				continue
			}
			if d.Purpose() == "accepted" {
				d.State = "revoked"
				continue
			}
			p := Receipt(st, d.Receipt)
			if p == nil {
				d.State = "revoked"
				continue
			}
			a := Account(st, p.Account)
			now := time.Now()
			if !st.DingTalkAvailable(a) || !a.AllowsDelivery(p) || !assistantDeliveryAllowed(st, *d, now) {
				d.State = "revoked"
				continue
			}
			if st.DingTalkMigrationFrozen(a.ID) {
				continue
			}
			if d.Kind == assistantNotice && st.Assistant.Settings.InQuietHours(now) {
				needsTick = true
				continue
			}
			d.State = "sending"
			picked, account, receipt = *d, *a, *p
			break
		}
		if picked.ID == "" {
			running := make(map[string]bool)
			for _, r := range st.Runs {
				if r.DingTalkReceipt != "" && r.Status == "running" && runCanDeliver(st, &r) {
					running[r.DingTalkReceipt] = true
				}
			}
			for i := range st.DingTalkReceipts {
				p := &st.DingTalkReceipts[i]
				a := Account(st, p.Account)
				if p.Reacted || p.Revoked || p.MessageID == "" || !running[p.ID] || !st.DingTalkAvailable(a) ||
					st.DingTalkMigrationFrozen(a.ID) || !a.AllowsDestination(p.Target) || a.Reply.NoReaction {
					continue
				}
				p.Reacted = true
				react, receipt, account = true, *p, *a
				break
			}
		}
		return nil
	})
	// Live card text and the queue notice deadline can change without a Store event.
	if e == nil && picked.ID == "" && !react && !needsTick {
		s.idleDeliverySequence = sequence
	}
	if e == nil && react {
		s.sender.React(s.ctx, account, receipt, "reply", productcopy.Text("zh-CN", "Thinking"), "2659900")
	}
	if e != nil || picked.ID == "" {
		return
	}
	chunk := []rune(picked.Text)
	text, end := dingtalk.MarkdownChunk(chunk, picked.Offset)
	kind := picked.Purpose()
	question := kind == "question"
	final := kind == "end" || kind == "result" || question
	status := ""
	var embedded []string
	if picked.At != nil && picked.Offset == 0 && receipt.CardState == "visible" {
		_, _ = s.sender.Card(s.ctx, account, receipt, receipt.CardLast, true)
	}
	if final && picked.Offset == 0 && receipt.Run != "" && picked.At == nil {
		var images []dingtalk.CardImage
		if account.Reply.Mode != "markdown" && account.Reply.Template == dingtalk.StructuredTemplate && kind == "result" && receipt.CardState != "failed" && receipt.CardState != "finished" && receipt.CardState != "unknown" && receipt.CardState != "publishing" && (receipt.Target.Kind == "group" || receipt.Target.Staff != "") {
			images, embedded = s.dingTalkCardImages(account, receipt, picked.WorkDelivery())
			if len(embedded) > 0 {
				if err := s.store.Update("dingtalk.delivery", "", "", func(st *state.State) error {
					for i := range st.DingTalkOutbox {
						d := &st.DingTalkOutbox[i]
						if d.State == "pending" && slices.Contains(embedded, d.ID) {
							d.State = "sending"
						}
					}
					return nil
				}); err != nil {
					images, embedded = nil, nil
				}
			}
		}
		status, text = s.sender.Card(s.ctx, account, receipt, text, true, images...)
	}
	proactive, quietDeferred := false, false
	var sentPart dingtalk.SentPart
	if picked.FileID != "" {
		status, proactive, sentPart = s.sendArtifact(s.ctx, account, receipt, picked.FileID)
	} else if status == "" {
		var at *dingtalk.Mention
		if picked.Offset == 0 {
			at = picked.At
		}
		sender := s.sender
		if picked.Assistant != nil {
			sender.Allowed = func(account dingtalk.Account, receipt dingtalk.Receipt) bool {
				st, _ := s.store.Snapshot()
				now := time.Now()
				if !assistantDeliveryAllowed(&st, picked, now) {
					return false
				}
				quietDeferred = picked.Kind == assistantNotice && st.Assistant.Settings.InQuietHours(now)
				return !quietDeferred
			}
		}
		status, proactive, sentPart = sender.Markdown(s.ctx, account, receipt, text, picked.Proactive, at, question || kind == assistantNotice)
	}
	failureReason := ""
	if status == dingtalk.DirectSendBlocked {
		status, failureReason = "failed", dingtalk.DirectSendBlocked
	}
	_ = s.store.Update("dingtalk.delivery", "", "", func(st *state.State) error {
		for i := range st.DingTalkOutbox {
			d := &st.DingTalkOutbox[i]
			if d.State == "sending" && slices.Contains(embedded, d.ID) {
				switch {
				case status == "sent" && text == "":
					d.State = "sent"
				case status == "unknown":
					d.State = "unknown"
				case status == "revoked":
					d.State = "revoked"
				default:
					d.State = "pending"
				}
			}
		}
		for i := range st.DingTalkOutbox {
			d := &st.DingTalkOutbox[i]
			if d.ID != picked.ID || d.State != "sending" {
				continue
			}
			d.State, d.FailureReason = status, failureReason
			if quietDeferred && d.State == "revoked" && assistantDeliveryAllowed(st, *d, time.Now()) {
				d.State = "pending"
			}
			if status == "sent" {
				if len(sentPart.IDs) != 0 || sentPart.QuoteTitle != "" {
					d.SentParts = append(d.SentParts, sentPart)
				}
				if proactive {
					if p := Receipt(st, receipt.ID); p != nil {
						p.Proactive = true
					}
				}
				d.Offset = end
				if end < len(chunk) {
					d.State = "pending"
				}
			}
			break
		}
		return nil
	})
	if final && receipt.Reacted && end == len(chunk) {
		s.sender.React(s.ctx, account, receipt, "recall", productcopy.Text("zh-CN", "Thinking"), "2659900")
		if status == "sent" && (kind == "result" || kind == "end") {
			st, _ := s.store.Snapshot()
			if r := st.Run(receipt.Run); r != nil && r.Status == "completed" {
				s.sender.React(s.ctx, account, receipt, "reply", "🥳", "")
			}
		}
	}
}

func deliveryBody(r *state.Run, d work.Delivery) string {
	if d.WorkStatus != "" {
		return d.Text
	}
	if r.Report != nil {
		return r.Report.Summary
	}
	return r.Result
}

func QueueArtifacts(st *state.State, r *state.Run, d work.Delivery) {
	if r == nil || r.Status != "completed" || r.DingTalkReceipt == "" || r.Report == nil || r.Report.Outcome != "result" || d.Quiet || !runCanDeliver(st, r) {
		return
	}
	receipt := Receipt(st, r.DingTalkReceipt)
	if receipt == nil || !RunAllowed(st, *r) {
		return
	}
	if len(r.Report.ArtifactIDs) == 0 {
		return
	}
	if text := deliveryBody(r, d); strings.TrimSpace(text) != "" {
		dingtalk.QueueDelivery(&st.DingTalkOutbox, r.DingTalkReceipt, d.ID+":result", text, dingTalkResult(*r, d))
	}
	for _, id := range r.Report.ArtifactIDs {
		for _, f := range st.Files {
			if f.ID == id && f.Kind == "artifact" && f.RunID == r.ID && f.ConversationID == r.ConversationID {
				dingtalk.QueueDelivery(&st.DingTalkOutbox, receipt.ID, d.ID+":file:"+id, f.Name, dingtalk.Delivery{Kind: "artifact", WorkDeliveryID: d.ID, FileID: id})
				break
			}
		}
	}
}

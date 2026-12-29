package execution

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

const (
	listActiveWork        = "list_active_work"
	steerWork             = "steer_work"
	routerInstructionRoot = "router-work-"
)

func routerWorkTools() []engine.ToolSpec {
	return []engine.ToolSpec{
		{Name: listActiveWork, Description: "List work still executing in this conversation. Use each goal, status and latest reported milestone as reference data when giving the user a progress update. Use the ID to identify work the user wants to change.", Schema: schema(object{})},
		{Name: steerWork, Description: "Send the user's explicit change or additional instruction to one active WorkItem from list_active_work. Forward only the part that applies to this WorkItem. Use start_work for a separate request. An accepted instruction is not a completed result.", Schema: schema(object{
			"work_id":     field("ID of the active work the current message explicitly concerns"),
			"instruction": field("The user's instruction for this work only"),
		}, "work_id", "instruction")},
	}
}

func routerWorkTarget(st *state.State, router state.Run, w *work.WorkItem) *state.Run {
	if w == nil || w.BotID != router.BotID || w.ConversationID != router.ConversationID || w.Historical ||
		w.RecoveryReviewID != "" || w.ConnectorPending != "" || w.Source == eventWorkSource || w.Source == "handoff" ||
		(w.Status != "active" && w.Status != "waiting_approval") {
		return nil
	}
	run := st.Run(w.ActiveRunID)
	if run == nil || run.Workdir != router.Workdir || (run.Status != "running" && run.Status != "waiting_approval") {
		return nil
	}
	if router.DingTalkReceipt != "" {
		sender := dingtalkchannel.Receipt(st, router.DingTalkReceipt)
		origin := dingtalkchannel.Receipt(st, run.DingTalkReceipt)
		if sender == nil || origin == nil || sender.Target.Sender != origin.Target.Sender || !sender.CanQuote(*origin) ||
			!dingtalkchannel.RunAllowed(st, router) || !dingtalkchannel.RunAllowed(st, *run) {
			return nil
		}
	}
	return run
}

func (a *Service) listRouterWork(router state.Run) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, _ := a.store.ReadOnly()
	type item struct {
		ID        string `json:"id"`
		Goal      string `json:"goal"`
		Status    string `json:"status"`
		Milestone string `json:"milestone,omitempty"`
	}
	items := []item{}
	for i := len(st.WorkItems) - 1; i >= 0 && len(items) < 20; i-- {
		w := &st.WorkItems[i]
		if run := routerWorkTarget(&st, router, w); run != nil {
			entry := item{ID: w.ID, Goal: truncateRunes(w.Goal, 500), Status: w.Status}
			if inbox := a.liveInputs[run.ID]; inbox != nil {
				for _, step := range inbox.progress.snapshot() {
					if step.Kind == "note" {
						entry.Milestone = step.Target
					}
				}
			}
			items = append(items, entry)
		}
	}
	return marshal(items)
}

func (a *Service) steerRouterWork(ctx context.Context, router state.Run, request string, raw json.RawMessage) (string, error) {
	var args struct {
		WorkID      string `json:"work_id"`
		Instruction string `json:"instruction"`
	}
	if len(raw) > 32000 || json.Unmarshal(raw, &args) != nil || args.WorkID == "" {
		return "", errors.New("Choose an active work item and provide an instruction.")
	}
	input := work.Input{RequestID: routerInstructionRoot + hash(router.ID+":"+request), Text: strings.TrimSpace(args.Instruction)}
	if err := input.Validate(); err != nil {
		return "", err
	}
	digest := commandDigest("steer:"+args.WorkID, input)
	a.mu.Lock()
	defer a.mu.Unlock()
	var workerID string
	err := a.store.Update("work.changed", router.ConversationID, router.ID, func(st *state.State) error {
		parent := st.Run(router.ID)
		if parent == nil || terminal(parent.Status) || parent.Status == "cancelling" || ctx.Err() != nil || st.EnvironmentHold != "" {
			return errors.New("The initiating Run has stopped.")
		}
		w := st.WorkItem(args.WorkID)
		worker := routerWorkTarget(st, *parent, w)
		if worker == nil {
			return errors.New("Work item not found.")
		}
		workerID = worker.ID
		for _, existing := range w.Inputs {
			if existing.RequestID == input.RequestID {
				if existing.Digest != digest {
					return errors.New("Request ID conflict.")
				}
				return nil
			}
		}
		if len(worker.Inputs) >= maxRunInputs {
			return errors.New("This work has reached its additional instruction limit.")
		}
		if err := w.QueueInstruction(input.RequestID, digest, input.Text, state.Now()); err != nil {
			return err
		}
		messageID := routerRequestMessage(st, parent, request)
		if message := st.Message(messageID); message != nil {
			for _, file := range message.Files {
				if !slices.Contains(worker.Files, file) {
					worker.Files = append(worker.Files, file)
				}
			}
		}
		if a.liveInputs[worker.ID] != nil {
			worker.Inputs = append(worker.Inputs, state.RunInput{RequestID: input.RequestID, Digest: digest, MessageID: messageID, State: "pending"})
			worker.Report, worker.ReportError = nil, ""
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	a.pumpRunInputs(workerID)
	return "Instruction recorded for the existing work. It will be delivered to its active execution when possible.", nil
}

func routerRequestMessage(st *state.State, run *state.Run, request string) string {
	for _, input := range run.Inputs {
		if input.RequestID == request {
			return input.MessageID
		}
	}
	for _, message := range st.Messages {
		if message.RunID == run.ID && message.Role == "user" {
			return message.ID
		}
	}
	return ""
}

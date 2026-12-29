package work

import (
	"errors"
	"strings"
	"time"
)

func (p Input) Validate() error {
	if p.RequestID == "" || len(p.RequestID) > 200 || strings.TrimSpace(p.Text) == "" || len(p.Text) > 16000 {
		return errors.New("Provide a request ID and continuation instructions.")
	}
	return nil
}

const RecoveryReviewMessage = "Result needs review after restoring the backup. Starting a new task may repeat previous changes or sends."

func (w WorkItem) ValidateContinuation(input Input, retry bool, at time.Time) error {
	if w.RecoveryReviewID != "" {
		return errors.New(RecoveryReviewMessage)
	}
	if retry {
		if w.Status != "failed" && w.Status != "interrupted" {
			return errors.New("Only failed or interrupted work can be continued. Run completed work as a new occurrence.")
		}
		return nil
	}
	if w.Status != "waiting_input" || w.QuestionID != input.QuestionID {
		return errors.New("The question is no longer waiting for this answer.")
	}
	deadline, _ := time.Parse(time.RFC3339Nano, w.InputDeadline)
	if at.After(deadline) {
		return errors.New("The question has expired.")
	}
	return nil
}

func (w *WorkItem) QueueInstruction(requestID, digest, prompt, at string) error {
	if w.Status != "active" && w.Status != "waiting_approval" {
		return errors.New("Instructions can be added while work is executing. Answer its question explicitly, or start new work after it ends.")
	}
	size := len(prompt)
	for _, input := range w.Inputs {
		size += len(input.Text)
	}
	if len(w.Inputs) >= 20 || size > 64000 {
		return errors.New("This work has reached its additional instruction limit.")
	}
	w.Inputs = append(w.Inputs, WorkInstruction{RequestID: requestID, Digest: digest, Text: prompt, State: "pending", ReceivedRunID: w.ActiveRunID, Created: at})
	w.Updated = at
	return nil
}

func (w WorkItem) HasPendingInstructions() bool {
	for _, input := range w.Inputs {
		if input.State == "pending" {
			return true
		}
	}
	return false
}

func (w *WorkItem) AbandonPendingInstructions() {
	for i := range w.Inputs {
		if w.Inputs[i].State == "pending" {
			w.Inputs[i].State = "not_applied"
		}
	}
}

func (w *WorkItem) TakePendingInstructions(runID string) []string {
	var texts []string
	for i := range w.Inputs {
		input := &w.Inputs[i]
		if input.State == "pending" {
			texts = append(texts, input.Text)
			input.State, input.AppliedRunID = "included", runID
		}
	}
	return texts
}

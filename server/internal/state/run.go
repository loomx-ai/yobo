package state

import (
	"errors"

	"yobo/server/internal/chat"
	"yobo/server/internal/work"
)

func (r *Run) CheckEditHarness(currentHarness string) error {
	if r != nil && r.Engine != "" && r.Engine != currentHarness {
		return &chat.EditHarnessMismatch{RequiredHarness: r.Engine}
	}
	return nil
}

// Automatic runs share a per-Bot dispatch slot and never occupy the
// interactive queue. Appending to a running turn consumes no new slot.
func (r *Run) Automatic() bool {
	return r.Source == "routine" || r.Source == work.SourceEventTask
}

var ErrQueueFull = errors.New("Too many messages are waiting. Finish existing work first.")

func (st *State) InteractiveQueueFull() bool {
	const limit = 50
	active := 0
	for i := range st.Runs {
		r := &st.Runs[i]
		if !r.Automatic() && !IsTerminal(r.Status) {
			active++
			if active >= limit {
				return true
			}
		}
	}
	return false
}

func IsTerminal(status string) bool {
	switch status {
	case "missed", "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

func (r *Run) SetState(status, phase, result string, err error) {
	r.Status, r.Phase, r.Updated = status, phase, Now()
	if IsTerminal(status) {
		r.StartState, r.FinishedAt = "ended", r.Updated
		for i := range r.Inputs {
			if r.Inputs[i].State == "pending" {
				r.Inputs[i].State = "not_applied"
			}
		}
	}
	if result != "" {
		r.Result = result
	}
	if err != nil {
		r.Error = err.Error()
	}
}

// NextAttempt preserves the Run configuration while clearing evidence from the prior execution.
func (r Run) NextAttempt(id, requestID, digest, phase string) Run {
	r.ID, r.RequestID, r.Digest = id, requestID, digest
	r.Status, r.Phase, r.StartState = "queued", phase, "not_started"
	r.AttemptEpoch, r.StartedAt, r.FinishedAt = "", "", ""
	r.NativeIDs = []string{}
	r.ChatThread, r.ChatTurn, r.ChatConfiguration = "", "", ""
	r.ChatHistoryDigest, r.ChatReplyDigest = "", ""
	r.Inputs, r.Report = nil, nil
	r.ReportError, r.Result, r.Error = "", "", ""
	r.ActiveElapsedMS = 0
	r.RecoveryDispatch = nil
	return r
}

func (st *State) ReplayRunRequest(requestID, digest string) (*Run, error) {
	for _, r := range st.Runs {
		if r.RequestID == requestID {
			if r.Digest != digest {
				return nil, errors.New("The request_id has already been used for a different request.")
			}
			return &r, nil
		}
		for _, input := range r.Inputs {
			if input.RequestID != requestID {
				continue
			}
			if input.Digest != digest {
				return nil, errors.New("The request_id has already been used for a different request.")
			}
			return &r, nil
		}
	}
	return nil, nil
}

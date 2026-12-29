package state

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
)

// RunRecoveryDispatch records the independent host evidence for resuming the
// original Run after an owner clears the environment hold.
type RunRecoveryDispatch struct {
	DataEpoch       string `json:"dataEpoch"`
	VerifiedThrough int64  `json:"verifiedThrough"`
}

// Only an explicit same-directory restore has a frozen copy of the original
// database. Its watermark and the selected backup must identify the same history.
func (s *Store) restoreEvidence(restored *State, recoveryID string, previous syncCheckpoint) (*State, int64) {
	watermark := previous
	if snapshot, err := os.ReadFile(restoreWatermarkPath(s.directory.Location, recoveryID)); err == nil {
		watermark = syncCheckpoint{}
		if json.Unmarshal(snapshot, &watermark) != nil || watermark.Environment != previous.Environment ||
			!watermark.matches(previous.checkpointDirectory) {
			return nil, 0
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, 0
	}
	if s.sequence == 0 || watermark.Sequence < s.sequence || restored.Sync.DataEpoch == "" {
		return nil, 0
	}
	db, err := openRestoreReadOnly(preRestorePath(s.directory.Location, recoveryID))
	if err != nil {
		return nil, 0
	}
	defer db.Close()
	var latestSeq int64
	if err = db.QueryRow("SELECT COALESCE(MAX(seq),0) FROM events").Scan(&latestSeq); err != nil || latestSeq != watermark.Sequence {
		return nil, 0
	}
	var originEvent, selectedEvent string
	if err = db.QueryRow(eventIDAt, s.sequence).Scan(&originEvent); err != nil || originEvent == "" {
		return nil, 0
	}
	if err = s.db.QueryRow(eventIDAt, s.sequence).Scan(&selectedEvent); err != nil || selectedEvent != originEvent {
		return nil, 0
	}
	if watermark.EventID != "" {
		var latestEvent string
		if err := db.QueryRow(eventIDAt, latestSeq).Scan(&latestEvent); err != nil || latestEvent != watermark.EventID {
			return nil, 0
		}
	}
	var body []byte
	var latest State
	if err = db.QueryRow("SELECT body FROM state WHERE id=1").Scan(&body); err != nil {
		return nil, 0
	}
	if latest, err = readBackupState(db, body); err != nil ||
		latest.Sync.EnvironmentID != restored.Sync.EnvironmentID || latest.Sync.DataEpoch != restored.Sync.DataEpoch || latest.Sync.RecoveryID == recoveryID ||
		watermark.DataEpoch != "" && latest.Sync.DataEpoch != watermark.DataEpoch {
		return nil, 0
	}
	return &latest, latestSeq
}

func provenLocalQueue(restored, latest *State, sequence int64) map[string]int64 {
	if latest == nil {
		return nil
	}
	remote := map[string]bool{}
	for _, st := range []*State{restored, latest} {
		for _, receipt := range st.Sync.Receipts {
			// DeviceID identifies the target of a device-management command.
			// A Run or Work linked to any sync receipt needs a fresh review.
			if receipt.RunID != "" {
				remote[receipt.RunID] = true
			}
			if receipt.WorkID != "" {
				remote[receipt.WorkID] = true
			}
		}
	}
	verified := map[string]int64{}
	for i := range restored.Runs {
		r := &restored.Runs[i]
		if r.ID == "" || r.RequestID == "" || r.Status != "queued" || r.StartState != "not_started" ||
			r.AttemptEpoch != "" || r.StartedAt != "" || r.FinishedAt != "" || len(r.NativeIDs) != 0 ||
			r.RewindRunID != "" || r.RetryOf != "" || r.DingTalkReceipt != "" || remote[r.ID] || remote[r.ParentID] ||
			!reflect.DeepEqual(r, latest.Run(r.ID)) {
			continue
		}
		if !sameLocalQueuedContext(restored, latest, r, remote) {
			continue
		}
		verified[r.ID] = sequence
	}
	return verified
}

// A committed copy may have been started after the backup. Only the frozen
// local history can establish that this exact copy still had no start receipt.
func provenUnstartedHandoff(latest *State, handoff SyncHandoff) bool {
	if latest == nil || handoff.RecoveryReviewID != "" {
		return false
	}
	prior, exists := latest.Sync.Handoffs[handoff.ID]
	handoff.RemoteWorkspace = nil
	prior.RemoteWorkspace = nil
	return exists && prior.Started == nil && reflect.DeepEqual(handoff, prior)
}

func sameLocalQueuedContext(restored, latest *State, r *Run, remote map[string]bool) bool {
	bot := restored.Bot(r.BotID)
	conversation := restored.Conversation(r.ConversationID)
	if bot == nil || !reflect.DeepEqual(bot, latest.Bot(bot.ID)) || conversation == nil || conversation.Source != "" ||
		conversation.BotID != bot.ID || !reflect.DeepEqual(conversation, latest.Conversation(conversation.ID)) {
		return false
	}
	if r.WorkItemID == "" {
		return r.Role == "router" && r.Phase == "router" && r.Source == "user" && r.ParentID == ""
	}
	w := restored.WorkItem(r.WorkItemID)
	return r.Role == "worker" && r.Phase == "worker" && r.Source == "message" && w != nil && !remote[w.ID] &&
		w.BotID == r.BotID && w.ConversationID == r.ConversationID && w.Source == "message" && w.RoutineID == "" &&
		w.Status == "queued" && w.ConnectorPending == "" && len(w.RunIDs) == 1 && w.RunIDs[0] == r.ID &&
		w.ActiveRunID == r.ID && reflect.DeepEqual(w, latest.WorkItem(w.ID))
}

// RestoredQueueCount is shown to the local owner before releasing dispatch.
func (st *State) RestoredQueueCount() int {
	if st.EnvironmentHold == "" {
		return 0
	}
	count := 0
	for i := range st.Runs {
		r := &st.Runs[i]
		if r.Status == "queued" && r.RecoveryDispatch != nil && r.RecoveryDispatch.DataEpoch == st.Sync.DataEpoch {
			count++
		}
	}
	return count
}

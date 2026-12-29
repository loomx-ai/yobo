package dingtalkchannel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

// Execution applies run and work transitions inside the channel's receipt transaction.
// CommitInput forwards any submitted input while the engine still accepts it.
type Execution struct {
	CommitInput      func(event, conversationID, runID string, apply func(*state.State) (string, error)) error
	CanAppendInput   func(*state.Run, string, string, string) bool
	AppendInput      func(*state.State, *state.Run, chat.SendMessageInput, string, string) error
	ApprovalMode     func(bots.Bot) string
	ContinueWork     func(*state.State, *work.WorkItem, state.Run, string, string, string) state.Run
	SettleWork       func(*state.State, *work.WorkItem, string, string, string)
	SetState         func(*state.State, *state.Run, string, string, string, error)
	Status           func(string, string, string, string, error) error
	PresentQuestions func(*state.State, time.Time)
	Wake             func()
	RuntimePath      func() string
	ReplyText        func(string) string
}

func (s *Service) LockRun(r state.Run) (func(), error) {
	s.changeMu.Lock()
	st, _ := s.store.Snapshot()
	if !RunAllowed(&st, r) {
		s.changeMu.Unlock()
		return nil, errors.New("DingTalk access was revoked.")
	}
	return s.changeMu.Unlock, nil
}

func hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}
func marshal(value any) string       { raw, _ := json.Marshal(value); return string(raw) }
func instant(value string) time.Time { stamp, _ := time.Parse(time.RFC3339Nano, value); return stamp }
func truncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit]) + "... (truncated)"
	}
	return value
}

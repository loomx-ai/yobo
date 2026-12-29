package protocol

import (
	"errors"

	"yobo/server/internal/chat"
)

var ErrReset = errors.New("reset_required")

const (
	MaxReplayBytes     = 4 << 20
	MaxSendBufferBytes = 1 << 20
)

type EventPart struct {
	Index int    `json:"index"`
	Final bool   `json:"final"`
	Data  []byte `json:"data"`
}

type LiveRun struct {
	RunID        string              `json:"runId"`
	ParentID     string              `json:"parentId,omitempty"`
	Worker       bool                `json:"worker,omitempty"`
	AttemptEpoch string              `json:"attemptEpoch"`
	Text         string              `json:"text"`
	Position     chat.StreamPosition `json:"position"`
	Status       string              `json:"status"`
	Steps        []chat.ProgressStep `json:"steps,omitempty"`
	StartByte    int                 `json:"startByte"`
	FromByte     int                 `json:"fromByte"`
	ThroughByte  int                 `json:"throughByte"`
}

type LiveFrame struct {
	Scope        string    `json:"scope"`
	LiveRevision int64     `json:"liveRevision"`
	Runs         []LiveRun `json:"runs"`
}

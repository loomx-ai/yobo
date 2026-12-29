// Package engine owns runtime discovery and the native execution protocols.
// Callers provide per-execution tools and callbacks; shared processes, native
// sessions, model capabilities, and cancellation remain inside this module.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"
	"yobo/server/internal/telemetry"
)

// ErrExecutionUnknown means native completion or cancellation was not confirmed.
// Callers must hold conflicting resources until the environment is checked.
var ErrExecutionUnknown = errors.New("Native execution state is unknown")

type ToolSpec struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Schema      map[string]any `json:"inputSchema"`
}

// Input scopes tools, approvals, and output to one native session. Callbacks
// must honor their context; Execute waits for local tool calls before returning.
type Input struct {
	Usage                                          func(string, telemetry.Usage)
	Engine, Model, Instructions, Prompt, Directory string
	Context                                        string
	SessionTitle                                   string
	ReasoningEffort                                string
	ServiceTier                                    string
	ApprovalMode                                   string
	PublicUpdate                                   func(kind, text string)
	ImagePaths                                     []string
	InputSent                                      func(hasImages bool)
	Tools                                          []ToolSpec
	OutputSchema                                   map[string]any // When set, only the leading "reply" string streams to Progress.
	Call                                           func(context.Context, string, json.RawMessage) (string, error)
	Approve                                        func(context.Context, string, json.RawMessage) error
	Native                                         func(string)
	Progress                                       func(string)
	NativeEvent                                    func(string, json.RawMessage)
	generatedImage                                 func(object)
	avatar                                         bool
	Followups                                      <-chan Followup
	Seal                                           func() bool
	ChatCheckpoint                                 *ChatCheckpoint
	observation                                    bool
}

type ChatCheckpoint struct {
	ThreadID      string
	TurnID        string
	Rewind        bool
	ResumeContext string
	Save          func(threadID, turnID, reply string)
}

func (in Input) inputSent(hasImages bool) {
	if in.InputSent != nil {
		in.InputSent(hasImages)
	}
}

type ModelSelection struct {
	Model, ReasoningEffort, ServiceTier string
}

func (in Input) selection() ModelSelection {
	return ModelSelection{in.Model, in.ReasoningEffort, in.ServiceTier}
}

// Followup is user input for the current native session. Accepted records
// protocol admission, not task completion. Seal closes intake at a turn boundary.
type Followup struct {
	Prompt     string
	Context    string
	ImagePaths []string
	Selection  *ModelSelection // nil keeps the session's settings, empty fields select defaults.
	Accepted   func(error)
}

// A failed settings change belongs to this message. Keep the previous turn
// alive and don't silently submit the message to a different model.
func (update Followup) rejectSelection() {
	if update.Accepted != nil {
		update.Accepted(ErrModelUnavailable)
	}
}

// Host shares native connections while keeping executions isolated. Interactive
// Qoder runs use dedicated streaming processes to support priority input;
// interactive DeepSeek runs use the application's HTTP/WebSocket Remote API.
// A caller may run Execute and Models concurrently. Cancelling an execution
// does not close another execution's process; Close cancels the host and stops
// its shared processes. Callers must still await their active Execute calls.
type Host struct {
	ctx         context.Context
	cancel      context.CancelFunc
	dataDir     string
	runtimes    *RuntimeManager
	codexMu     sync.Mutex
	codexServer *codexServer
	acpMu       sync.Mutex
	acpServers  map[string]*acpServer
	// One lazily started OpenCode process serves stateless calls.
	opencodeMu         sync.Mutex
	opencodeShared     *opencodeProcess
	opencodeSharedInfo RuntimeInfo
	opencodeIdle       *time.Timer
	opencodeCleaned    bool
	opencodeProbeMu    sync.Mutex
	opencodeProbed     map[string]error
	// Identifies this instance's sessions in Yobo's OpenCode database.
	opencodeInstance string
	// Held for the instance's lifetime; its release is what marks the instance as exited.
	opencodeLockMu sync.Mutex
	opencodeLock   *os.File
	// Sessions whose removal failed and that the next process retries.
	opencodeOrphanMu sync.Mutex
	opencodeOrphans  map[string]struct{}
}

func New(ctx context.Context, dataDir string, runtimes *RuntimeManager) (*Host, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &Host{ctx: ctx, cancel: cancel, dataDir: dataDir, runtimes: runtimes, opencodeProbed: map[string]error{}, opencodeInstance: token(), opencodeOrphans: map[string]struct{}{}}, nil
}

func (h *Host) Execute(ctx context.Context, in Input) (string, error) {
	if in.ApprovalMode != "" && !ValidApprovalMode(in.ApprovalMode) {
		return "", errors.New("Invalid approval mode.")
	}
	info, err := h.runtimes.Get(in.Engine)
	if err != nil {
		return "", err
	}
	if cursorLocal(info) {
		return h.executeCursorLocal(ctx, info, in)
	}
	if _, ok := externalAgents[in.Engine]; ok {
		return h.executeACP(ctx, in.Engine, info, in)
	}
	switch in.Engine {
	case "opencode":
		return h.executeOpencode(ctx, info, in)
	case "deepseek":
		if in.Followups != nil {
			return h.deepseekRemote(ctx, info, in)
		}
		return h.executeACP(ctx, in.Engine, info, in)
	case "qoder":
		if in.Followups != nil {
			return h.qoderStream(ctx, info, in)
		}
		return h.executeACP(ctx, in.Engine, info, in)
	case "antigravity":
		return h.executeACP(ctx, in.Engine, info, in)
	default:
		return h.codex(ctx, info, in)
	}
}

func (h *Host) Close() {
	h.cancel()
	h.closeCodex()
	h.closeACP()
	h.closeOpencode()
}

func (h *Host) closeOpencode() {
	h.opencodeMu.Lock()
	defer h.opencodeMu.Unlock()
	if h.opencodeIdle != nil {
		h.opencodeIdle.Stop()
	}
	if p := h.opencodeShared; p != nil {
		p.stop()
		h.opencodeShared = nil
	}
	// Releasing the lock marks this instance as exited. The file stays so that
	// a later instance can also reclaim whatever this one could not remove.
	h.opencodeLockMu.Lock()
	if h.opencodeLock != nil {
		_ = h.opencodeLock.Close()
		h.opencodeLock = nil
	}
	h.opencodeLockMu.Unlock()
}

package chat

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A visible reply keeps its message identity and position when saved.
type StreamPosition struct {
	ID              string `json:"id"`
	Created         string `json:"created"`
	BeforeMessageID string `json:"beforeMessageId,omitempty"`
}

// ProgressStep is a short, public description of a live action. Raw tool input
// and output belong to the engine, not to the chat progress view.
type ProgressStep struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Status string `json:"status"`
}

type ReplyWindow struct {
	Text      string
	Position  StreamPosition
	StartByte int
}

type Replies struct {
	mu    sync.Mutex
	items map[string]*replyStream
}

type replyStream struct {
	text     strings.Builder
	start    int
	position StreamPosition
}

func (r *Replies) Append(runID, text string, position func() StreamPosition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.items == nil {
		r.items = make(map[string]*replyStream)
	}
	reply := r.items[runID]
	if reply == nil {
		reply = &replyStream{}
		r.items[runID] = reply
	}
	if reply.position.ID == "" && strings.TrimSpace(text) != "" {
		reply.position = position()
	}
	reply.text.WriteString(text)
}

func (reply *replyStream) window() ReplyWindow {
	text := reply.text.String()[reply.start:]
	start := max(0, len(text)-32000)
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return ReplyWindow{Text: text[start:], Position: reply.position, StartByte: start}
}

// Split saves visible segments in the same transaction as the new user message.
// The next chunk gets a new position only after the transaction succeeds.
func (r *Replies) Split(commit func(split func(runID string) (string, StreamPosition)) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var splits []*replyStream
	if err := commit(func(runID string) (string, StreamPosition) {
		reply := r.items[runID]
		if reply == nil || reply.position.ID == "" {
			return "", StreamPosition{}
		}
		splits = append(splits, reply)
		return strings.TrimSpace(reply.text.String()[reply.start:]), reply.position
	}); err != nil {
		return err
	}
	for _, reply := range splits {
		reply.start = reply.text.Len()
		reply.position = StreamPosition{}
	}
	return nil
}

// Final removes text already saved before a follow-up when the engine returns
// the whole reply or its last message, which can straddle the split.
func (r *Replies) Final(runID, text string) (string, StreamPosition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	reply := r.items[runID]
	if reply == nil {
		return text, StreamPosition{}
	}
	if reply.start == 0 {
		return text, reply.position
	}
	streamed := reply.text.String()
	tail := strings.TrimSpace(streamed[reply.start:])
	final := strings.TrimSpace(text)
	if strings.HasSuffix(final, tail) && strings.HasSuffix(strings.TrimSpace(streamed), final) {
		return tail, reply.position
	}
	if continuation, ok := strings.CutPrefix(final, strings.TrimSpace(streamed[:reply.start])); ok {
		return strings.TrimSpace(continuation), reply.position
	}
	return text, reply.position
}

func (r *Replies) Text(runID string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reply := r.items[runID]; reply != nil {
		return reply.window().Text
	}
	return ""
}

func (r *Replies) Position(runID string) StreamPosition {
	r.mu.Lock()
	defer r.mu.Unlock()
	if reply := r.items[runID]; reply != nil {
		return reply.position
	}
	return StreamPosition{}
}

func (r *Replies) Clear(runID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, runID)
}

// capture reads persisted messages before a reply can move from the live view
// to the persisted view. The caller never owns the reply lock.
func (r *Replies) Snapshot(capture func()) (map[string]string, map[string]StreamPosition) {
	windows := r.SnapshotWindows(capture)
	texts := make(map[string]string, len(windows))
	positions := make(map[string]StreamPosition, len(windows))
	for id, reply := range windows {
		texts[id] = reply.Text
		if reply.Position.ID != "" {
			positions[id] = reply.Position
		}
	}
	return texts, positions
}

func (r *Replies) SnapshotWindows(capture func()) map[string]ReplyWindow {
	r.mu.Lock()
	defer r.mu.Unlock()
	capture()
	windows := make(map[string]ReplyWindow, len(r.items))
	for id, reply := range r.items {
		windows[id] = reply.window()
	}
	return windows
}

func ReplyInsertIndex(messages []Message, conversation, created string) int {
	start, _ := time.Parse(time.RFC3339Nano, created)
	for i, message := range messages {
		if message.ConversationID != conversation {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, message.Created)
		if at.After(start) {
			return i
		}
	}
	return len(messages)
}

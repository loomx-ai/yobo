package eventsource

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

type Config struct {
	Kind, Profile, Scope string
	Types                []string
}

type Event struct {
	Payload        json.RawMessage `json:"-"`
	ID             string          `json:"id"`
	Type           string          `json:"type,omitempty"`
	ObjectID       string          `json:"objectId,omitempty"`
	MessageID      string          `json:"messageId,omitempty"`
	ConversationID string          `json:"conversationId,omitempty"`
	SenderID       string          `json:"senderId,omitempty"`
	Text           string          `json:"text"`
	CreatedAt      time.Time       `json:"createdAt"`
	Group          bool            `json:"group,omitempty"`
}

// RetryError communicates a provider's retry budget and minimum delay.
type RetryError struct {
	Message               string
	Delay                 time.Duration
	MaxAdditionalAttempts int
}

func (e *RetryError) Error() string { return e.Message }

type Adapter interface {
	// Run owns one attachment. It reports connection changes before emitting events.
	// Both callbacks run in order and finish before Run returns.
	Run(ctx context.Context, config Config, connection func(bool), emit func(Event) error) error
}

func ValidID(id string) bool {
	return id != "" && len(id) <= 512 && !strings.ContainsFunc(id, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

func validEvent(e Event) bool {
	return ValidID(e.ID) && strings.TrimSpace(e.Text) != "" && len(e.Text) <= 16<<10 && !e.CreatedAt.IsZero() &&
		(e.MessageID == "" || ValidID(e.MessageID)) && (e.ConversationID == "" || ValidID(e.ConversationID)) && (e.SenderID == "" || ValidID(e.SenderID))
}

type boundedOutput struct {
	buffer bytes.Buffer
	limit  int
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buffer.Len()+len(p) > b.limit {
		return 0, errors.New("event source command exceeded its output limit")
	}
	return b.buffer.Write(p)
}

func readCLIJSON(ctx context.Context, command []string, result any) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.WaitDelay = time.Second
	output := boundedOutput{limit: 1 << 20}
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		return err
	}
	return json.Unmarshal(output.buffer.Bytes(), result)
}

package dingtalk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"yobo/server/internal/eventsource"
)

const (
	Direct          = "user_im_message_receive_o2o_all"
	Mention         = "user_im_message_receive_at"
	ApprovalCreated = "user_oa_approval_task_created"
)

// Command identifies the listener's local CLI and account for an Agent that
// needs them. The Agent decides what to run under the Bot's permissions.
func (a *App) Command(profile string) []string {
	if a == nil || !ValidProfile(profile) {
		return nil
	}
	if binary := a.binary(); binary != "" {
		return []string{binary, "--profile=" + profile}
	}
	return nil
}

func (a *App) Run(ctx context.Context, cfg eventsource.Config, connection func(bool), emit func(eventsource.Event) error) error {
	command := a.Command(cfg.Profile)
	if len(command) == 0 {
		return &eventsource.RetryError{Message: "Connect a DingTalk account on this device."}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if !validTypes(cfg.Types) {
		return &eventsource.RetryError{Message: "Choose supported DingTalk event types."}
	}
	args := append(command[1:], "event", "consume")
	args = append(args, cfg.Types...)
	cmd := exec.CommandContext(ctx, command[0], append(args, "--flatten", "--format=ndjson")...)
	readyPrefix := "[event] ready event_count=" + strconv.Itoa(len(cfg.Types)) + " "
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	cmd.Cancel = stdin.Close
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return &eventsource.RetryError{Message: "DWS could not start on this device."}
	}
	_ = writer.Close()
	defer func() {
		cancel()
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	lines := make(chan string, 1)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 4096), 128<<10)
		for scanner.Scan() {
			select {
			case lines <- strings.TrimSpace(scanner.Text()):
			case <-ctx.Done():
				return
			}
		}
		if scanner.Err() != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
	}()
	startup := time.NewTimer(45 * time.Second)
	defer startup.Stop()
	deadline := startup.C
	ready, online, connected := false, false, false
	retry := &eventsource.RetryError{Message: "DWS did not establish a live event connection.", MaxAdditionalAttempts: 1}
	var errorJSON strings.Builder
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline:
			return retry
		case line, ok := <-lines:
			if !ok || strings.HasPrefix(line, "[event] subscription stopped ") {
				if connected {
					return errors.New("The DingTalk event connection closed.")
				}
				return retry
			}
			if strings.HasPrefix(line, readyPrefix) {
				ready = true
				continue
			}
			if raw, found := strings.CutPrefix(line, "[event] transport "); found && ready {
				var transport struct {
					State    string
					Observed bool
				}
				if json.Unmarshal([]byte(raw), &transport) == nil && transport.Observed {
					live := transport.State == "connected" || transport.State == "idle"
					if live != online {
						connection(live)
						online = live
					}
					if live {
						connected, deadline = true, nil
					}
				}
				continue
			}
			if !online {
				if errorJSON.Len()+len(line) > 16<<10 {
					errorJSON.Reset()
				}
				if len(line) <= 16<<10 && (strings.HasPrefix(line, "{") || errorJSON.Len() != 0) {
					errorJSON.WriteString(line)
					if readRetry(errorJSON.String(), retry) {
						errorJSON.Reset()
					}
				}
				continue
			}
			if event, valid := decodeEvent(line, cfg.Profile); valid {
				if err := emit(event); err != nil {
					return err
				}
			}
		}
	}
}

func readRetry(line string, retry *eventsource.RetryError) bool {
	var response struct {
		Error struct {
			Retryable *bool
			NextAt    time.Time `json:"next_retry_at"`
			Seconds   int64     `json:"retry_after_seconds"`
		}
	}
	if err := json.Unmarshal([]byte(line), &response); err != nil {
		return false
	}
	if canRetry := response.Error.Retryable; canRetry != nil {
		retry.MaxAdditionalAttempts = 0
		if *canRetry {
			retry.MaxAdditionalAttempts = 2
		}
	}
	retry.Delay = max(retry.Delay, time.Until(response.Error.NextAt), time.Duration(min(response.Error.Seconds, 86400))*time.Second)
	return true
}

func decodeEvent(line, profile string) (eventsource.Event, bool) {
	var raw struct {
		Type           string
		EventID        string `json:"event_id"`
		MessageID      string `json:"message_id"`
		ConversationID string `json:"conversation_id"`
		SenderID       string `json:"sender_open_dingtalk_id"`
		CorpID         string `json:"corp_id"`
		Instance       string `json:"process_instance_id"`
		Content        string
		Title          string
		EventTime      int64 `json:"event_time"`
		Timestamp      int64
	}
	if len(line) > 128<<10 || json.Unmarshal([]byte(line), &raw) != nil || !eventsource.ValidID(raw.EventID) {
		return eventsource.Event{}, false
	}
	ms := raw.EventTime
	if ms == 0 {
		ms = raw.Timestamp
	}
	if ms <= 0 {
		return eventsource.Event{}, false
	}
	e := eventsource.Event{ID: raw.EventID, Type: raw.Type, CreatedAt: time.UnixMilli(ms)}
	switch raw.Type {
	case ApprovalCreated:
		corp, _, _ := strings.Cut(profile, ":")
		if raw.CorpID != "" && raw.CorpID != corp || !eventsource.ValidID(raw.Instance) {
			return eventsource.Event{}, false
		}
		e.ObjectID, e.Text = raw.Instance, raw.Title
	case Direct, Mention:
		if !eventsource.ValidID(raw.MessageID) || !eventsource.ValidID(raw.ConversationID) || !eventsource.ValidID(raw.SenderID) {
			return eventsource.Event{}, false
		}
		e.MessageID, e.ConversationID, e.SenderID, e.Text, e.Group = raw.MessageID, raw.ConversationID, raw.SenderID, raw.Content, raw.Type == Mention
	default:
		return eventsource.Event{}, false
	}
	// Pass the event fields through unchanged, including card content, quotes,
	// forwarded messages and task IDs. Omit local subscription metadata.
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(line), &fields) != nil {
		return eventsource.Event{}, false
	}
	delete(fields, "subscribe_id")
	e.Payload, _ = json.Marshal(fields)
	return e, true
}

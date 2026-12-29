package state

import (
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/routines"
)

type MonitoredMessage struct {
	ID         string              `json:"id"`
	RoutineID  string              `json:"routineId"`
	ReceivedAt string              `json:"receivedAt"`
	Kind       string              `json:"kind"`
	Message    *dingevents.Message `json:"message,omitempty"`
}

type MonitoredMessagePage struct {
	Messages []MonitoredMessage `json:"messages"`
	Before   string             `json:"before,omitempty"`
}

// Release the execution payload even if a message has no displayable text.
// The root state is rewritten on every transaction, so bound the additional
// retained text per task, newest first. Never evict deduplication metadata.
func (st *State) ReleaseEventPayload(o *routines.RoutineOccurrence) {
	e := o.Event
	if e.Trigger.Kind == routines.EventDingTalkKind && len(e.Payload) > 0 {
		e.Message = dingevents.DisplayMessage(e.Payload)
		remaining := 1 << 20
		for i := len(st.Occurrences) - 1; i >= 0; i-- {
			old := &st.Occurrences[i]
			if old.RoutineID != o.RoutineID || old.Event == nil || old.Event.Message == nil {
				continue
			}
			remaining -= old.Event.Message.Size()
			if remaining < 0 {
				old.Event.Message = nil
			}
		}
	}
	e.Payload = nil
}

// MonitoredMessages reads accepted events in receipt order. An occurrence ID
// stays a stable cursor when new messages arrive between pages.
func (st *State) MonitoredMessages(conversation, routineID, before string) MonitoredMessagePage {
	page := MonitoredMessagePage{Messages: []MonitoredMessage{}}
	c := st.Conversation(conversation)
	if c == nil || c.Source != "" || st.Bot(c.BotID) == nil {
		return page
	}
	profiles := make(map[string]string)
	for _, r := range st.Routines {
		t := r.EventTrigger
		if !r.Deleted && r.ConversationID == conversation && r.BotID == c.BotID && (routineID == "" || r.ID == routineID) &&
			t != nil && t.Kind == routines.EventDingTalkKind && t.DeviceID == st.Sync.EnvironmentID && t.Profile != "" {
			profiles[r.ID] = t.Profile
		}
	}
	budget := 512 << 10
	for i := len(st.Occurrences) - 1; i >= 0; i-- {
		o := &st.Occurrences[i]
		profile, ok := profiles[o.RoutineID]
		e := o.Event
		if !ok || e == nil || e.Trigger.Kind != routines.EventDingTalkKind ||
			e.Trigger.DeviceID != st.Sync.EnvironmentID || e.Trigger.Profile != profile {
			continue
		}
		if before != "" {
			if o.ID == before {
				before = ""
			}
			continue
		}
		if len(page.Messages) == 30 || budget <= 0 {
			page.Before = page.Messages[len(page.Messages)-1].ID
			break
		}
		kind := "direct"
		if e.Group {
			kind = "mention"
		} else if e.MessageID == "" {
			kind = "approval"
		}
		message := e.Message
		if message == nil {
			message = dingevents.DisplayMessage(e.Payload)
		}
		if message != nil {
			budget -= message.Size()
		}
		page.Messages = append(page.Messages, MonitoredMessage{
			ID: o.ID, RoutineID: o.RoutineID, ReceivedAt: o.ObservedAt, Kind: kind, Message: message,
		})
	}
	return page
}

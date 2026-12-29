package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	model "yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
)

const pageSize = 30

type Service struct {
	store *state.Store
	infer func(context.Context, engine.Input) (string, error)
	now   func() time.Time
}

func New(store *state.Store, infer func(context.Context, engine.Input) (string, error)) *Service {
	return &Service{store: store, infer: infer, now: time.Now}
}

func (a *Service) View(offset int) model.View {
	st, _ := a.store.Snapshot()
	items := slices.Clone(st.Assistant.Items)
	slices.SortStableFunc(items, func(a, b model.FollowUp) int { return b.Updated.Compare(a.Updated) })
	offset = min(max(0, offset), len(items))
	end := min(offset+pageSize, len(items))
	view := model.View{Settings: st.Assistant.Settings, Items: make([]model.Item, 0, end-offset)}
	view.Preferences = st.Assistant.Preferences
	for _, item := range items[offset:end] {
		entry := item.Item
		if n := st.Assistant.Notice(entry.NoticeID); n != nil {
			entry.SystemDelivery = n.System
			_, entry.DingTalkDelivery = dingtalkchannel.AssistantDingTalkDelivery(&st, n.ID)
			if m := st.Message(n.MessageID); m != nil {
				entry.Unread = m.Unread
			}
		}
		view.Items = append(view.Items, entry)
	}
	if end < len(items) {
		view.NextOffset = end
	}
	return view
}

func (a *Service) Command(p model.Command) (model.Result, error) {
	return a.command(p, "")
}

// FollowUp is only exposed to the live personal assistant Router turn.
func (a *Service) FollowUp(runID string, p model.Command) (model.Result, error) {
	p.Action = "follow_up"
	return a.command(p, runID)
}

func (a *Service) command(p model.Command, runID string) (model.Result, error) {
	var result model.Result
	now := a.now().UTC()
	raw, _ := json.Marshal(p)
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if len(p.RequestID) > 100 || (p.Action == "follow_up" || p.Action == "snooze") && p.RequestID == "" {
		return result, errors.New("A valid request ID is required.")
	}
	if p.Action == "claim_system" && p.RequestID == "" {
		st, _ := a.store.ReadOnly()
		if st.Assistant.BotID != "" && st.Bot(st.Assistant.BotID) != nil && claimableNotice(&st, p.ReminderID, now) == nil {
			result.Settings = st.Assistant.Settings
			result.Settings.SyncScopes = slices.Clone(result.Settings.SyncScopes)
			return result, nil
		}
	}
	err := a.store.Update("assistant."+p.Action, "", runID, func(st *state.State) error {
		s := &st.Assistant
		if s.BotID == "" || st.Bot(s.BotID) == nil {
			return errors.New("The personal assistant is unavailable.")
		}
		key := runID + ":" + p.RequestID
		if prior, ok := s.Receipts[key]; p.RequestID != "" && ok {
			if digest != prior.Digest {
				return errors.New("This request ID is already in use.")
			}
			result = prior.Result
			result.Settings = s.Settings
			return nil
		}
		if err := applyCommand(st, p, runID, now, &result); err != nil {
			return err
		}
		result.Settings = s.Settings
		if p.RequestID != "" {
			if s.Receipts == nil {
				s.Receipts = make(map[string]model.Receipt)
			}
			s.Receipts[key] = model.Receipt{Digest: digest, Result: result, Created: now}
		}
		return nil
	})
	return result, err
}

func applyCommand(st *state.State, p model.Command, runID string, now time.Time, result *model.Result) error {
	s := &st.Assistant
	switch p.Action {
	case "introduce":
		if s.Enabled && !s.Introduced {
			if p.TimeZone != "" {
				if _, err := location(p.TimeZone); err != nil {
					return err
				}
				s.TimeZone = p.TimeZone
			}
			s.Introduced = true
			if cutoff := now.AddDate(0, 0, -7); s.CursorTime.Before(cutoff) {
				s.CursorTime = cutoff
			}
			s.Generation++
		}
	case "settings":
		return setSettings(s, p, now)
	case "clear":
		// Preserve published messages and the daily ledger of past sends.
		s.Items, s.Receipts = nil, nil
		s.Preferences = nil
		if s.SeenReleases == nil {
			s.SeenReleases = map[string]time.Time{}
		}
		for _, release := range newReleases(st, now) {
			s.SeenReleases[release.Key] = now
		}
		s.Cursor, s.CursorTime = "", now
		s.ClearedAt = now
		s.Generation++
	case "follow_up":
		item, err := register(st, p, runID, now)
		result.Item = item
		return err
	case "save_preference":
		evidence := ""
		if p.PreferenceID == "" && p.ReminderID != "" {
			_, item := st.CurrentAssistantNotice(p.ReminderID, now)
			if item == nil {
				return errors.New("This reminder has changed or is no longer active.")
			}
			evidence = item.EvidenceMessageID
		}
		return st.SaveAssistantPreference(p.PreferenceID, p.Preference, evidence)
	case "remove_preference":
		s.Preferences = slices.DeleteFunc(s.Preferences, func(pref model.Preference) bool { return pref.ID == p.PreferenceID })
		s.Generation++
	case "done", "ignore", "snooze":
		item := s.Item(p.ItemID)
		if p.ReminderID != "" {
			_, item = st.CurrentAssistantNotice(p.ReminderID, now)
			if item == nil && p.Action != "snooze" {
				if notice := s.Notice(p.ReminderID); notice != nil {
					if i := s.Item(notice.ItemID); i != nil && i.NoticeID == notice.ID && i.Status == model.Snoozed {
						item = i
					}
				}
			}
		}
		if item == nil || !item.Actionable() {
			return errors.New("This reminder has changed or is no longer active.")
		}
		switch p.Action {
		case "done":
			item.Close(model.Done, "", now)
		case "ignore":
			item.Close(model.Ignored, "", now)
		case "snooze":
			if !s.Enabled {
				return errors.New("Turn on proactive reminders before scheduling a follow-up.")
			}
			check, err := parseTime(p.CheckAt)
			if err != nil {
				return err
			}
			if err := reserve(s, item, check, item.ExpiresAt, now); err != nil {
				return err
			}
			item.Status, item.Updated, item.Reason = model.Snoozed, now, ""
			item.Version++
		}
		result.Item = &item.Item
	case "claim_system":
		if notice := claimableNotice(st, p.ReminderID, now); notice != nil {
			notice.System = "claimed"
			result.Claimed, result.ReminderID, result.MessageID = true, notice.ID, notice.MessageID
			result.BotID, result.ConversationID = s.BotID, st.Message(notice.MessageID).ConversationID
		}
	case "system_result":
		if p.Outcome != "requested" && p.Outcome != "failed" && p.Outcome != "skipped" {
			return errors.New("Invalid system notification result.")
		}
		if n := s.Notice(p.ReminderID); n != nil && n.System == "claimed" {
			n.System = p.Outcome
		}
	default:
		return errors.New("Unknown proactive reminder command.")
	}
	return nil
}

func claimableNotice(st *state.State, id string, now time.Time) *model.Notice {
	s := &st.Assistant
	if !s.Enabled || !s.SystemNotifications {
		return nil
	}
	for i := len(s.Notices) - 1; i >= 0; i-- {
		n := &s.Notices[i]
		if n.System != "" || !s.CanSignal(*n, now) || id != "" && n.ID != id {
			continue
		}
		_, item := st.CurrentAssistantNotice(n.ID, now)
		m := st.Message(n.MessageID)
		if item != nil && item.Status == model.Notified && m != nil && m.Unread && !inQuiet(s.Settings, now) && !dingtalkchannel.AssistantUsesDingTalk(st, n.ID, now) {
			return n
		}
	}
	return nil
}

func setSettings(s *model.State, p model.Command, now time.Time) error {
	old := s.Settings
	if p.Enabled != nil {
		s.Enabled = *p.Enabled
	}
	if p.SystemNotifications != nil {
		s.SystemNotifications = *p.SystemNotifications
	}
	if p.TimeZone != "" {
		if _, err := location(p.TimeZone); err != nil {
			return err
		}
		s.TimeZone = p.TimeZone
	}
	if p.QuietStart != "" {
		if _, _, err := clock(p.QuietStart); err != nil {
			return err
		}
		s.QuietStart = p.QuietStart
	}
	if p.QuietEnd != "" {
		if _, _, err := clock(p.QuietEnd); err != nil {
			return err
		}
		s.QuietEnd = p.QuietEnd
	}
	if old.Enabled != s.Enabled || old.SystemNotifications != s.SystemNotifications || old.TimeZone != s.TimeZone || old.QuietStart != s.QuietStart || old.QuietEnd != s.QuietEnd {
		s.Generation++
	}
	if old.Enabled && !s.Enabled {
		s.Disable(now)
	}
	if !old.Enabled && s.Enabled {
		s.Cursor, s.CursorTime = "", now
	}
	if old.TimeZone != s.TimeZone {
		for i := range s.Items {
			item := &s.Items[i]
			if item.ReservedDay != "" {
				item.ReservedDay = day(s.Settings, item.CheckAt)
			}
		}
	}
	return nil
}

func location(name string) (*time.Location, error) {
	if name == "" || name == "Local" || len(name) > 80 {
		return nil, errors.New("Choose a valid IANA time zone.")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, errors.New("Choose a valid IANA time zone.")
	}
	return loc, nil
}

func day(s model.Settings, t time.Time) string {
	loc, err := location(s.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	return t.In(loc).Format(time.DateOnly)
}

func clock(s string) (int, int, error) {
	if len(s) == 5 && s[2] == ':' {
		h, e1 := strconv.Atoi(s[:2])
		m, e2 := strconv.Atoi(s[3:])
		if e1 == nil && e2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60 && s == fmt.Sprintf("%02d:%02d", h, m) {
			return h, m, nil
		}
	}
	return 0, 0, errors.New("Use hours and minutes in HH:MM format.")
}

func inQuiet(s model.Settings, instant time.Time) bool {
	return s.InQuietHours(instant)
}

func availableAt(s model.Settings, from, expires time.Time) time.Time {
	// Search real elapsed minutes so skipped or repeated wall times work across DST.
	for t := from; t.Before(expires) && t.Sub(from) <= 26*time.Hour; t = t.Truncate(time.Minute).Add(time.Minute) {
		if !inQuiet(s, t) {
			return t
		}
	}
	return time.Time{}
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || t.IsZero() {
		return time.Time{}, errors.New("Choose a date and time with an explicit time zone.")
	}
	return t.UTC(), nil
}

func used(s *model.State, date, except string, reserve bool) int {
	count := 0
	for _, n := range s.Notices {
		if day(s.Settings, n.Published) == date {
			count++
		}
	}
	if reserve {
		for _, i := range s.Items {
			if i.ID != except && i.Pending() && i.ReservedDay == date {
				count++
			}
		}
	}
	return count
}

func reserve(s *model.State, item *model.FollowUp, check, expires, now time.Time) error {
	if check.Before(now) || !check.Before(expires) {
		return errors.New("Choose a future time before this reminder expires.")
	}
	slot := availableAt(s.Settings, check, expires)
	if slot.IsZero() {
		return errors.New("Quiet hours cover the remaining time. Choose an earlier time outside quiet hours.")
	}
	date := day(s.Settings, slot)
	if used(s, date, item.ID, true) >= 2 {
		return errors.New("That date has no reminder slots left. Choose another date before the deadline.")
	}
	item.CheckAt, item.ExpiresAt, item.ReservedDay = slot, expires, date
	return nil
}

func register(st *state.State, p model.Command, runID string, now time.Time) (*model.Item, error) {
	s := &st.Assistant
	if !s.Enabled || !s.Introduced {
		return nil, errors.New("Turn on proactive reminders before scheduling a follow-up.")
	}
	var evidence *chat.Message
	if runID != "" {
		r := st.Run(runID)
		c := st.MainConversation(s.BotID)
		if r == nil || c == nil || r.ConversationID != c.ID || r.BotID != s.BotID || r.Source != "user" || r.Role != "router" || r.Status != "running" {
			return nil, errors.New("Follow-up scheduling requires a current request in the assistant conversation.")
		}
		for i := len(st.Messages) - 1; i >= 0; i-- {
			m := &st.Messages[i]
			if m.RunID == runID && st.AssistantEvidence(m.ID) != nil {
				evidence = m
				break
			}
		}
	} else {
		evidence = st.AssistantEvidence(p.EvidenceMessageID)
	}
	main := st.MainConversation(s.BotID)
	if evidence == nil || main == nil || evidence.ConversationID != main.ID || evidence.Quote != nil || runID != "" && (len(evidence.Files) > 0 || !model.IsFollowUpRequest(evidence.Text)) {
		return nil, errors.New("A direct user message is required to schedule this follow-up.")
	}
	check, err := parseTime(p.CheckAt)
	if err != nil {
		return nil, err
	}
	expires, err := parseTime(p.ExpiresAt)
	if err != nil {
		return nil, err
	}
	title := clip(evidence.Text, 160)
	if p.WorkID != "" {
		w := st.WorkItem(p.WorkID)
		if w == nil || w.BotID != s.BotID || w.ConversationID != evidence.ConversationID {
			return nil, errors.New("This work is outside the assistant conversation.")
		}
		title = clip(w.Goal, 160)
	}
	for _, v := range s.Items {
		if v.EvidenceMessageID == evidence.ID && v.WorkID == p.WorkID && v.Actionable() {
			return nil, errors.New("This request already has a follow-up.")
		}
	}
	item := model.FollowUp{Item: model.Item{ID: state.ID(), Title: title, Status: model.Waiting}, Version: 1, EvidenceMessageID: evidence.ID, WorkID: p.WorkID, Updated: now}
	if err := reserve(s, &item, check, expires, now); err != nil {
		return nil, err
	}
	s.Items = append(s.Items, item)
	return &item.Item, nil
}

func FollowUpFailure(locale string) string {
	return productcopy.Text(locale, "The follow-up could not be saved. Check proactive reminders and choose a time before the deadline.")
}

func clip(s string, limit int) string {
	r := []rune(s)
	return string(r[:min(limit, len(r))])
}

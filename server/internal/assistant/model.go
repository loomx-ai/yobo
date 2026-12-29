package assistant

import (
	"slices"
	"strconv"
	"time"
)

type Settings struct {
	BotID               string   `json:"botId"`
	Enabled             bool     `json:"enabled"`
	Introduced          bool     `json:"introduced"`
	SystemNotifications bool     `json:"systemNotifications"`
	TimeZone            string   `json:"timeZone"`
	QuietStart          string   `json:"quietStart"`
	QuietEnd            string   `json:"quietEnd"`
	ObservationStatus   string   `json:"observationStatus,omitempty"`
	SyncEnabled         bool     `json:"syncEnabled,omitempty"`
	SyncStatus          string   `json:"syncStatus,omitempty"`
	SyncScopes          []string `json:"syncScopes,omitempty"`
}

type Status string

func (s Settings) InQuietHours(at time.Time) bool {
	loc := time.Local
	if s.TimeZone != "" && s.TimeZone != "Local" {
		if configured, err := time.LoadLocation(s.TimeZone); err == nil {
			loc = configured
		}
	}
	minute := func(value string) int {
		if len(value) != 5 {
			return 0
		}
		hour, _ := strconv.Atoi(value[:2])
		minute, _ := strconv.Atoi(value[3:])
		return hour*60 + minute
	}
	local := at.In(loc)
	current, start, end := local.Hour()*60+local.Minute(), minute(s.QuietStart), minute(s.QuietEnd)
	if start > end {
		return current >= start || current < end
	}
	return current >= start && current < end
}

const (
	Waiting    Status = "waiting"
	Notified   Status = "notified"
	Snoozed    Status = "snoozed"
	Done       Status = "done"
	Ignored    Status = "ignored"
	Cancelled  Status = "cancelled"
	Expired    Status = "expired"
	Suggestion Status = "suggestion"
)

type Item struct {
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Status           Status    `json:"status"`
	CheckAt          time.Time `json:"checkAt"`
	ExpiresAt        time.Time `json:"expiresAt"`
	NoticeID         string    `json:"noticeId,omitempty"`
	Reason           string    `json:"reason,omitempty"`
	SystemDelivery   string    `json:"systemDelivery,omitempty"`
	DingTalkDelivery string    `json:"dingTalkDelivery,omitempty"`
	Unread           bool      `json:"unread,omitempty"`
}

type FollowUp struct {
	Item
	Version           int              `json:"version"`
	EvidenceMessageID string           `json:"evidenceMessageId"`
	WorkID            string           `json:"workId,omitempty"`
	ReservedDay       string           `json:"reservedDay,omitempty"`
	Updated           time.Time        `json:"updated"`
	Release           *ReleaseEvidence `json:"release,omitempty"`
}

type Notice struct {
	ID            string    `json:"id"`
	ItemID        string    `json:"itemId"`
	Version       int       `json:"version"`
	MessageID     string    `json:"messageId"`
	Published     time.Time `json:"published"`
	System        string    `json:"system,omitempty"`
	RunID         string    `json:"runId,omitempty"`
	DeliveryEpoch int64     `json:"deliveryEpoch,omitempty"`
	SyncKey       string    `json:"syncKey,omitempty"`
}

func (n Notice) DeliveryKey() string {
	if n.SyncKey != "" {
		return n.SyncKey
	}
	return n.ID
}

type View struct {
	Settings                   Settings             `json:"settings"`
	Items                      []Item               `json:"items"`
	NextOffset                 int                  `json:"nextOffset,omitempty"`
	Sources                    []SourceView         `json:"sources,omitempty"`
	DingTalkTarget             *DingTalkTargetView  `json:"dingTalkTarget,omitempty"`
	DingTalkTargets            []DingTalkTargetView `json:"dingTalkTargets,omitempty"`
	DingTalkObservation        *DingTalkTargetView  `json:"dingTalkObservation,omitempty"`
	DingTalkObservationTargets []DingTalkTargetView `json:"dingTalkObservationTargets,omitempty"`
	Preferences                []Preference         `json:"preferences,omitempty"`
}

type Command struct {
	Action              string   `json:"action"`
	RequestID           string   `json:"requestId,omitempty"`
	Enabled             *bool    `json:"enabled,omitempty"`
	SystemNotifications *bool    `json:"systemNotifications,omitempty"`
	TimeZone            string   `json:"timeZone,omitempty"`
	QuietStart          string   `json:"quietStart,omitempty"`
	QuietEnd            string   `json:"quietEnd,omitempty"`
	ReminderID          string   `json:"reminderId,omitempty"`
	ItemID              string   `json:"itemId,omitempty"`
	WorkID              string   `json:"workId,omitempty"`
	EvidenceMessageID   string   `json:"evidenceMessageId,omitempty"`
	CheckAt             string   `json:"checkAt,omitempty"`
	ExpiresAt           string   `json:"expiresAt,omitempty"`
	Outcome             string   `json:"outcome,omitempty"`
	ConnectionID        string   `json:"connectionId,omitempty"`
	Repository          string   `json:"repository,omitempty"`
	SourceID            string   `json:"sourceId,omitempty"`
	DingTalkAccountID   string   `json:"dingTalkAccountId,omitempty"`
	DingTalkReceiptID   string   `json:"dingTalkReceiptId,omitempty"`
	PreferenceID        string   `json:"preferenceId,omitempty"`
	Preference          string   `json:"preference,omitempty"`
	SyncScopes          []string `json:"syncScopes,omitempty"`
}

type Result struct {
	Settings       Settings `json:"settings"`
	Item           *Item    `json:"item,omitempty"`
	Claimed        bool     `json:"claimed,omitempty"`
	ReminderID     string   `json:"reminderId,omitempty"`
	MessageID      string   `json:"messageId,omitempty"`
	BotID          string   `json:"botId,omitempty"`
	ConversationID string   `json:"conversationId,omitempty"`
}

type Receipt struct {
	Digest  string    `json:"digest"`
	Result  Result    `json:"result"`
	Created time.Time `json:"created"`
}

type Preference struct {
	ID                string `json:"id"`
	Text              string `json:"text"`
	EvidenceMessageID string `json:"evidenceMessageId,omitempty"`
	Confirmed         bool   `json:"confirmed"`
}

type State struct {
	Settings
	Generation          uint64               `json:"generation"`
	ChatRevision        uint64               `json:"chatRevision"`
	Cursor              string               `json:"cursor,omitempty"`
	CursorTime          time.Time            `json:"cursorTime"`
	ClearedAt           time.Time            `json:"clearedAt"`
	AttemptedAt         time.Time            `json:"attemptedAt"`
	Attempts            []time.Time          `json:"attempts,omitempty"`
	Items               []FollowUp           `json:"items,omitempty"`
	Notices             []Notice             `json:"notices,omitempty"`
	Receipts            map[string]Receipt   `json:"receipts,omitempty"`
	Sources             []GitHubSource       `json:"sources,omitempty"`
	SourceOwner         string               `json:"sourceOwner,omitempty"`
	SeenReleases        map[string]time.Time `json:"seenReleases,omitempty"`
	DingTalkTarget      *DingTalkTarget      `json:"dingTalkTarget,omitempty"`
	DingTalkObservation *DingTalkTarget      `json:"dingTalkObservation,omitempty"`
	Preferences         []Preference         `json:"preferences,omitempty"`
	SyncOwner           string               `json:"syncOwner,omitempty"`
	LeaseEpoch          int64                `json:"leaseEpoch,omitempty"`
	LeaseUntil          time.Time            `json:"leaseUntil"`
	SyncedPreferences   *QuietHours          `json:"syncedPreferences,omitempty"`
	SyncedItems         []SyncedItem         `json:"syncedItems,omitempty"`
}

func (s State) Processing(at time.Time) bool {
	return s.Enabled && s.Introduced && (!s.SyncEnabled || s.SyncOwner != "" && s.SyncOwner == s.SourceOwner && s.LeaseEpoch > 0 && at.Before(s.LeaseUntil))
}

func (s State) CanSignal(notice Notice, at time.Time) bool {
	return s.Processing(at) && (!s.SyncEnabled || notice.DeliveryEpoch == s.LeaseEpoch)
}

func (s State) ReleaseRemindersMuted() bool {
	return slices.ContainsFunc(s.Preferences, func(pref Preference) bool {
		return pref.Confirmed && pref.EvidenceMessageID == "" && MutesReleaseReminders(pref.Text)
	})
}

func (s *State) Item(id string) *FollowUp {
	for i := range s.Items {
		if s.Items[i].ID == id {
			return &s.Items[i]
		}
	}
	return nil
}

func (s *State) Notice(id string) *Notice {
	for i := range s.Notices {
		if s.Notices[i].ID == id {
			return &s.Notices[i]
		}
	}
	return nil
}

func (s *State) Disable(now time.Time) {
	for i := range s.Items {
		if item := &s.Items[i]; item.Actionable() {
			item.Close(Cancelled, "Proactive reminders were turned off.", now)
		}
	}
	s.Enabled, s.ObservationStatus, s.Cursor, s.CursorTime = false, "", "", now
	s.Generation++
}

func (i *FollowUp) Close(status Status, reason string, now time.Time) {
	i.Status, i.Reason, i.Updated, i.ReservedDay = status, reason, now, ""
	i.Version++
}

func (i FollowUp) Pending() bool { return i.Status == Waiting || i.Status == Snoozed }

func (i FollowUp) Actionable() bool {
	return i.Pending() || i.Status == Notified || i.Status == Suggestion
}

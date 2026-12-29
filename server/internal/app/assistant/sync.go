package assistant

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	model "yobo/server/internal/assistant"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

const (
	syncWaiting = "Waiting for a device lease."
	syncActive  = "This device is following up."
	syncOffline = "Device coordination is unavailable. Reminders are paused here."
	syncSignIn  = "Sign in with the LoomX account that enabled device sync."
)

type Coordinator struct {
	mu     sync.Mutex
	store  *state.Store
	remote func(context.Context, string, model.SyncCommand) (model.SyncResult, error)
}

func NewCoordinator(store *state.Store, remote func(context.Context, string, model.SyncCommand) (model.SyncResult, error)) *Coordinator {
	return &Coordinator{store: store, remote: remote}
}

func (c *Coordinator) Configure(ctx context.Context, enable bool, scopes []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, _ := c.store.Snapshot()
	s := &st.Assistant
	if !s.Introduced || s.SourceOwner == "" || s.SyncEnabled && s.SyncOwner != s.SourceOwner {
		return errors.New("Sign in with the LoomX account that enabled device sync.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if enable {
		if !slices.Contains(scopes, "delivery") || len(scopes) > 3 || slices.ContainsFunc(scopes, func(scope string) bool {
			return scope != "delivery" && scope != "preferences" && scope != "items"
		}) {
			return errors.New("Choose valid device sync scopes, including delivery receipts.")
		}
		// Pause local publishers before the coordinator enrolls this device.
		if err := c.store.Update("assistant.sync", "", "", func(st *state.State) error {
			if st.Assistant.SourceOwner != s.SourceOwner {
				return errors.New(syncSignIn)
			}
			st.Assistant.SyncEnabled, st.Assistant.SyncOwner, st.Assistant.SyncScopes = true, s.SourceOwner, scopes
			st.Assistant.LeaseEpoch, st.Assistant.LeaseUntil = 0, time.Time{}
			st.Assistant.SyncStatus = syncWaiting
			st.Assistant.Generation++
			return nil
		}); err != nil {
			return err
		}
		_, err := c.remote(ctx, s.SourceOwner, model.SyncCommand{Action: "enroll", Scopes: scopes})
		if err != nil {
			_ = c.setLease(s.SourceOwner, syncOffline, 0, time.Time{})
			return err
		}
		return nil
	}
	if !s.SyncEnabled {
		return nil
	}
	_, err := c.remote(ctx, s.SourceOwner, model.SyncCommand{Action: "disable"})
	if err != nil {
		if current, readErr := c.remote(ctx, s.SourceOwner, model.SyncCommand{Action: "status"}); readErr != nil || current.Enabled && current.Enrolled {
			return err
		}
	}
	return c.store.Update("assistant.sync", "", "", func(st *state.State) error {
		if st.Assistant.SourceOwner != s.SourceOwner {
			return errors.New(syncSignIn)
		}
		s := &st.Assistant
		for i := range s.Notices {
			if n := &s.Notices[i]; n.DeliveryEpoch > 0 && n.System == "" {
				n.System = "unknown"
			}
		}
		s.SyncEnabled, s.SyncOwner, s.SyncStatus, s.SyncScopes = false, "", "", nil
		s.LeaseEpoch, s.LeaseUntil, s.SyncedPreferences, s.SyncedItems = 0, time.Time{}, nil, nil
		s.Generation++
		return nil
	})
}

func (c *Coordinator) Run(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			c.tick(ctx)
		}
	}
}

func (c *Coordinator) tick(ctx context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st, _ := c.store.ReadOnly()
	s := &st.Assistant
	if !s.SyncEnabled {
		return
	}
	if s.SourceOwner == "" || s.SourceOwner != s.SyncOwner {
		_ = c.setLease(s.SyncOwner, syncSignIn, 0, time.Time{})
		return
	}
	if !s.Enabled {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	command := model.SyncCommand{Action: "acquire"}
	if s.LeaseEpoch > 0 {
		command.Action, command.Epoch = "renew", s.LeaseEpoch
	}
	started := time.Now()
	result, err := c.remote(ctx, s.SyncOwner, command)
	if err != nil || !result.Mine {
		status := syncOffline
		if current, statusErr := c.remote(ctx, s.SyncOwner, model.SyncCommand{Action: "status"}); statusErr == nil && current.Enabled && current.Enrolled {
			status = syncWaiting
		}
		_ = c.setLease(s.SyncOwner, status, 0, time.Time{})
		return
	}
	until := minTime(started.Add(35*time.Second), result.ExpiresAt.Add(-5*time.Second))
	if !time.Now().Before(until) {
		_ = c.setLease(s.SyncOwner, syncWaiting, 0, time.Time{})
		return
	}
	result, err = c.syncMetadata(ctx, s.SyncOwner, result, until)
	if err != nil {
		_ = c.setLease(s.SyncOwner, syncOffline, 0, time.Time{})
		return
	}
	c.syncDelivery(ctx, s.SyncOwner, result)
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (c *Coordinator) setLease(owner, status string, epoch int64, until time.Time) error {
	return c.store.Update("assistant.lease", "", "", func(st *state.State) error {
		s := &st.Assistant
		if !s.SyncEnabled || s.SyncOwner != owner || epoch > 0 && owner != s.SourceOwner {
			return errors.New(syncSignIn)
		}
		if s.LeaseEpoch != epoch {
			s.Generation++
		}
		s.LeaseEpoch, s.LeaseUntil, s.SyncStatus = epoch, until, status
		return nil
	})
}

func (c *Coordinator) syncMetadata(ctx context.Context, owner string, remote model.SyncResult, until time.Time) (model.SyncResult, error) {
	st, _ := c.store.Snapshot()
	s := &st.Assistant
	if !s.SyncEnabled || !s.Enabled || s.SyncOwner != owner || s.SourceOwner != owner {
		return remote, nil
	}
	command := model.SyncCommand{Action: "commit", Epoch: remote.Epoch, ExpectedRevision: &remote.Revision}
	var preferences *model.QuietHours
	if slices.Contains(s.SyncScopes, "preferences") && slices.Contains(remote.Scopes, "preferences") {
		current := model.QuietHours{TimeZone: s.TimeZone, QuietStart: s.QuietStart, QuietEnd: s.QuietEnd}
		preferences = &current
		if remote.Preferences == nil || s.SyncedPreferences != nil && *s.SyncedPreferences != current {
			command.Preferences = &current
		} else {
			preferences = remote.Preferences
		}
	}
	if slices.Contains(s.SyncScopes, "items") && slices.Contains(remote.Scopes, "items") {
		items := slices.Clone(remote.Items)
		for i := len(s.Items) - 1; i >= 0; i-- {
			item := s.Items[i]
			meta := model.SyncedItem{ID: item.ID, Version: item.Version, Status: item.Status}
			if item.Release == nil && item.WorkID == "" {
				meta.EvidenceKey = syncEvidenceKey(st.AssistantEvidence(item.EvidenceMessageID))
			}
			if !item.CheckAt.IsZero() {
				meta.CheckAt = item.CheckAt.UTC().Format(time.RFC3339Nano)
			}
			if !item.ExpiresAt.IsZero() {
				meta.ExpiresAt = item.ExpiresAt.UTC().Format(time.RFC3339Nano)
			}
			if at := slices.IndexFunc(items, func(m model.SyncedItem) bool { return m.ID == item.ID }); at >= 0 {
				if item.Version > items[at].Version || item.Version == items[at].Version && item.Status == model.Notified {
					items[at] = meta
				}
			} else if len(items) < 100 {
				items = append(items, meta)
			}
		}
		if !slices.Equal(items, remote.Items) {
			command.Items = &items
		}
	}
	if command.Preferences != nil || command.Items != nil {
		var err error
		remote, err = c.remote(ctx, owner, command)
		if err != nil {
			return remote, err
		}
	}
	return remote, c.store.Update("assistant.sync.metadata", "", "", func(st *state.State) error {
		next := &st.Assistant
		now := time.Now().UTC()
		if !next.SyncEnabled || !next.Enabled || next.SyncOwner != owner || next.SourceOwner != owner || !now.Before(until) || !remote.Mine || remote.Epoch <= 0 {
			return nil
		}
		if next.LeaseEpoch != remote.Epoch {
			next.Generation++
		}
		next.LeaseEpoch, next.LeaseUntil, next.SyncStatus = remote.Epoch, until, syncActive
		if preferences != nil && next.TimeZone == s.TimeZone && next.QuietStart == s.QuietStart && next.QuietEnd == s.QuietEnd {
			if err := setSettings(next, model.Command{TimeZone: preferences.TimeZone, QuietStart: preferences.QuietStart, QuietEnd: preferences.QuietEnd}, now); err != nil {
				return err
			}
			next.SyncedPreferences = preferences
		}
		next.SyncedItems = remote.Items
		if slices.Contains(next.SyncScopes, "items") && slices.Contains(remote.Scopes, "items") {
			for _, meta := range remote.Items {
				applySyncedItem(st, meta, now)
			}
		}
		return nil
	})
}

func syncEvidenceKey(m *chat.Message) string {
	if m == nil || m.Source != "" && m.Source != "live_input" || m.Quote != nil || len(m.Files)+len(m.Mentions) > 0 || model.IsForwarded(m.Text) {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(m.ID+"\x00"+m.Text)))
}

func applySyncedItem(st *state.State, meta model.SyncedItem, now time.Time) {
	s := &st.Assistant
	item := s.Item(meta.ID)
	if item != nil && meta.Version >= item.Version {
		switch meta.Status {
		case model.Done, model.Ignored, model.Cancelled, model.Expired:
			if meta.Version > item.Version {
				item.Close(meta.Status, "Updated on another device.", now)
				item.Version = meta.Version
			}
			return
		case model.Notified:
			if item.Pending() {
				item.Status, item.Version, item.Updated, item.ReservedDay = model.Notified, meta.Version, now, ""
			}
			return
		}
	}
	if meta.EvidenceKey == "" || meta.Status != model.Waiting && meta.Status != model.Snoozed || item != nil && meta.Version <= item.Version {
		return
	}
	check, checkErr := parseTime(meta.CheckAt)
	expires, expiryErr := parseTime(meta.ExpiresAt)
	main := st.MainConversation(s.BotID)
	if main == nil || checkErr != nil || expiryErr != nil || !check.Before(expires) || !now.Before(expires) {
		return
	}
	for i := len(st.Messages) - 1; i >= 0; i-- {
		m := &st.Messages[i]
		if !state.LocalAssistantEvidence(main.ID, *m) || syncEvidenceKey(m) != meta.EvidenceKey {
			continue
		}
		created, err := parseTime(m.Created)
		if err != nil || !created.After(s.ClearedAt) {
			continue
		}
		if item == nil {
			if slices.ContainsFunc(s.Items, func(i model.FollowUp) bool { return i.Actionable() && i.EvidenceMessageID == m.ID }) {
				return
			}
			s.Items = append(s.Items, model.FollowUp{Item: model.Item{ID: meta.ID, Title: clip(m.Text, 160)}})
			item = &s.Items[len(s.Items)-1]
		}
		item.Status, item.Version, item.Updated = meta.Status, meta.Version, now
		item.CheckAt, item.ExpiresAt, item.EvidenceMessageID = check, expires, m.ID
		item.ReservedDay, item.Reason = "", ""
		return
	}
}

func (c *Coordinator) syncDelivery(ctx context.Context, owner string, remote model.SyncResult) {
	st, _ := c.store.Snapshot()
	s := &st.Assistant
	now := time.Now().UTC()
	if !s.Processing(now) || s.LeaseEpoch != remote.Epoch || s.SyncOwner != owner {
		return
	}
	for i := len(s.Notices) - 1; i >= 0; i-- {
		n := s.Notices[i]
		existing := slices.IndexFunc(remote.Deliveries, func(d model.SyncedDelivery) bool { return d.ID == n.DeliveryKey() })
		if existing >= 0 {
			if job := remote.Deliveries[existing]; job.State == "sending" && job.Epoch == remote.Epoch {
				if outcome := deliveryOutcome(&st, n); outcome != "" {
					receipt := dingtalkchannel.AssistantDingTalkReceipt(&st, n.ID)
					_, _ = c.remote(ctx, owner, model.SyncCommand{Action: "commit", Epoch: remote.Epoch, ExpectedRevision: &remote.Revision, Delivery: &model.SyncedDelivery{ID: n.DeliveryKey(), State: outcome, ReceiptID: receipt}})
					return
				}
			}
			continue
		}
		_, item := st.CurrentAssistantNotice(n.ID, now)
		m := st.Message(n.MessageID)
		dingTalkID, _ := dingtalkchannel.AssistantDingTalkDelivery(&st, n.ID)
		if item == nil || m == nil || !m.Unread || n.DeliveryEpoch != 0 || n.System != "" || dingTalkID != "" || !s.SystemNotifications && s.DingTalkTarget == nil || inQuiet(s.Settings, now) {
			continue
		}
		result, err := c.remote(ctx, owner, model.SyncCommand{Action: "commit", Epoch: remote.Epoch, ExpectedRevision: &remote.Revision, Delivery: &model.SyncedDelivery{ID: n.DeliveryKey(), State: "sending"}})
		if err == nil && result.Admitted && result.Epoch == remote.Epoch {
			_ = c.store.Update("assistant.sync.delivery", "", "", func(st *state.State) error {
				now := time.Now().UTC()
				v := &st.Assistant
				notice, item := st.CurrentAssistantNotice(n.ID, now)
				if v.Processing(now) && v.LeaseEpoch == result.Epoch && v.SyncOwner == owner && item != nil && notice.DeliveryEpoch == 0 {
					notice.DeliveryEpoch = result.Epoch
					dingtalkchannel.QueueAssistantNotice(st, *notice, *item, now)
				}
				return nil
			})
		}
		return
	}
}

func deliveryOutcome(st *state.State, n model.Notice) string {
	_, status := dingtalkchannel.AssistantDingTalkDelivery(st, n.ID)
	switch status {
	case "sent", "failed", "unknown", "revoked":
		return status
	}
	switch n.System {
	case "requested":
		return "requested"
	case "failed", "unknown":
		return n.System
	case "skipped":
		return "revoked"
	}
	return ""
}

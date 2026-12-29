package execution

import (
	"maps"
	"slices"
	"time"

	"yobo/server/internal/engine"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

const getYoboChatContext = "get_yobo_context"

func (a *Service) yoboChatContext(r state.Run, personal bool) string {
	st, _ := a.store.ReadOnly()
	data := a.botDirectory(&st, r)
	data["now"], data["deviceTimeZone"] = state.Now(), routines.DeviceTimeZone()
	if personal {
		data["userTimeZone"] = st.Assistant.TimeZone
		data["linkedWork"] = chatReminderWork(&st, r)
	}
	return marshal(data)
}

// A local turn can receive synchronized follow-ups after dispatch. Recheck
// every sender at tool call time. Limited shares never include paired devices.
func chatSenders(st *state.State, r state.Run) ([]state.SyncDevice, bool) {
	current := st.Run(r.ID)
	var senders []state.SyncDevice
	if r.SyncedInput || current != nil && current.SyncedInput {
		for _, receipt := range st.Sync.Receipts {
			if receipt.RunID != r.ID || receipt.OriginDeviceID == "" {
				continue
			}
			d, ok := st.Sync.Device(receipt.OriginDeviceID)
			if !ok {
				return nil, false
			}
			senders = append(senders, d)
		}
		if len(senders) == 0 {
			return nil, false
		}
	}
	return senders, true
}

func (a *Service) botDirectory(st *state.State, r state.Run) object {
	data := object{"bots": []object{}}
	senders, ok := chatSenders(st, r)
	if !ok {
		return data
	}
	// Like the sidebar, compare migration identities and versions across
	// devices. A retired or recovering copy can supersede an older snapshot,
	// but only the active owner is a current Bot.
	type entry struct {
		bot      object
		identity string
		version  uint64
	}
	var entries []entry
	latest := map[string]uint64{}
	add := func(bot object, owner state.MigrationOwner, environment, conversation string) {
		if owner.Version > 0 && owner.Proof == "" {
			return
		}
		if owner.Identity != "" {
			latest[owner.Identity] = max(latest[owner.Identity], owner.Version)
		}
		if owner.Phase != "" && (owner.Phase != "active" || owner.Address.Environment != environment || owner.Address.Conversation != conversation) {
			return
		}
		entries = append(entries, entry{bot, owner.Identity, owner.Version})
	}
candidates:
	for _, b := range st.Bots {
		if b.ID == r.BotID {
			continue
		}
		for _, d := range senders {
			if !st.AllowsBot(d, b.ID, state.SyncSend) {
				continue candidates
			}
		}
		authority := st.Sync.MigrationOwners[b.ID]
		conversation := ""
		if c := st.MainConversation(b.ID); c != nil {
			conversation = c.ID
			authority = st.MigrationOwner(b.ID, c.ID)
		}
		add(object{"id": b.ID, "name": b.Name, "role": b.Role, "engine": b.Engine, "isAssistant": b.ID == st.Assistant.BotID},
			authority, st.Sync.EnvironmentID, conversation)
	}
	if st.Sync.PeerEnabled && !slices.ContainsFunc(senders, func(d state.SyncDevice) bool { return d.PeerGroup == "" }) {
		data["currentDevice"] = st.Sync.PeerName
		var unavailable []string
		for _, id := range slices.Sorted(maps.Keys(st.Sync.Devices)) {
			d, ok := st.Sync.Device(id)
			if !ok || d.PeerGroup == "" || d.PeerEnvironment == "" {
				continue
			}
			name := st.Sync.PeerNames[d.ShareEpoch]
			if name == "" {
				name = d.Name
			}
			var peers []state.PeerBot
			if a.PeerBots != nil {
				peers, ok = a.PeerBots(d)
			}
			if a.PeerBots == nil || !ok {
				unavailable = append(unavailable, name)
				continue
			}
			for _, b := range peers {
				add(object{"device": name, "remote": true, "name": b.Name, "role": b.Role, "engine": b.Engine, "isAssistant": b.IsAssistant},
					b.Migration.Owner, d.PeerEnvironment, b.ConversationID)
			}
		}
		if len(unavailable) > 0 {
			data["unavailableDevices"] = unavailable
		}
	}
	bots := make([]object, 0, len(entries))
	for _, e := range entries {
		if e.identity != "" {
			if version, ok := latest[e.identity]; !ok || version != e.version {
				continue
			}
			delete(latest, e.identity)
		}
		bots = append(bots, e.bot)
	}
	data["bots"] = bots
	return data
}

type reminderWorkCandidate struct {
	ID     string `json:"id"`
	Goal   string `json:"goal"`
	Status string `json:"status"`
}

func chatReminderWork(st *state.State, r state.Run) []reminderWorkCandidate {
	work := []reminderWorkCandidate{}
	for i := len(st.WorkItems) - 1; i >= 0 && len(work) < 8; i-- {
		w := st.WorkItems[i]
		if w.BotID == r.BotID && w.ConversationID == r.ConversationID && w.Status != "completed" {
			work = append(work, reminderWorkCandidate{ID: w.ID, Goal: truncateRunes(w.Goal, 160), Status: w.Status})
		}
	}
	return work
}

func followUpTool() engine.ToolSpec {
	return engine.ToolSpec{Name: "schedule_follow_up", Description: "Persist one explicitly requested follow-up for this user before confirming it. For a work-status follow-up, select only a matching work ID listed in this turn; the work must reach a relevant state by the expiry.", Schema: schema(object{
		"requestId": field("Stable retry key within this turn, such as follow-up-1"),
		"checkAt":   field("First check at an RFC 3339 time using the user's time zone"),
		"expiresAt": field("Latest useful time in RFC 3339 using the user's time zone"),
		"workId":    field("Exact matching work ID provided by Yobo, or empty for a time-only reminder"),
	}, "requestId", "checkAt", "expiresAt", "workId")}
}

func followUpTime(t time.Time, zone string) string {
	if loc, err := time.LoadLocation(zone); err == nil {
		t = t.In(loc)
	}
	return t.Format("2006-01-02 15:04 MST")
}

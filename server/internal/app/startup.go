package app

import (
	"time"

	"yobo/server/internal/app/connections"
	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/telemetry"
)

const defaultBotInstructions = "Understand the request, arrange work when needed, and reply with actual results."

func OpenStore(dir, workdir string) (*state.Store, error) {
	return state.OpenWithRestore(dir, func() state.State {
		telemetry.NewProfile()
		id := state.ID()
		return state.State{
			Assistant: newAssistant(id),
			Bots: []bots.Bot{{
				ID: id, Name: "Yobo", Role: productcopy.Text((settings.Settings{}).Locale(), "Your personal assistant"),
				Instructions: defaultBotInstructions, Engine: "codex", Color: "purple",
			}},
			Conversations: []chat.Conversation{},
			Messages:      []chat.Message{},
			Runs:          []state.Run{},
			Approvals:     []state.Approval{},
			Tools:         []state.ToolRecord{},
			Files:         []state.StoredFile{},
			Settings:      settings.Settings{Workdir: workdir, Theme: "system", Language: "system"},
		}
	}, func(st *state.State) error { return recoverState(st, dir) }, dingtalkchannel.ReconcileRestoredDeliveries)
}

func newAssistant(botID string) assistant.State {
	return assistant.State{Settings: assistant.Settings{
		BotID: botID, Enabled: true, TimeZone: routines.DeviceTimeZone(), QuietStart: "22:00", QuietEnd: "08:00",
	}}
}

func recoverState(st *state.State, dir string) error {
	if st.Assistant.BotID == "" && len(st.Bots) > 0 {
		st.Assistant = newAssistant(st.Bots[0].ID)
	}
	st.Assistant.LeaseEpoch = 0
	st.Assistant.LeaseUntil = time.Time{}
	if st.Assistant.SyncEnabled {
		st.Assistant.SyncStatus = "Waiting for a device lease."
	}
	for i := range st.Assistant.Notices {
		if st.Assistant.Notices[i].System == "claimed" {
			st.Assistant.Notices[i].System = "unknown"
		}
	}
	if st.Settings.Theme == "" {
		st.Settings.Theme = "system"
	}
	if st.Settings.Language == "" {
		st.Settings.Language = "system"
	}
	oldDefault := productcopy.Text("zh-CN", defaultBotInstructions)
	legacyDefault := productcopy.Text("zh-CN", "Answer clearly in Chinese.") + oldDefault
	for i := range st.Bots {
		if st.Bots[i].Instructions == oldDefault || st.Bots[i].Instructions == legacyDefault {
			st.Bots[i].Instructions = defaultBotInstructions
		}
	}
	for i := range st.Runs {
		if st.Runs[i].Instructions == oldDefault || st.Runs[i].Instructions == legacyDefault {
			st.Runs[i].Instructions = defaultBotInstructions
		}
	}
	mergeBotConversations(st)
	connections.Recover(st)
	dingtalk.MigrateGroupAccess(st.DingTalkAccounts)
	execution.Recover(st, dir)
	return nil
}

// Keep the latest working directory and retain all messages and result references.
func mergeBotConversations(st *state.State) {
	latest := map[string]string{}
	for _, c := range st.Conversations {
		if c.Source == "" {
			latest[c.BotID] = c.ID
		}
	}
	remap := map[string]string{}
	kept := make([]chat.Conversation, 0, len(latest))
	for _, c := range st.Conversations {
		if c.Source != "" {
			kept = append(kept, c)
			continue
		}
		remap[c.ID] = latest[c.BotID]
		if c.ID == latest[c.BotID] {
			kept = append(kept, c)
		}
	}
	st.Conversations = kept
	for _, b := range st.Bots {
		st.EnsureBotConversation(b.ID)
	}
	for i := range st.Messages {
		if id, ok := remap[st.Messages[i].ConversationID]; ok {
			st.Messages[i].ConversationID = id
		}
	}
	for i := range st.Runs {
		if id, ok := remap[st.Runs[i].ConversationID]; ok {
			st.Runs[i].ConversationID = id
		}
	}
	for i := range st.Files {
		if id, ok := remap[st.Files[i].ConversationID]; ok {
			st.Files[i].ConversationID = id
		}
	}
}

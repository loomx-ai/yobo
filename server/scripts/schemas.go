package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/engine"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/httpapi"
	"yobo/server/internal/linkpreview"
	"yobo/server/internal/loomxaccount"
	"yobo/server/internal/routines"
	"yobo/server/internal/settings"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type model struct {
	name  string
	value any
}

var models = []model{
	{"DingTalkAccount", dingtalk.Account{}},
	{"DingTalkChannel", dingtalkchannel.DingTalkChannel{}},
	{"DingTalkBindingCandidate", dingtalk.BindingCandidate{}},
	{"DingTalkBindInput", httpapi.DingTalkBindInput{}},
	{"DingTalkConversation", dingtalk.Conversation{}},
	{"DingTalkDeliveryStatus", dingtalkchannel.DingTalkDeliveryStatus{}},
	{"DingTalkNotificationTarget", dingtalk.NotificationTarget{}},
	{"DingTalkCredentialsInput", dingtalk.Credentials{}},
	{"DingTalkSettingsInput", dingtalk.Settings{}},
	{"DingTalkRule", dingtalk.Rule{}},
	{"DingTalkGroup", dingtalk.Group{}},
	{"DingTalkReplySettings", dingtalk.ReplySettings{}},
	{"DingTalkMatchInput", dingtalk.Target{}},
	{"DingTalkMatch", dingtalk.Match{}},
	{"LoomxAccountStatus", loomxaccount.Status{}},
	{"ConnectorApp", connectors.ConnectorApp{}},
	{"ConnectorSetup", connectors.ConnectorSetup{}},
	{"ConnectorAuthMethod", connectors.ConnectorAuthMethod{}},
	{"ConnectorCredentialField", connectors.ConnectorCredentialField{}},
	{"AppInstall", connectors.AppInstall{}},
	{"Connection", connectors.Connection{}},
	{"ConnectorLinkInput", connectors.ConnectorLinkInput{}},
	{"AppSkill", connectors.AppSkill{}},
	{"AppLinkStatus", connectors.AppLinkStatus{}},
	{"ConnectorLinkResult", connectors.ConnectorLinkResult{}},
	{"ConnectorAuthorizationResult", connectors.ConnectorAuthorizationResult{}},
	{"ConnectorResource", connectors.ConnectorResource{}},
	{"ConnectionGrant", connectors.ConnectionGrant{}},
	{"ConnectionGrantInput", connectors.ConnectionGrantInput{}},
	{"AppRef", connectors.AppRef{}},
	{"ConnectionRequest", connectors.ConnectionRequest{}},
	{"ResolveConnectionInput", connectors.ResolveConnectionInput{}},
	{"ConnectorIntent", connectors.ConnectorIntent{}},
	{"CloseConnectorRecoveryReviewInput", httpapi.CloseConnectorRecoveryReviewInput{}},
	{"ConnectorReceipt", connectors.ConnectorReceipt{}},
	{"ConnectorPayload", connectors.ConnectorPayload{}},
	{"ConnectorMailAttachment", connectors.ConnectorMailAttachment{}},
	{"ConnectorPreview", connectors.ConnectorPreview{}},
	{"RenameConnectionInput", httpapi.RenameConnectionInput{}},
	{"Routine", routines.Routine{}},
	{"EventTrigger", routines.EventTrigger{}},
	{"EventAccountInput", routines.EventAccountInput{}},
	{"DingTalkEventFilter", dingevents.Filter{}},
	{"DingTalkEventMessage", dingevents.Message{}},
	{"MonitoredMessage", state.MonitoredMessage{}},
	{"MonitoredMessagePage", state.MonitoredMessagePage{}},
	{"DingTalkEventRuntime", dingevents.Runtime{}},
	{"DingTalkEventProfile", dingevents.Profile{}},
	{"RoutineSchedule", routines.RoutineSchedule{}},
	{"WorkItem", work.WorkItem{}},
	{"WorkInstruction", work.WorkInstruction{}},
	{"WorkReport", work.WorkReport{}},
	{"Delivery", work.Delivery{}},
	{"RoutineControlInput", routines.RoutineControlInput{}},
	{"RoutineCommandResult", routines.RoutineCommandResult{}},
	{"MigratedRoutineDirectoryInput", routines.MigratedRoutineDirectoryInput{}},
	{"WorkInput", work.Input{}},
	{"EnvironmentCheckInput", httpapi.EnvironmentCheckInput{}},
	{"RestoredQueue", httpapi.RestoredQueue{}},
	{"SelectQuestionInput", httpapi.SelectQuestionInput{}},

	{"Bot", bots.Bot{}},
	{"AvatarRequest", engine.AvatarRequest{}},
	{"AvatarResult", engine.AvatarResult{}},
	{"BotGroup", bots.BotGroup{}},
	{"BotSidebarInput", bots.BotSidebarInput{}},
	{"CreateBotGroupInput", bots.CreateBotGroupInput{}},
	{"UpdateBotGroupInput", bots.UpdateBotGroupInput{}},
	{"Conversation", chat.Conversation{}},
	{"Message", chat.Message{}},
	{"RoutineNotice", chat.RoutineNotice{}},
	{"Reminder", chat.Reminder{}},
	{"AssistantSettings", assistant.Settings{}},
	{"AssistantItem", assistant.Item{}},
	{"AssistantCommand", assistant.Command{}},
	{"AssistantView", assistant.View{}},
	{"AssistantResult", assistant.Result{}},
	{"AssistantSource", assistant.SourceView{}},
	{"AssistantDingTalkTarget", assistant.DingTalkTargetView{}},
	{"AssistantPreference", assistant.Preference{}},
	{"MessageQuote", chat.MessageQuote{}},
	{"MarkMessagesReadInput", chat.MarkMessagesReadInput{}},
	{"StopConversationInput", state.StopConversationInput{}},
	{"RunPresentation", state.RunPresentation{}},
	{"ConversationView", state.ConversationView{}},
	{"BotMention", chat.BotMention{}},
	{"Question", chat.Question{}},
	{"Run", httpapi.PublicRun{}},
	{"RunInput", state.RunInput{}},
	{"Approval", state.Approval{}},
	{"FileRecord", workspace.File{}},
	{"ToolRecord", state.ToolRecord{}},
	{"Settings", settings.Settings{}},
	{"Runtime", engine.RuntimeInfo{}},
	{"ModelOption", engine.ModelOption{}},
	{"ModelServiceTier", engine.ModelServiceTier{}},
	{"ReasoningOption", engine.ReasoningOption{}},
	{"Event", state.Event{}},
	{"EventObject", state.EventObject{}},
	{"State", httpapi.PublicState{}},
	{"MigrationAddress", state.MigrationAddress{}},
	{"MigrationOwner", state.MigrationOwner{}},
	{"MigrationSummary", state.MigrationSummary{}},
	{"StreamPosition", chat.StreamPosition{}},
	{"ProgressStep", chat.ProgressStep{}},
	{"Snapshot", httpapi.Snapshot{}},
	{"WorkspacePage", httpapi.WorkspacePage{}},
	{"LiveFrame", httpapi.LiveFrame{}},
	{"SendMessageInput", chat.SendMessageInput{}},
	{"SetModelInput", bots.SetModelInput{}},
	{"SetApprovalModeInput", bots.SetApprovalModeInput{}},
	{"UpdateBotIdentityInput", bots.UpdateBotIdentityInput{}},
	{"UpdateBotInstructionsInput", bots.UpdateBotInstructionsInput{}},
	{"ResolveApprovalInput", httpapi.ResolveApprovalInput{}},
	{"LinkPreview", linkpreview.Metadata{}},
}

func generateModels() (map[string]any, string) {
	schemas := map[string]any{}
	ts := "// Generated by server/scripts/contracts.go. Do not edit.\n"
	for _, m := range models {
		t := reflect.TypeOf(m.value)
		properties := map[string]any{}
		required := []string{}
		ts += "export type " + m.name + " = {\n"
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Tag.Get("public") == "-" {
				continue
			}
			tag := strings.Split(f.Tag.Get("json"), ",")
			name := tag[0]
			if name == "-" || name == "" {
				continue
			}
			optional := len(tag) > 1 && tag[1] == "omitempty"
			if strings.HasSuffix(m.name, "Input") {
				optional = f.Tag.Get("required") != "true"
			}
			schema, typ := field(f.Type)
			properties[name] = schema
			opt := ""
			if optional {
				opt = "?"
			} else {
				required = append(required, name)
			}
			ts += fmt.Sprintf("  %s%s: %s;\n", name, opt, typ)
		}
		ts += "};\n"
		schemas[m.name] = map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	}
	// Types and input presence come from the handler's wire structs. These are
	// additional protocol constraints, not a second copy of their field types.
	constrain := func(model, property string, rules map[string]any) {
		properties := schemas[model].(map[string]any)["properties"].(map[string]any)
		base := properties[property].(map[string]any)
		for key, value := range rules {
			base[key] = value
		}
	}
	constrain("SetModelInput", "engine", map[string]any{"enum": []string{"codex", "deepseek", "qoder", "antigravity", "opencode"}})
	constrain("SetModelInput", "model", map[string]any{"maxLength": 200})
	constrain("SetModelInput", "reasoningEffort", map[string]any{"maxLength": 64, "description": "Omission preserves effort only when Agent and model are unchanged; empty uses the runtime default."})
	constrain("SetModelInput", "serviceTier", map[string]any{"description": "Omission preserves tier only when Agent and model are unchanged; empty selects standard speed."})
	constrain("SendMessageInput", "targetBotIds", map[string]any{"maxItems": 30, "description": "Explicit Bot identities; an empty list disables text-name inference. Legacy targetBotId remains supported."})
	constrain("ResolveApprovalInput", "decision", map[string]any{"enum": []string{"approved", "rejected", "deferred"}})
	constrain("WorkInput", "intentId", map[string]any{"minLength": 1, "description": "Required when requesting changes to a connector action. Targets that intent only, and cannot accompany a question answer or a retry."})
	constrain("RoutineControlInput", "action", map[string]any{"enum": []string{"pause", "resume"}})
	return schemas, ts
}

func str() any { return map[string]any{"type": "string"} }
func object(properties map[string]any, required ...string) any {
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}
func field(t reflect.Type) (any, string) {
	if t == reflect.TypeOf(json.RawMessage{}) {
		return map[string]any{"type": "object", "additionalProperties": true}, "Record<string, unknown>"
	}
	if t == reflect.TypeOf(time.Time{}) {
		return map[string]any{"type": "string", "format": "date-time"}, "string"
	}
	switch t.Kind() {
	case reflect.Pointer:
		return field(t.Elem())
	case reflect.Struct:
		for _, model := range models {
			if reflect.TypeOf(model.value) == t {
				return map[string]any{"$ref": "#/components/schemas/" + model.name}, model.name
			}
		}
		panic("unregistered public type: " + t.String())
	case reflect.String:
		return str(), "string"
	case reflect.Bool:
		return map[string]string{"type": "boolean"}, "boolean"
	case reflect.Int, reflect.Int64, reflect.Uint32, reflect.Uint64:
		return map[string]string{"type": "integer"}, "number"
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			panic("public maps must have string keys")
		}
		s, typ := field(t.Elem())
		return map[string]any{"type": "object", "additionalProperties": s}, "Record<string, " + typ + ">"
	case reflect.Slice:
		s, typ := field(t.Elem())
		return map[string]any{"type": "array", "items": s}, "Array<" + typ + ">"
	}
	panic(t.String())
}

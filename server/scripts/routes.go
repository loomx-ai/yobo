package main

import "strings"

// Route metadata describes transport details. Model fields are generated from
// the structs decoded and returned by the handlers, in schemas.go.
type route struct {
	method, path, input, output string
}

var routes = []route{
	{"get", "/v1/channels/dingtalk", "", "[]DingTalkChannel"},
	{"post", "/v1/channels/dingtalk", "DingTalkCredentialsInput", "DingTalkAccount"},
	{"put", "/v1/channels/dingtalk/{id}", "DingTalkSettingsInput", ""},
	{"delete", "/v1/channels/dingtalk/{id}", "", ""},
	{"post", "/v1/channels/dingtalk/{id}/match", "DingTalkMatchInput", "DingTalkMatch"},
	{"post", "/v1/channels/dingtalk/{id}/bind-owner", "DingTalkBindInput", ""},
	{"post", "/v1/channels/dingtalk/{id}/reconnect", "", ""},
	{"post", "/v1/channels/dingtalk/{id}/disconnect", "", ""},
	{"post", "/v1/channels/dingtalk/{id}/template", "", ""},
	{"post", "/v1/channels/dingtalk/{id}/notifications", "", ""},
	{"post", "/v1/channels/dingtalk/deliveries/{delivery}/retry", "", ""},
	{"get", "/v1/account", "", "LoomxAccountStatus"},
	{"post", "/v1/account/login", "", ""},
	{"post", "/v1/account/login/cancel", "", ""},
	{"post", "/v1/account/logout", "", ""},
	{"get", "/v1/account/authorization", "", "ConnectorAuthorizationResult"},
	{"post", "/v1/account/connections/sync", "", ""},
	{"get", "/v1/connector-apps", "", "[]ConnectorApp"},
	{"get", "/v1/connector-apps/dingtalk-personal/runtime", "", "DingTalkEventRuntime"},
	{"post", "/v1/connector-apps/dingtalk-personal/login", "", "DingTalkEventRuntime"},
	{"get", "/v1/connector-apps/{appId}/setup", "", "ConnectorSetup"},
	{"post", "/v1/connector-apps/{appId}/install", "", ""},
	{"delete", "/v1/connector-apps/{appId}/install", "", ""},
	{"post", "/v1/connector-apps/{appId}/links", "ConnectorLinkInput", "ConnectorLinkResult"},
	{"get", "/v1/connector-links/{id}", "", "ConnectorLinkResult"},
	{"delete", "/v1/connector-links/{id}", "", ""},
	{"get", "/v1/connector-links/{id}/authorization", "", "ConnectorAuthorizationResult"},
	{"delete", "/v1/connections/{id}", "", ""},
	{"patch", "/v1/connections/{id}", "RenameConnectionInput", ""},
	{"get", "/v1/connections/{id}/resources", "", "[]ConnectorResource"},
	{"put", "/v1/bots/{botId}/connection-grants/{connectionId}", "ConnectionGrantInput", ""},
	{"post", "/v1/connection-requests/{id}/resolve", "ResolveConnectionInput", ""},
	{"get", "/v1/connector-intents/{id}/preview", "", "ConnectorPreview"},
	{"post", "/v1/connector-intents/{id}/receipt/check", "", "ConnectorReceipt"},
	{"post", "/v1/connector-intents/{id}/recovery-review/close", "CloseConnectorRecoveryReviewInput", ""},
	{"post", "/v1/questions/{id}/select", "", ""},
	{"post", "/v1/routines/{id}/control", "RoutineControlInput", "RoutineCommandResult"},
	{"post", "/v1/routines/{id}/event-account", "EventAccountInput", ""},
	{"patch", "/v1/routines/{id}/migration-directory", "MigratedRoutineDirectoryInput", ""},
	{"post", "/v1/work-items/{id}/cancel", "", ""},
	{"post", "/v1/work-items/{id}/inputs", "WorkInput", "Run"},
	{"post", "/v1/work-items/{id}/retry", "WorkInput", "Run"},
	{"post", "/v1/work-items/{id}/question", "SelectQuestionInput", ""},
	{"post", "/v1/environment/check", "EnvironmentCheckInput", ""},

	{"get", "/health", "", ""},
	{"post", "/v1/session", "", ""},
	{"get", "/v1/state", "", "Snapshot"},
	{"get", "/v1/assistant", "", "AssistantView"},
	{"post", "/v1/assistant", "AssistantCommand", "AssistantResult"},
	{"post", "/v1/bots", "Bot", "Bot"},
	{"post", "/v1/bot-avatars", "AvatarRequest", "AvatarResult"},
	{"delete", "/v1/bots/{id}", "", ""},
	{"patch", "/v1/bots/{id}/sidebar", "BotSidebarInput", ""},
	{"post", "/v1/bot-groups", "CreateBotGroupInput", "BotGroup"},
	{"patch", "/v1/bot-groups/{id}", "UpdateBotGroupInput", ""},
	{"delete", "/v1/bot-groups/{id}", "", ""},
	{"post", "/v1/bots/{id}/introduction", "", "Conversation"},
	{"put", "/v1/bots/{id}/model", "SetModelInput", "Bot"},
	{"put", "/v1/bots/{id}/approval-mode", "SetApprovalModeInput", "Bot"},
	{"patch", "/v1/bots/{id}/identity", "UpdateBotIdentityInput", "Bot"},
	{"patch", "/v1/bots/{id}/instructions", "UpdateBotInstructionsInput", "Bot"},
	{"post", "/v1/conversations/{id}/messages", "SendMessageInput", "Run"},
	{"get", "/v1/conversations/{id}/monitored-messages", "", "MonitoredMessagePage"},
	{"post", "/v1/conversations/{id}/read", "MarkMessagesReadInput", ""},
	{"post", "/v1/conversations/{id}/stop", "StopConversationInput", ""},
	{"post", "/v1/conversations/{id}/files", "", "FileRecord"},
	{"post", "/v1/runs/{id}/cancel", "", ""},
	{"post", "/v1/runs/{id}/summarize", "", ""},
	{"post", "/v1/approvals/{id}/resolve", "ResolveApprovalInput", ""},
	{"put", "/v1/settings", "Settings", "Settings"},
	{"post", "/v1/runtimes/{engine}/prepare", "", ""},
	{"post", "/v1/runtimes/detect", "", ""},
	{"post", "/v1/runtimes/deepseek/auth", "", ""},
	{"get", "/v1/runtimes/{engine}/models", "", "[]ModelOption"},
	{"get", "/v1/files/{id}", "", ""},
	{"get", "/v1/files/{id}/preview", "", ""},
	{"get", "/v1/files/{id}/location", "", ""},
	{"get", "/v1/events", "", ""},
	{"post", "/v1/link-preview", "", "LinkPreview"},
}

func reference(name string) map[string]any {
	if strings.HasPrefix(name, "[]") {
		return map[string]any{"type": "array", "items": reference(strings.TrimPrefix(name, "[]"))}
	}
	return map[string]any{"$ref": "#/components/schemas/" + name}
}

func jsonContent(schema any) map[string]any {
	return map[string]any{"application/json": map[string]any{"schema": schema}}
}

func generatePaths() map[string]any {
	paths := map[string]any{}
	for _, route := range routes {
		success := map[string]any{"description": "Success"}
		switch route.path {
		case "/v1/state":
			success["description"] = "Atomic persisted state and event cursor; reconnects do not execute work"
		case "/v1/bots/{id}/introduction":
			success["description"] = "Start or retry the introduction in the Bot's persistent conversation"
		case "/v1/bots/{id}/model":
			success["description"] = "Update an idle Bot's Agent and model atomically for future messages"
		case "/v1/bots/{id}/identity":
			success["description"] = "Update only the submitted identity fields. An empty avatar restores the colored mascot."
		case "/v1/bots/{id}/instructions":
			success["description"] = "Update a Bot's behavior instructions for future messages"
		case "/v1/runtimes/{engine}/models":
			success["description"] = "Native Codex/Qoder catalog or built-in DeepSeek Harness model IDs; does not guarantee account access"
		case "/v1/link-preview":
			success["description"] = "Public webpage title and description; unavailable metadata is omitted"
		}
		if route.output != "" {
			success["content"] = jsonContent(reference(route.output))
		}
		op := map[string]any{"responses": map[string]any{
			"200": success,
			"400": map[string]string{"description": "Invalid input or state"},
			"401": map[string]string{"description": "Local service credential required"},
		}}
		parameters := []any{}
		if route.path == "/v1/conversations/{id}/monitored-messages" {
			success["description"] = "Matching DingTalk events for this Bot, newest first. Pass before from the previous page to read earlier messages."
			for _, name := range []string{"routine", "before"} {
				parameters = append(parameters, map[string]any{"name": name, "in": "query", "schema": str()})
			}
		}
		if route.path == "/v1/state" {
			for _, name := range []string{"view", "conversation", "from", "after", "target", "artifacts", "base"} {
				parameters = append(parameters, map[string]any{"name": name, "in": "query", "schema": str()})
			}
			success["description"] = "Default: full snapshot. view=workspace selects sidebar and conversation page. Pass from=oldest or after=newest visible message to page in either direction, target to locate a linked message, artifacts=conversation ID for the files panel and base for live updates. The selected window contains up to 300 messages. A stale base returns a replacement snapshot."
			success["content"] = jsonContent(map[string]any{"oneOf": []any{reference("Snapshot"), reference("LiveFrame")}})
			op["responses"].(map[string]any)["304"] = map[string]string{"description": "Unchanged projection"}
		}
		for _, segment := range strings.Split(route.path, "/") {
			if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
				parameters = append(parameters, map[string]any{"name": segment[1 : len(segment)-1], "in": "path", "required": true, "schema": str()})
			}
		}
		if len(parameters) > 0 {
			op["parameters"] = parameters
		}
		if route.input != "" {
			op["requestBody"] = map[string]any{"required": true, "content": jsonContent(reference(route.input))}
		}
		if route.path == "/v1/link-preview" {
			op["requestBody"] = map[string]any{"required": true, "content": jsonContent(object(map[string]any{"url": str()}, "url"))}
		}
		if paths[route.path] == nil {
			paths[route.path] = map[string]any{}
		}
		paths[route.path].(map[string]any)[route.method] = op
	}
	return paths
}

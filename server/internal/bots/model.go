package bots

type Bot struct {
	ModelNeedsSelection bool   `json:"modelNeedsSelection,omitempty"`
	ApprovalMode        string `json:"approvalMode,omitempty"`
	GroupID             string `json:"groupId,omitempty"`
	Pinned              bool   `json:"pinned,omitempty"`
	ID                  string `json:"id"`
	Name                string `json:"name"`
	Role                string `json:"role"`
	Instructions        string `json:"instructions"`
	Engine              string `json:"engine"`
	Model               string `json:"model"`
	ReasoningEffort     string `json:"reasoningEffort,omitempty"`
	ServiceTier         string `json:"serviceTier,omitempty"`
	Color               string `json:"color"`
	Avatar              string `json:"avatar,omitempty"`
}
type BotGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type BotSidebarInput struct {
	GroupID *string `json:"groupId"`
	Pinned  *bool   `json:"pinned"`
}

type CreateBotGroupInput struct {
	Name  string `json:"name" required:"true"`
	BotID string `json:"botId"`
}

type UpdateBotGroupInput struct {
	Name      *string `json:"name"`
	Direction string  `json:"direction"`
}

type SetModelInput struct {
	ExpectedEngine  string  `json:"expectedEngine" required:"true"`
	Engine          string  `json:"engine" required:"true"`
	Model           string  `json:"model" required:"true"`
	ReasoningEffort *string `json:"reasoningEffort"`
	ServiceTier     *string `json:"serviceTier"`
}

type UpdateBotIdentityInput struct {
	Name   *string `json:"name"`
	Color  *string `json:"color"`
	Avatar *string `json:"avatar"`
}

type UpdateBotInstructionsInput struct {
	Instructions *string `json:"instructions" required:"true"`
}

type SetApprovalModeInput struct {
	ApprovalMode string `json:"approvalMode" required:"true"`
}

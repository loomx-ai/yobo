package connectors

import "encoding/json"

// Connector metadata is public. Credentials and frozen payloads have separate,
// host-only storage; neither is part of a snapshot or an event.
type ConnectorApp struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	IconURL       string            `json:"iconUrl,omitempty"`
	HomepageURL   string            `json:"homepageUrl,omitempty"`
	Categories    []string          `json:"categories,omitempty"`
	Description   string            `json:"description"`
	Summary       map[string]string `json:"summary,omitempty"`
	Installed     bool              `json:"installed"`
	Notice        string            `json:"notice"`
	Actions       []string          `json:"actions"`
	CatalogDriven bool              `json:"catalogDriven,omitempty"`
	Connectable   bool              `json:"connectable,omitempty"`
	Skills        []AppSkill        `json:"skills,omitempty"`
}
type AppSkill struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Summary string   `json:"summary"`
	Example string   `json:"example"`
	Actions []string `json:"actions,omitempty"`
}
type ConnectorSetup struct {
	ID          string                       `json:"id"`
	Description string                       `json:"description"`
	Categories  []string                     `json:"categories,omitempty"`
	Methods     []ConnectorAuthMethod        `json:"methods"`
	Summary     map[string]string            `json:"summary,omitempty"`
	Overview    map[string]string            `json:"overview,omitempty"`
	Tools       map[string]map[string]string `json:"tools,omitempty"`
}
type ConnectorAuthMethod struct {
	Type           string                     `json:"type"`
	Label          string                     `json:"label"`
	Managed        bool                       `json:"managed,omitempty"`
	Fields         []ConnectorCredentialField `json:"fields,omitempty"`
	Actions        []string                   `json:"actions,omitempty"`
	DefaultActions *[]string                  `json:"defaultActions,omitempty"`
}
type ConnectorCredentialField struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Required     bool   `json:"required"`
	Secret       bool   `json:"secret"`
	InputType    string `json:"inputType"`
	Description  string `json:"description,omitempty"`
	DefaultValue string `json:"defaultValue,omitempty"`
}
type AppInstall struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Revision int    `json:"revision"`
}
type Connection struct {
	OwnerID             string   `json:"ownerId,omitempty" public:"-"`
	RemoteID            string   `json:"remoteId,omitempty" public:"-"`
	RemoteRevision      int      `json:"remoteRevision,omitempty" public:"-"`
	AuthType            string   `json:"authType,omitempty"`
	RevokedLocally      bool     `json:"revokedLocally,omitempty" public:"-"`
	RevocationConfirmed bool     `json:"revocationConfirmed,omitempty" public:"-"`
	ID                  string   `json:"id"`
	AppID               string   `json:"appId"`
	Subject             string   `json:"subject"`
	Organization        string   `json:"organization"`
	Alias               string   `json:"alias"`
	Status              string   `json:"status"`
	Revision            int      `json:"revision"`
	CanRead             bool     `json:"canRead"`
	CanSend             bool     `json:"canSend"`
	Actions             []string `json:"actions,omitempty"`
	Notice              string   `json:"notice"`
	Created             string   `json:"created"`
}
type ConnectorLink struct {
	ID           string   `json:"id"`
	AppID        string   `json:"appId"`
	Status       string   `json:"status"`
	ConnectionID string   `json:"connectionId"`
	Expires      string   `json:"expires"`
	Actions      []string `json:"actions,omitempty"`
	// Persisted, never projected to the renderer.
	ProviderID          string `json:"providerId,omitempty"`
	OwnerID             string `json:"ownerId,omitempty"`
	ReplaceConnectionID string `json:"replaceConnectionId,omitempty"`
	ReplaceRevision     int    `json:"replaceRevision,omitempty"`
	AuthType            string `json:"authType,omitempty"`
	DiscardPending      bool   `json:"discardPending,omitempty"`
}
type ConnectorLinkResult struct {
	ID               string `json:"id"`
	Status           string `json:"status"`
	ConnectionID     string `json:"connectionId"`
	AuthorizationURL string `json:"authorizationUrl,omitempty"`
	Expires          string `json:"expires"`
	Notice           string `json:"notice,omitempty"`
}
type AppLinkStatus struct {
	ID      string `json:"id"`
	AppID   string `json:"appId"`
	Expires string `json:"expires"`
}
type ConnectorAuthorizationResult struct {
	AuthorizationURL string `json:"authorizationUrl"`
}
type ConnectorLinkInput struct {
	Alias               string            `json:"alias"`
	Email               string            `json:"email"`
	AuthorizationCode   string            `json:"authorizationCode"`
	Read                bool              `json:"read"`
	Send                bool              `json:"send"`
	Actions             []string          `json:"actions,omitempty"`
	AuthType            string            `json:"authType,omitempty"`
	Credentials         map[string]string `json:"credentials,omitempty"`
	ReplaceConnectionID string            `json:"replaceConnectionId,omitempty"`
}
type ConnectorResource struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type ConnectionGrant struct {
	ID           string   `json:"id"`
	BotID        string   `json:"botId"`
	ConnectionID string   `json:"connectionId"`
	Actions      []string `json:"actions"`
	Resources    []string `json:"resources"`
	Recipients   []string `json:"recipients"`
	WorkItemID   string   `json:"workItemId"`
	Revision     int      `json:"revision"`
}
type ConnectionGrantInput struct {
	ExpectedRevision int      `json:"expectedRevision" required:"true"`
	Actions          []string `json:"actions" required:"true"`
	Resources        []string `json:"resources" required:"true"`
	Recipients       []string `json:"recipients" required:"true"`
}
type AppRef struct {
	AppID        string `json:"appId"`
	ConnectionID string `json:"connectionId,omitempty"`
	Label        string `json:"label,omitempty"`
	SkillID      string `json:"skillId,omitempty"`
}
type ConnectionRequest struct {
	ID             string `json:"id"`
	BotID          string `json:"botId"`
	WorkItemID     string `json:"workItemId"`
	OriginRunID    string `json:"originRunId"`
	AppID          string `json:"appId"`
	Reason         string `json:"reason"`
	Status         string `json:"status"`
	Expires        string `json:"expires"`
	DecisionID     string `json:"decisionId"`
	DecisionDigest string `json:"decisionDigest"`
}
type ResolveConnectionInput struct {
	WorkItemID   string   `json:"workItemId" required:"true"`
	RequestID    string   `json:"requestId" required:"true"`
	ConnectionID string   `json:"connectionId"`
	Actions      []string `json:"actions"`
	Resources    []string `json:"resources"`
	Recipients   []string `json:"recipients"`
	Remember     bool     `json:"remember"`
	Skip         bool     `json:"skip"`
}
type WorkBinding struct {
	ID                 string   `json:"id"`
	WorkItemID         string   `json:"workItemId"`
	BotID              string   `json:"botId"`
	ConnectionID       string   `json:"connectionId"`
	GrantID            string   `json:"grantId"`
	GrantRevision      int      `json:"grantRevision"`
	ConnectionRevision int      `json:"connectionRevision"`
	Actions            []string `json:"actions"`
	Resources          []string `json:"resources"`
	Recipients         []string `json:"recipients"`
}
type ApprovalActor struct {
	Subject  string `json:"subject,omitempty"`
	DeviceID string `json:"deviceId"`
}

type ConnectorIntent struct {
	ID                   string `json:"id"`
	WorkItemID           string `json:"workItemId"`
	OriginRunID          string `json:"originRunId"`
	BotID                string `json:"botId"`
	ConnectionID         string `json:"connectionId"`
	ConnectionRevision   int    `json:"connectionRevision"`
	BindingID            string `json:"bindingId"`
	Action               string `json:"action"`
	Version              string `json:"version"`
	Resource             string `json:"resource"`
	Target               string `json:"target"`
	PayloadDigest        string `json:"payloadDigest"`
	Baseline             string `json:"baseline"`
	ApprovalID           string `json:"approvalId"`
	Status               string `json:"status"`
	Handoff              bool   `json:"handoff"`
	Created              string `json:"created"`
	Expires              string `json:"expires"`
	ReceiptID            string `json:"receiptId"`
	RecoveryReviewID     string `json:"recoveryReviewId,omitempty"`
	RecoveryReviewClosed bool   `json:"recoveryReviewClosed,omitempty"`
	// Ciphertext, authenticated with ID as associated data.
	SealedPayload string        `json:"sealedPayload,omitempty" public:"-"`
	ApprovedBy    ApprovalActor `json:"approvedBy,omitzero" public:"-"`
}
type ConnectorReceipt struct {
	ID           string `json:"id"`
	IntentID     string `json:"intentId"`
	WorkItemID   string `json:"workItemId"`
	ConnectionID string `json:"connectionId"`
	Status       string `json:"status"`
	ProviderID   string `json:"providerId"`
	URL          string `json:"url"`
	Summary      string `json:"summary"`
	Created      string `json:"created"`
}
type ConnectorPayload struct {
	Input          json.RawMessage           `json:"input,omitempty"`
	RemoteDigest   string                    `json:"remoteDigest,omitempty" public:"-"`
	RemoteBaseline string                    `json:"remoteBaseline,omitempty" public:"-"`
	Resource       string                    `json:"resource"`
	Query          string                    `json:"query,omitempty"`
	MessageID      string                    `json:"messageId,omitempty"`
	ThreadID       string                    `json:"threadId,omitempty"`
	To             string                    `json:"to,omitempty"`
	Subject        string                    `json:"subject,omitempty"`
	Body           string                    `json:"body,omitempty"`
	ReplyTo        string                    `json:"replyTo,omitempty"`
	Number         int                       `json:"number,omitempty"`
	Title          string                    `json:"title,omitempty"`
	Head           string                    `json:"head,omitempty"`
	Base           string                    `json:"base,omitempty"`
	HeadSHA        string                    `json:"headSha,omitempty"`
	BaseSHA        string                    `json:"baseSha,omitempty"`
	CC             []string                  `json:"cc,omitempty"`
	BCC            []string                  `json:"bcc,omitempty"`
	HTML           string                    `json:"html,omitempty"`
	ReplyAll       bool                      `json:"replyAll,omitempty"`
	TargetFolder   string                    `json:"targetFolder,omitempty"`
	AttachmentID   string                    `json:"attachmentId,omitempty"`
	Attachments    []ConnectorMailAttachment `json:"attachments,omitempty"`
	Unseen         *bool                     `json:"unseen,omitempty"`
	From           string                    `json:"from,omitempty"`
	SearchTo       string                    `json:"searchTo,omitempty"`
	SearchSubject  string                    `json:"searchSubject,omitempty"`
	Since          string                    `json:"since,omitempty"`
	Before         string                    `json:"before,omitempty"`
	Limit          int                       `json:"limit,omitempty"`
	BeforeUID      uint32                    `json:"beforeUid,omitempty"`
	SourceDigest   string                    `json:"sourceDigest,omitempty" public:"-"`
	RequestDigest  string                    `json:"requestDigest,omitempty" public:"-"`
}
type ConnectorMailAttachment struct {
	RemoteFileID string `json:"remoteFileId,omitempty" public:"-"`
	FileID       string `json:"fileId"`
	Name         string `json:"name,omitempty"`
	ContentType  string `json:"contentType,omitempty"`
	Size         int    `json:"size,omitempty"`
	Checksum     string `json:"checksum,omitempty"`
	Data         []byte `json:"data,omitempty" public:"-"`
}
type ConnectorPreview struct {
	IntentID string           `json:"intentId"`
	Account  string           `json:"account"`
	Action   string           `json:"action"`
	Payload  ConnectorPayload `json:"payload"`
	Baseline string           `json:"baseline"`
}

package dingtalk

import "strings"

type Account struct {
	Reply             ReplySettings `json:"reply"`
	NotifyReceipt     string        `json:"notifyReceipt,omitempty"`
	NotifyRoutines    []string      `json:"notifyRoutines,omitempty"`
	ID                string        `json:"id"`
	Name              string        `json:"name"`
	ClientID          string        `json:"clientId"`
	CredentialVersion string        `json:"credentialVersion,omitempty" public:"-"`
	Disabled          bool          `json:"disabled"`
	Owner             string        `json:"owner,omitempty"`
	Org               string        `json:"org,omitempty"`
	Access            string        `json:"access"`
	Members           []string      `json:"members"`
	DefaultBot        string        `json:"defaultBot"`
	Rules             []Rule        `json:"rules"`
	Groups            []Group       `json:"groups"`
	Workspace         string        `json:"workspace"`
	LastInbound       string        `json:"lastInbound,omitempty"`
	LastDecision      string        `json:"lastDecision,omitempty"`
}

type Rule struct {
	Kind         string `json:"kind"`
	Conversation string `json:"conversation"`
	Sender       string `json:"sender"`
	Bot          string `json:"bot"`
	Disabled     bool   `json:"disabled"`
}

type Group struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Enabled      bool     `json:"enabled"`
	Access       string   `json:"access"`
	Members      []string `json:"members,omitempty"`
	IncludeOwner bool     `json:"includeOwner,omitempty"`
	Shared       bool     `json:"shared"`
	Epoch        string   `json:"epoch"`
	Ordinary     bool     `json:"ordinary"`
	Wake         string   `json:"wake"`
	Keyword      string   `json:"keyword"`
	Regex        bool     `json:"regex"`
}

type Target struct {
	Kind         string `json:"kind"`
	Conversation string `json:"conversation"`
	Staff        string `json:"staff"`
	Sender       string `json:"sender"`
	Org          string `json:"org"`
	Mention      bool   `json:"mention"`
	Text         string `json:"text,omitempty"`
}

type Receipt struct {
	ID, Account, Run, Bot, Robot, Conversation, Webhook string
	MessageID, Media                                    string
	CredentialVersion                                   string `json:",omitempty"`
	ObservationText                                     bool   `json:",omitempty"`
	ObservationReceivedAt                               string `json:",omitempty"`
	ChatMessageID                                       string `json:",omitempty"`
	BindingVersion, BindingName, BindingAt              string
	SenderName                                          string            `json:",omitempty"`
	GroupName                                           string            `json:",omitempty"`
	MentionedStaff                                      []string          `json:",omitempty"`
	MentionNames                                        map[string]string `json:",omitempty"`
	OriginalMentionText                                 string            `json:",omitempty"`
	Card, CardState, CardLast                           string
	CardMessageIDs                                      []string `json:",omitempty"`
	Reacted                                             bool
	Proactive                                           bool
	Target                                              Target
	Expires                                             int64
	Revoked                                             bool
}

type Delivery struct {
	ID, Receipt, Text, State string
	Assistant                *AssistantDelivery `json:",omitempty"`
	Kind                     string             `json:",omitempty"`
	MessageID                string             `json:",omitempty"`
	WorkDeliveryID           string             `json:",omitempty"`
	Offset                   int
	Proactive                bool
	FailureReason            string     `json:",omitempty"`
	FileID                   string     `json:",omitempty"`
	SentParts                []SentPart `json:",omitempty"`
	At                       *Mention   `json:",omitempty"`
}

type AssistantDelivery struct {
	NoticeID          string `json:",omitempty"`
	CredentialVersion string
	TargetVersion     string `json:",omitempty"`
}

type ReplySettings struct {
	Mode       string `json:"mode"`
	Template   string `json:"template"`
	NoStream   bool   `json:"noStream"`
	NoReaction bool   `json:"noReaction"`
	Progress   string `json:"progress"`
	Interim    bool   `json:"interim"`
	Reasoning  bool   `json:"reasoning"`
}

type Match struct {
	Bot    string `json:"bot"`
	Rule   int    `json:"rule"`
	Reason string `json:"reason"`
}

type SentPart struct {
	IDs        []string `json:",omitempty"`
	QuoteTitle string   `json:",omitempty"`
	Text       string
}

func (d Delivery) Purpose() string {
	if d.Kind != "" {
		return d.Kind
	}
	// Pending rows from older builds still use the original IDs.
	if d.FileID != "" {
		return "artifact"
	}
	for _, k := range []string{"accepted", "end", "result", "question", "notification_test"} {
		if strings.HasSuffix(d.ID, ":"+k) {
			return k
		}
	}
	return "notice"
}

func (d Delivery) WorkDelivery() string {
	if d.Kind == "" {
		key := strings.TrimPrefix(d.ID, d.Receipt+":")
		switch d.Purpose() {
		case "result":
			return strings.TrimSuffix(key, ":result")
		case "artifact":
			return strings.TrimSuffix(key, ":file:"+d.FileID)
		}
	}
	return d.WorkDeliveryID
}

func (t Target) Destination(robot string) Destination {
	return Destination{Kind: t.Kind, Conversation: t.Conversation, Staff: t.Staff, Robot: robot}
}

func (p Receipt) Destination() Destination {
	return p.Target.Destination(p.Robot)
}

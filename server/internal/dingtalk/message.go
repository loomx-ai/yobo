package dingtalk

import "encoding/json"

type Message struct {
	replyQuote
	ID         string `json:"msgId"`
	Type       string `json:"conversationType"`
	Chat       string `json:"conversationId"`
	Title      string `json:"conversationTitle"`
	Sender     string `json:"senderId"`
	SenderNick string `json:"senderNick"`
	Staff      string `json:"senderStaffId"`
	Org        string `json:"senderCorpId"`
	RobotOrg   string `json:"chatbotCorpId"`
	Robot      string `json:"robotCode"`
	RobotUser  string `json:"chatbotUserId"`
	Mention    bool   `json:"isInAtList"`
	AtUsers    []struct {
		ID      string `json:"dingtalkId"`
		StaffID string `json:"staffId"`
	} `json:"atUsers"`
	Webhook string `json:"sessionWebhook"`
	Expires int64  `json:"sessionWebhookExpiredTime"`
	MsgType string `json:"msgtype"`
	Text    struct {
		Content string `json:"content"`
		replyQuote
	} `json:"text"`
	Content      json.RawMessage `json:"content"`
	QuoteMessage json.RawMessage `json:"quoteMessage"`
	RichText     struct {
		Parts []json.RawMessage `json:"richTextList"`
	} `json:"richText"`
	Audio                   contentFields `json:"audio"`
	Video                   contentFields `json:"video"`
	File                    contentFields `json:"file"`
	Picture                 contentFields `json:"picture"`
	DocAction               string        `json:"biz_custom_action_url"`
	OriginalMsgID           string        `json:"originalMsgId"`
	OriginalProcessQueryKey string        `json:"originalProcessQueryKey"`
}

func (m Message) ConversationKind() string {
	switch m.Type {
	case "1":
		return "direct"
	case "2":
		return "group"
	default:
		return ""
	}
}

func (m Message) MentionsRobot() bool {
	if m.Mention {
		return true
	}
	for _, u := range m.AtUsers {
		if m.RobotUser != "" && u.ID == m.RobotUser {
			return true
		}
	}
	return false
}

func (m Message) Target() Target {
	return Target{Kind: m.ConversationKind(), Conversation: m.Chat, Sender: m.Sender, Staff: m.Staff, Org: m.Org, Mention: m.MentionsRobot()}
}

package dingtalk

import (
	"regexp"
	"slices"
	"strings"

	"yobo/server/internal/chat"
)

func ProjectChatMessages(messages []chat.Message, receipts []Receipt, unknown string) []chat.Message {
	if len(receipts) == 0 {
		return messages
	}
	type senderKey [3]string
	sender := func(p *Receipt) senderKey { return senderKey{p.Account, p.Target.Org, p.Target.Sender} }
	byRun := map[string]*Receipt{}
	byMessage := map[string]*Receipt{}
	names := map[senderKey]string{}
	staffNames := GroupStaffNames(receipts)
	for i := range receipts {
		p := &receipts[i]
		if p.ChatMessageID != "" {
			byMessage[p.ChatMessageID] = p
		} else if p.Run != "" && p.Conversation != "" {
			byRun[p.Run] = p
		}
		name := p.SenderName
		if name == "" {
			name = p.BindingName
		}
		if name != "" {
			names[sender(p)] = name
		}
	}
	copied := false
	for i, message := range messages {
		p := byMessage[message.ID]
		if p == nil {
			p = byRun[message.RunID]
		}
		if message.Role != "user" || p == nil || p.Conversation != message.ConversationID {
			continue
		}
		name := p.SenderName
		if name == "" {
			name = names[sender(p)]
		}
		text := message.Text
		if p.Target.Kind == "group" && len(p.MentionedStaff) > 0 {
			text = MentionText(text, p, staffNames, unknown)
		}
		if name != "" || text != message.Text {
			if !copied {
				messages = slices.Clone(messages)
				copied = true
			}
			messages[i].SenderName = name
			messages[i].Text = text
		}
	}
	return messages
}

func (current Receipt) CanQuote(original Receipt) bool {
	return !original.Revoked && original.Account == current.Account && original.Robot == current.Robot &&
		original.Conversation == current.Conversation && original.Target.Kind == current.Target.Kind &&
		original.Target.Org == current.Target.Org && original.Target.Conversation == current.Target.Conversation
}

type staffKey [4]string

type GroupNames map[staffKey]string

var mentionGap = regexp.MustCompile(` {2,}`)

func staffInGroup(p *Receipt, staffID string) staffKey {
	return staffKey{p.Account, p.Target.Org, p.Target.Conversation, staffID}
}

func GroupStaffNames(receipts []Receipt) GroupNames {
	names := GroupNames{}
	for i := range receipts {
		p := &receipts[i]
		if p.Target.Kind != "group" || p.Revoked {
			continue
		}
		for staff, name := range p.MentionNames {
			names[staffInGroup(p, staff)] = name
		}
		if p.Target.Staff != "" && p.SenderName != "" {
			names[staffInGroup(p, p.Target.Staff)] = p.SenderName
		}
	}
	return names
}

func MentionText(text string, p *Receipt, names GroupNames, unknown string) string {
	if !p.Revoked && p.OriginalMentionText != "" {
		return p.OriginalMentionText
	}
	var labels []string
	for _, id := range p.MentionedStaff {
		name := names[staffInGroup(p, id)]
		if name == "" {
			name = unknown
		}
		label := "@" + name
		if !strings.Contains(text, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return text
	}
	// A plain-text callback can drop the mention and leave its surrounding spaces.
	// Restore its position only when both the missing name and the gap are unambiguous.
	if len(labels) == 1 && !strings.ContainsAny(text, "\r\n\t") {
		gaps := mentionGap.FindAllStringIndex(text, 2)
		if len(gaps) == 1 && gaps[0][0] > 0 && gaps[0][1] < len(text) {
			return text[:gaps[0][0]] + " " + labels[0] + " " + text[gaps[0][1]:]
		}
	}
	suffix := strings.Join(labels, " ")
	if text == "" {
		return suffix
	}
	if strings.ContainsAny(text, "\r\n") {
		// Keep a mention with no known position outside any Markdown blocks.
		return text + "\n\n" + suffix
	}
	return text + " " + suffix
}

func (n GroupNames) Get(p *Receipt, staff string) string {
	return n[staffInGroup(p, staff)]
}

func (n GroupNames) Set(p *Receipt, staff, name string) {
	n[staffInGroup(p, staff)] = name
}

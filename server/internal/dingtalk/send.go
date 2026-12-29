package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

const DirectSendBlocked = "direct_send_blocked"

type Reply struct {
	key             string
	native, webhook object
}

type Mention struct {
	StaffID string `json:"staffId,omitempty"`
	OpenID  string `json:"openDingtalkId,omitempty"`
}

func PlainTextReply(text string) Reply {
	return Reply{key: "sampleText", native: object{"content": text}}
}

func MarkdownReply(title, text string, at *Mention) Reply {
	native := object{"title": title, "text": text}
	body := object{"title": title, "text": text}
	webhook := object{"msgtype": "markdown", "markdown": body}
	if at != nil {
		mention := object{"isAtAll": false}
		id := at.StaffID
		if id != "" {
			mention["atUserIds"] = []string{id}
		} else {
			id = at.OpenID
			mention["atDingtalkIds"] = []string{id}
		}
		webhook["at"] = mention
		body["text"] = "@" + id + " " + text
	}
	return Reply{key: "sampleMarkdown", native: native, webhook: webhook}
}

type OutboundMedia struct{ Kind, ID, Name, FileType, Duration, CoverID string }

func MediaReply(media OutboundMedia) Reply {
	switch media.Kind {
	case "image":
		return Reply{key: "sampleImageMsg", native: object{"photoURL": media.ID}, webhook: object{"msgtype": "markdown", "markdown": object{"title": "Yobo", "text": "![](" + media.ID + ")"}}}
	case "voice":
		params := object{"duration": media.Duration, "mediaId": media.ID}
		return Reply{key: "sampleAudio", native: params, webhook: object{"msgtype": "voice", "voice": params}}
	case "video":
		params := object{"duration": media.Duration, "videoType": "mp4", "picMediaId": media.CoverID, "videoMediaId": media.ID}
		return Reply{key: "sampleVideo", native: params, webhook: object{"msgtype": "video", "video": object{"mediaId": media.ID, "duration": media.Duration, "type": "mp4"}}}
	default:
		params := object{"fileName": media.Name, "fileType": media.FileType, "mediaId": media.ID}
		return Reply{key: "sampleFile", native: params, webhook: object{"msgtype": "file", "file": params}}
	}
}

func (c *Client) SendWebhook(ctx context.Context, token, address string, reply Reply) (string, []string) {
	if !ValidWebhook(address) {
		return "failed", nil
	}
	var raw json.RawMessage
	err := c.request(ctx, http.MethodPost, address, token, reply.webhook, &raw)
	return SendState(err), DeliveryIDs(raw)
}

func (c *Client) Send(ctx context.Context, token string, to Destination, reply Reply) (string, []string) {
	encoded, _ := json.Marshal(reply.native)
	payload := object{"robotCode": to.Robot, "msgKey": reply.key, "msgParam": string(encoded)}
	path := directSendPath
	if to.Kind == "group" {
		path = "/v1.0/robot/groupMessages/send"
		payload["openConversationId"] = to.Conversation
	} else {
		payload["userIds"] = []string{to.Staff}
	}
	var raw json.RawMessage
	err := c.request(ctx, http.MethodPost, api+path, token, payload, &raw)
	var apiErr apiError
	if to.Kind == "direct" && errors.As(err, &apiErr) && apiErr.code == "chatbotId.notAllow.sendOTO" {
		return DirectSendBlocked, nil
	}
	if err == nil && to.Kind == "direct" {
		var result struct {
			InvalidStaffIDList, FlowControlledStaffIDList []string
		}
		_ = json.Unmarshal(raw, &result)
		if slices.Contains(result.FlowControlledStaffIDList, to.Staff) {
			return "rate_limited", nil
		}
		if slices.Contains(result.InvalidStaffIDList, to.Staff) {
			return "failed", nil
		}
	}
	return SendState(err), DeliveryIDs(raw)
}

func SendState(e error) string {
	if e == nil {
		return "sent"
	}
	var response httpError
	if errors.As(e, &response) && response.status >= 400 && response.status < 500 && response.status != 408 {
		return "failed"
	}
	return "unknown"
}

func MarkdownChunk(text []rune, start int) (string, int) {
	// Leave room for Markdown continuation fences and multibyte characters.
	end, lastBreak, bytes := start, start, 0
	for end < len(text) && end-start < 1800 && bytes+len(string(text[end])) <= 3800 {
		bytes += len(string(text[end]))
		if text[end] == '\n' {
			lastBreak = end + 1
		}
		end++
	}
	if end < len(text) && lastBreak > start+(end-start)*3/4 {
		end = lastBreak
	}
	body := string(text[start:end])
	fenceAt := func(offset int) string {
		fence := ""
		for _, line := range strings.Split(string(text[:offset]), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "```") {
				continue
			}
			if fence == "" {
				fence = truncateRunes(line, 80)
			} else {
				fence = ""
			}
		}
		return fence
	}
	if fence := fenceAt(start); fence != "" {
		body = fence + "\n" + body
	}
	if fenceAt(end) != "" {
		body += "\n```"
	}
	return body, end
}

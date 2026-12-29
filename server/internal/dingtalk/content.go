package dingtalk

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
)

type Quote struct {
	IDs     []string
	Preview string
	Present bool
	Media   []Media
}

type Media struct {
	Code             string `json:"downloadCode"`
	PictureCode      string `json:"pictureDownloadCode"`
	Name             string `json:"fileName"`
	Type             string `json:"type"`
	Space, File, URL string
	CreatedAt        int64
}

type contentFields struct {
	Media
	replyQuote
	Text       string `json:"text"`
	Body       string `json:"content"`
	PictureURL string `json:"pictureUrl"`
	Title      string `json:"title"`
	Actions    []struct {
		URL string `json:"actionUrl"`
	} `json:"actionUrlItemList"`
	Recognition string            `json:"recognition"`
	Card        json.RawMessage   `json:"cardContent"`
	DocAction   string            `json:"biz_custom_action_url"`
	Rich        []json.RawMessage `json:"richText"`
}

type replyQuote struct {
	IsReply bool            `json:"isReplyMsg"`
	Reply   json.RawMessage `json:"repliedMsg"`
}

var opaqueQuote = regexp.MustCompile(`\n\|\|[0-9]+\|\|[0-9]+\|\|[0-9]+$`)

type cardNode struct {
	Type     string          `json:"elementType"`
	Value    json.RawMessage `json:"value"`
	Children []cardNode      `json:"children"`
}

func quotedCard(raw json.RawMessage) string {
	var blocks []cardNode
	if decodeContent(raw, &blocks) != nil {
		return ""
	}
	var paragraphs []string
	var visit func([]cardNode, int)
	visit = func(nodes []cardNode, depth int) {
		if depth == 0 {
			return
		}
		for _, block := range nodes {
			var text string
			if block.Type == "TEXT" && json.Unmarshal(block.Value, &text) == nil {
				if text = strings.TrimSpace(text); text != "" && !opaqueQuote.MatchString(text) {
					paragraphs = append(paragraphs, text)
				}
			}
			visit(block.Children, depth-1)
		}
	}
	visit(blocks, 6)
	return strings.Join(paragraphs, "\n\n")
}

func decodeContent(raw json.RawMessage, out any) error {
	var encoded string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &encoded) == nil {
		raw = []byte(encoded)
	}
	return json.Unmarshal(raw, out)
}

func richContent(parts []json.RawMessage, includeImageLabels bool) (string, []Media) {
	var text strings.Builder
	var media []Media
	for _, raw := range parts {
		part := decode(raw)
		kind := firstText(str(part, "msgType"), str(part, "type"))
		code := str(part, "downloadCode")
		pictureCode := str(part, "pictureDownloadCode")
		value := firstText(str(part, "content"), str(part, "text"))
		address := str(part, "pictureUrl")
		switch {
		case kind == "at":
			if name := firstText(str(part, "atName"), value); name != "" {
				text.WriteString("@" + strings.TrimPrefix(name, "@") + " ")
			}
		case kind == "skill" || obj(part, "skillData") != nil:
			continue
		case kind == "picture" || code != "" || pictureCode != "" || address != "":
			if includeImageLabels {
				text.WriteString(mediaLabel("picture", ""))
			}
			if code != "" || pictureCode != "" || address != "" {
				media = append(media, Media{Code: firstText(code, pictureCode), PictureCode: pictureCode, URL: address, Name: str(part, "fileName"), Type: "picture"})
			}
		default:
			for _, key := range []string{"content", "text"} {
				if value := str(part, key); value != "" {
					text.WriteString(value)
					break
				}
			}
		}
	}
	return strings.TrimSpace(text.String()), media
}

func (c contentFields) attachment(kind string, createdAt int64) Media {
	m := c.Media
	m.Code = firstText(m.Code, m.PictureCode)
	m.Type, m.URL = kind, c.PictureURL
	m.CreatedAt = createdAt
	if u, err := url.Parse(c.DocAction); err == nil {
		params := u.Query()
		if params.Get("route") == "previewDentry" && params.Get("type") == "file" {
			m.Space, m.File = params.Get("spaceId"), params.Get("fileId")
		}
	}
	return m
}

func contentText(kind string, raw json.RawMessage, content contentFields, includeImageLabels bool) (string, []Media) {
	switch kind {
	case "chatRecord":
		return recordContent(raw)
	case "richText":
		return richContent(content.Rich, includeImageLabels)
	case "audio", "voice":
		return strings.TrimSpace(content.Recognition), nil
	case "interactiveCard", "actionCard", "link":
		var lines []string
		for _, line := range []string{strings.TrimSpace(content.Title), firstText(quotedCard(content.Card), content.Body, content.Text)} {
			if line != "" {
				lines = append(lines, line)
			}
		}
		for _, action := range content.Actions[:min(len(content.Actions), 10)] {
			if link := cardLink(action.URL); link != "" {
				lines = append(lines, link)
			}
		}
		if link := cardLink(content.DocAction); link != "" {
			lines = append(lines, link)
		}
		return strings.Join(lines, "\n\n"), nil
	default:
		return firstText(content.Body, content.Text), nil
	}
}

func cardLink(address string) string {
	if len(address) > 4096 {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return u.String()
}

func mediaLabel(kind, name string) string {
	switch kind {
	case "picture":
		return "[Image]"
	case "audio", "voice":
		return "[Voice message]"
	case "video":
		return "[Video]"
	case "file", "unknownMsgType":
		if name != "" {
			return "[File: " + truncateRunes(filepath.Base(name), 120) + "]"
		}
		return "[File]"
	case "interactiveCard", "actionCard":
		return "[Card]"
	case "chatRecord":
		return "[Forwarded chat record: DingTalk did not provide readable content]"
	case "richText":
		return "[Rich text]"
	}
	return ""
}

func (q replyQuote) quote(depth int) Quote {
	var reply struct {
		messageIDs
		Type      string          `json:"msgType"`
		DocAction string          `json:"biz_custom_action_url"`
		CreatedAt int64           `json:"createdAt"`
		Text      json.RawMessage `json:"text"`
		Content   json.RawMessage `json:"content"`
	}
	out := Quote{Present: q.IsReply}
	if decodeContent(q.Reply, &reply) != nil {
		return out
	}
	out.IDs = reply.ids()
	out.Present = out.Present || len(out.IDs) != 0 || len(q.Reply) != 0 && string(q.Reply) != "null"
	var content contentFields
	_ = decodeContent(reply.Content, &content)
	content.DocAction = firstText(content.DocAction, reply.DocAction)
	text, media := contentText(reply.Type, reply.Content, content, true)
	var replyText string
	if json.Unmarshal(reply.Text, &replyText) != nil {
		replyText = str(decode(reply.Text), "content")
	}
	text = firstText(text, replyText, mediaLabel(reply.Type, content.Name))
	if out.Present {
		if !opaqueQuote.MatchString(text) {
			out.Preview = text
		}
		m := content.attachment(reply.Type, 0)
		switch reply.Type {
		case "file", "video", "audio", "voice", "unknownMsgType", "interactiveCard":
			m.CreatedAt = reply.CreatedAt
		}
		if m.Code != "" || m.URL != "" || m.Space != "" && m.File != "" || m.CreatedAt > 0 {
			media = append(media, m)
		}
		if depth > 1 {
			nested := content.quote(depth - 1)
			if nested.Preview != "" {
				out.Preview = strings.TrimSpace(out.Preview + "\nEarlier quote: " + nested.Preview)
			}
			media = append(media, nested.Media...)
		}
		out.Media = media
	}
	return out
}

func (m Message) ParseContent() (string, []Media, Quote) {
	var content contentFields
	_ = decodeContent(m.Content, &content)
	if len(content.Rich) == 0 {
		content.Rich = m.RichText.Parts
	}
	content.Recognition = firstText(content.Recognition, m.Audio.Recognition)
	content.DocAction = firstText(content.DocAction, m.DocAction)
	body, media := contentText(m.MsgType, m.Content, content, false)
	text := firstText(m.Text.Content, body)
	if m.MsgType == "chatRecord" {
		text = body
	}
	part := content.attachment(m.MsgType, 0)
	var old contentFields
	switch m.MsgType {
	case "audio", "voice":
		old = m.Audio
	case "video":
		old = m.Video
	case "file":
		old = m.File
	case "picture":
		old = m.Picture
	}
	legacy := old.attachment(m.MsgType, 0)
	part.PictureCode = firstText(part.PictureCode, legacy.PictureCode)
	part.Code, part.Name, part.URL = firstText(part.Code, legacy.Code), firstText(part.Name, legacy.Name), firstText(part.URL, legacy.URL)
	if part.Code != "" || part.URL != "" || part.Space != "" && part.File != "" {
		media = append(media, part)
	} else if text == "" && (m.MsgType == "interactiveCard" || m.MsgType == "actionCard") {
		text = mediaLabel(m.MsgType, "")
	} else if text == "" && len(media) == 0 && (m.MsgType == "markdown" || m.MsgType == "richText" || m.MsgType == "reply") {
		text = "[DingTalk did not provide readable message text]"
	}
	quote, richQuote := m.Text.quote(3), content.quote(3)
	if !quote.Present {
		quote = m.replyQuote.quote(3)
	}
	if !quote.Present && !richQuote.Present && len(m.QuoteMessage) != 0 {
		quote = (replyQuote{IsReply: true, Reply: m.QuoteMessage}).quote(3)
	}
	quote.IDs = AppendMessageIDs(quote.IDs, richQuote.IDs...)
	quote.IDs = AppendMessageIDs(quote.IDs, m.OriginalMsgID, m.OriginalProcessQueryKey)
	quote.Present = quote.Present || richQuote.Present || len(quote.IDs) != 0
	if quote.Preview == "" {
		quote.Preview = richQuote.Preview
	}
	quote.Media = append(quote.Media, richQuote.Media...)
	return text, media, quote
}

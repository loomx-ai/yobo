package dingtalk

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// Sender coordinates DingTalk's delivery attempts. The caller supplies live
// authorization and persists card progress before the next external call.
type Sender struct {
	Client    *Client
	Token     func(context.Context, Account) (string, error)
	Allowed   func(Account, Receipt) bool
	Webhook   func(Receipt) string
	SaveCard  func(string, string, string, string, ...string) error
	ID        func() string
	Continued string
}

// Only a definitively rejected card falls back before delivery. After a
// confirmed partial update, send just the unseen text when it is a prefix.
func (s Sender) Card(ctx context.Context, a Account, p Receipt, text string, done bool, images ...CardImage) (state, fallback string) {
	if p.CardState == "unknown" || p.CardState == "publishing" {
		return "unknown", ""
	}
	if p.CardState == "failed" && p.CardLast != "" {
		if rest, ok := strings.CutPrefix(text, p.CardLast); ok {
			if rest == "" {
				if len(images) > 0 {
					return "sent", text
				}
				return "sent", ""
			}
			return "", "**" + s.Continued + "**\n\n" + rest
		}
	}
	if p.CardState == "failed" || p.CardState == "finished" || p.Card == "" && (a.Reply.Mode == "markdown" || a.Reply.Template == "" || p.Target.Kind == "direct" && p.Target.Staff == "") {
		return "", text
	}
	if p.Card != "" && text == p.CardLast && !done {
		return "sent", ""
	}
	token, e := s.Token(ctx, a)
	if e != nil {
		if p.Card == "" {
			return "", text
		}
		return "failed", ""
	}
	if !s.Allowed(a, p) {
		return "revoked", ""
	}
	if p.Card == "" {
		p.Card = "yobo-" + s.ID()
		if e := s.Client.CreateCard(ctx, token, a.Reply.Template, p.Card); e != nil {
			_ = s.SaveCard(p.ID, "", "failed", "")
			return "", text
		}
		if e := s.SaveCard(p.ID, p.Card, "publishing", ""); e != nil {
			return "failed", ""
		}
		if !s.Allowed(a, p) {
			return "revoked", ""
		}
		ids, e := s.Client.PublishCard(ctx, token, p.Card, p.Destination())
		if e != nil {
			if SendState(e) == "unknown" {
				_ = s.SaveCard(p.ID, p.Card, "unknown", "")
				return "unknown", ""
			}
			_ = s.SaveCard(p.ID, "", "failed", "")
			return "", text
		}
		if e := s.SaveCard(p.ID, p.Card, "visible", "", ids...); e != nil {
			return "unknown", ""
		}
	}
	if !s.Allowed(a, p) {
		return "revoked", ""
	}
	if e := s.Client.UpdateCard(ctx, token, p.Card, a.Reply.Template, text, done, images); e != nil {
		if SendState(e) == "unknown" {
			_ = s.SaveCard(p.ID, p.Card, "unknown", p.CardLast)
			return "unknown", ""
		}
		if done && a.Reply.Template == StructuredTemplate {
			_ = s.SaveCard(p.ID, p.Card, "failed", "")
			return "", text
		}
		_ = s.SaveCard(p.ID, p.Card, "failed", p.CardLast)
		if rest, ok := strings.CutPrefix(text, p.CardLast); ok && p.CardLast != "" {
			if rest == "" {
				return "sent", ""
			}
			return "", "**" + s.Continued + "**\n\n" + rest
		}
		return "", text
	}
	next := "visible"
	if done {
		next = "finished"
	}
	if e := s.SaveCard(p.ID, p.Card, next, text); e != nil {
		return "unknown", ""
	}
	return "sent", ""
}

func (s Sender) React(ctx context.Context, a Account, p Receipt, action, emotion, id string) {
	token, e := s.Token(ctx, a)
	if e != nil || !s.Allowed(a, p) {
		return
	}
	_ = s.Client.React(ctx, token, p.Destination(), p.MessageID, action, emotion, id)
}

func (s Sender) Markdown(ctx context.Context, a Account, p Receipt, text string, proactive bool, at *Mention, quoteable bool) (string, bool, SentPart) {
	part := SentPart{Text: text}
	token, e := s.Token(ctx, a)
	if e != nil {
		return "failed", false, part
	}
	// Recheck after fetching a token; a settings change may have revoked the target.
	if !s.Allowed(a, p) {
		return "revoked", false, part
	}
	reply := MarkdownReply("Yobo", text, nil)
	if quoteable {
		part.QuoteTitle = truncateRunes(strings.SplitN(text, "\n", 2)[0], 48)
		reply = MarkdownReply(part.QuoteTitle, text, nil)
	} else if a.Reply.Mode != "markdown" && !strings.ContainsAny(text, "\n#*_~`[]>") {
		reply = PlainTextReply(text)
	}
	if at != nil && (p.Target.Kind != "group" || !at.Valid()) {
		at = nil
	}
	webhook := ""
	if !proactive {
		webhook = s.Webhook(p)
	}
	// The proactive group API accepts the message but ignores mention targets.
	if at == nil || webhook == "" {
		if state, ids, tried := s.sendTemplate(ctx, a, p, token, reply); tried && (proactive || state != "failed" && state != DirectSendBlocked) {
			part.IDs = ids
			return deliveryState(state), true, part
		}
	}
	if webhook != "" {
		if !s.Allowed(a, p) {
			return "revoked", false, part
		}
		// Webhook-only private chats may return no message ID and quote only
		// the Markdown title. Make that title unique and keep the sent body.
		title := part.QuoteTitle
		if title == "" {
			title = truncateRunes(strings.Join(strings.Fields(text), " "), 24) + " · " + s.ID()[:12]
		}
		state, ids := s.Client.SendWebhook(ctx, token, webhook, MarkdownReply(title, text, at))
		if at != nil && state == "failed" {
			// A definite rejection can fall back to plain text without a fake @.
			state, part.IDs, _ = s.sendTemplate(ctx, a, p, token, reply)
			return deliveryState(state), true, part
		}
		part.QuoteTitle = title
		part.IDs = ids
		return state, false, part
	}
	return "failed", false, part
}

func (s Sender) sendTemplate(ctx context.Context, a Account, p Receipt, token string, reply Reply) (string, []string, bool) {
	if p.Target.Kind != "group" && p.Target.Staff == "" {
		return "", nil, false
	}
	if !s.Allowed(a, p) {
		return "revoked", nil, true
	}
	state, ids := s.Client.Send(ctx, token, p.Destination(), reply)
	return state, ids, true
}

func (s Sender) Artifact(ctx context.Context, a Account, p Receipt, name string, data []byte, voice bool, mediaTools MediaTools) (string, bool, SentPart) {
	part := SentPart{}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	token, err := s.Token(ctx, a)
	if err != nil {
		return "failed", false, part
	}
	name = filepath.Base(name)
	ext := strings.ToLower(filepath.Ext(name))
	fileType := strings.TrimPrefix(ext, ".")
	if fileType == "" {
		fileType = "file"
	}
	kind := "file"
	media := OutboundMedia{Kind: "file", Name: name, FileType: fileType}
	uploadName, uploadData := name, data
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".bmp":
		if strings.HasPrefix(http.DetectContentType(data), "image/") {
			kind, media.Kind = "image", "image"
		}
	case ".ogg", ".amr", ".mp3", ".wav", ".m4a":
		if voice || ext == ".amr" || ext == ".ogg" {
			if audio, duration := mediaTools.Voice(ctx, data); len(audio) > 0 && duration != "" {
				kind, media.Kind, media.Duration = "voice", "voice", duration
				uploadName, uploadData = "voice.ogg", audio
			}
		}
	case ".mp4":
		// The native video template needs a cover. A regular file remains usable when media tools are missing.
		cover, duration := mediaTools.Video(ctx, data)
		if len(cover) > 0 && duration != "" && s.Allowed(a, p) {
			if pic := s.Client.UploadMedia(ctx, token, "image", "cover.jpg", cover); pic != "" {
				media.Kind, media.Duration, media.CoverID = "video", duration, pic
			}
		}
	}
	if !s.Allowed(a, p) {
		return "revoked", false, part
	}
	mediaID := s.Client.UploadMedia(ctx, token, kind, uploadName, uploadData)
	if mediaID == "" && kind != "file" && s.Allowed(a, p) {
		media.Kind = "file"
		mediaID = s.Client.UploadMedia(ctx, token, media.Kind, name, data)
	}
	if mediaID == "" {
		return "failed", false, part
	}
	part.Text = "[Attachment: " + name + "]"
	media.ID = mediaID
	reply := MediaReply(media)
	state, ids, tried := s.sendTemplate(ctx, a, p, token, reply)
	if tried && state != "failed" && state != DirectSendBlocked {
		part.IDs = ids
		return deliveryState(state), true, part
	}
	if !s.Allowed(a, p) {
		return "revoked", false, part
	}
	webhook := s.Webhook(p)
	if webhook == "" {
		return "failed", tried, part
	}
	state, part.IDs = s.Client.SendWebhook(ctx, token, webhook, reply)
	return state, false, part
}

func deliveryState(state string) string {
	if state == "rate_limited" {
		return "failed"
	}
	return state
}

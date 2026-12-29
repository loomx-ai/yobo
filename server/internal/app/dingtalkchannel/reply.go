package dingtalkchannel

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/state"
)

func (s *Service) cardState(id, card, cardState, shown string, ids ...string) error {
	return s.store.Update("dingtalk.card", "", "", func(st *state.State) error {
		p := Receipt(st, id)
		if p == nil || p.Revoked || !st.DingTalkAvailable(Account(st, p.Account)) {
			return errors.New("DingTalk access was revoked.")
		}
		if p.Card != card {
			p.CardMessageIDs = nil
		}
		p.Card, p.CardState, p.CardLast = card, cardState, shown
		p.CardMessageIDs = dingtalk.AppendMessageIDs(p.CardMessageIDs, ids...)
		return nil
	})
}

func (s *Service) streamCard(st *state.State) {
	var picked dingtalk.Receipt
	var account dingtalk.Account
	var text string
	for _, r := range st.Runs {
		if r.Status != "running" || r.DingTalkReceipt == "" || r.Role != "router" || !runCanDeliver(st, &r) {
			continue
		}
		p := Receipt(st, r.DingTalkReceipt)
		if p == nil || p.Revoked || p.CardState == "failed" || p.CardState == "unknown" || p.CardState == "finished" || p.CardState == "publishing" {
			continue
		}
		a := Account(st, p.Account)
		if !st.DingTalkAvailable(a) || !a.AllowsDestination(p.Target) || a.Reply.Mode == "markdown" || a.Reply.NoStream || a.Reply.Template == "" {
			continue
		}
		content, _ := dingtalk.MarkdownChunk([]rune(s.execution.ReplyText(r.ID)), 0)
		if strings.TrimSpace(content) == "" || content == p.CardLast {
			continue
		}
		text, picked, account = content, *p, *a
		break
	}
	if text != "" {
		_, _ = s.sender.Card(s.ctx, account, picked, text, false)
	}
}

func (s *Service) dingTalkCardImages(a dingtalk.Account, p dingtalk.Receipt, deliveryID string) ([]dingtalk.CardImage, []string) {
	st, _ := s.store.Snapshot()
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	var blocks []dingtalk.CardImage
	var ids []string
	var token string
	for _, d := range st.DingTalkOutbox {
		if d.Receipt != p.ID || d.State != "pending" || d.FileID == "" || d.WorkDelivery() != deliveryID {
			continue
		}
		f := s.dingTalkArtifact(p, d.FileID)
		if f == nil {
			continue
		}
		switch strings.ToLower(filepath.Ext(f.Name)) {
		case ".jpg", ".jpeg", ".png", ".gif", ".bmp":
		default:
			continue
		}
		data := readDingTalkArtifact(f)
		if !strings.HasPrefix(http.DetectContentType(data), "image/") {
			continue
		}
		if token == "" {
			var err error
			token, err = s.token(ctx, a)
			if err != nil {
				break
			}
		}
		if !s.replyAllowed(a, p) {
			break
		}
		if mediaID := s.client.UploadMedia(ctx, token, "image", filepath.Base(f.Name), data); mediaID != "" {
			blocks = append(blocks, dingtalk.CardImage{ID: mediaID, Name: f.Name})
			ids = append(ids, d.ID)
		}
		if len(ids) == 5 {
			break
		}
	}
	return blocks, ids
}

func (s *Service) replyAllowed(a dingtalk.Account, p dingtalk.Receipt) bool {
	st, _ := s.store.Snapshot()
	current := Receipt(&st, p.ID)
	account := Account(&st, a.ID)
	return current != nil && !current.Revoked && st.DingTalkAvailable(account) && !st.DingTalkMigrationFrozen(a.ID) &&
		account.AllowsDestination(p.Target) && account.CredentialVersion == a.CredentialVersion
}

func (s *Service) dingTalkWebhook(p dingtalk.Receipt) string {
	webhook := ""
	now := time.Now().UnixMilli()
	if p.Expires > now {
		webhook = s.openDingTalk(p.ID, p.Webhook)
	}
	if webhook == "" {
		st, _ := s.store.Snapshot()
		for i := len(st.DingTalkReceipts) - 1; i >= 0; i-- {
			q := st.DingTalkReceipts[i]
			if q.ID == p.ID {
				break
			}
			if q.Account == p.Account && q.Robot == p.Robot && q.Target.Kind == p.Target.Kind && q.Target.Conversation == p.Target.Conversation && q.Target.Sender == p.Target.Sender && !q.Revoked && q.Expires > now {
				if link := s.openDingTalk(q.ID, q.Webhook); link != "" {
					webhook = link
					break
				}
			}
		}
	}
	return webhook
}

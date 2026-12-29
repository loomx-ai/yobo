package dingtalkchannel

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/productcopy"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

func (s *Service) PrepareMedia() {
	if s.store.SyncRecoveryPending() {
		return
	}
	st, _ := s.store.ReadOnly()
	for _, r := range st.Runs {
		if r.Status != "preparing" || r.DingTalkReceipt == "" || !runCanDeliver(&st, &r) {
			continue
		}
		p := Receipt(&st, r.DingTalkReceipt)
		if p == nil || !RunAllowed(&st, r) {
			_ = s.execution.Status(r.ID, "cancelled", "stopped", "", nil)
			continue
		}
		s.prepareRunMedia(r, *p, *Account(&st, p.Account))
		return
	}
}

func (s *Service) prepareRunMedia(r state.Run, p dingtalk.Receipt, a dingtalk.Account) {
	ctx, cancel := context.WithTimeout(s.ctx, 60*time.Second)
	defer cancel()
	var media []dingtalk.Media
	_ = json.Unmarshal([]byte(s.openDingTalk(p.ID+":media", p.Media)), &media)
	token, tokenErr := s.token(ctx, a)
	files := []state.StoredFile{}
	failed := []string{}
	if len(media) == 0 {
		failed = append(failed, "attachment")
		log.Printf("DingTalk attachment unavailable: run=%s stage=read saved media reference", r.ID)
	}
	budget := int64(40 << 20)
	for _, m := range media {
		if budget <= 0 {
			failed = append(failed, m.Name)
			continue
		}
		if !s.replyAllowed(a, p) {
			break
		}
		limit := min(budget, 20<<20)
		data, name, e := s.client.DownloadAttachment(ctx, token, tokenErr, p.Destination(), m, limit)
		if e != nil {
			log.Printf("DingTalk attachment unavailable: run=%s stage=%s http_status=%d api_code=%q has_picture_code=%t has_direct_url=%t", r.ID, dingtalk.MediaStage(e), dingtalk.HTTPStatus(e), dingtalk.ErrorCode(e), m.PictureCode != "", m.URL != "")
			failed = append(failed, m.Name)
			continue
		}
		budget -= int64(len(data))
		name = dingtalk.AttachmentName(name, m.Type, data)
		file, dest, e := workspace.WriteAttachmentBytes(filepath.Join(s.dataDir, "files"), state.ID(), name, data)
		if e != nil {
			log.Printf("DingTalk attachment unavailable: run=%s stage=save local file", r.ID)
			failed = append(failed, name)
			continue
		}
		file.ConversationID, file.Created = r.ConversationID, state.Now()
		files = append(files, state.StoredFile{File: file, LocalPath: dest, DingTalkExcerpt: s.mediaTools().AttachmentText(ctx, name, data)})
	}
	saved := false
	err := s.store.Update("dingtalk.attachments", r.ConversationID, r.ID, func(st *state.State) error {
		current := st.Run(r.ID)
		receipt := Receipt(st, p.ID)
		if current == nil || current.Status != "preparing" || receipt == nil || s.ctx.Err() != nil || !runCanDeliver(st, current) {
			return nil
		}
		receipt.Media = ""
		if !RunAllowed(st, r) {
			s.execution.SetState(st, current, "cancelled", "stopped", "", nil)
			return nil
		}
		if len(failed) > 0 {
			dingtalk.QueueNotice(&st.DingTalkOutbox, p.ID, "attachments", dingTalkCopy("Could not read these attachments. Check access or resend:")+" "+strings.Join(failed, ", "))
			if current.Goal != "" {
				current.Goal += "\nSome attachments could not be downloaded. Use only the attachments supplied to this run."
			}
		}
		if len(files) == 0 && len(current.Files) == 0 && current.Goal == "" {
			s.execution.SetState(st, current, "completed", current.Phase, "", nil)
			for i := range st.Messages {
				m := &st.Messages[i]
				if m.RunID == r.ID && m.Role == "user" && m.Text == "" {
					m.Text = productcopy.Text(st.Settings.Locale(), "Attachment could not be downloaded.")
					break
				}
			}
			return nil
		}
		if current.Goal == "" {
			current.Goal = "Review the attachments from this DingTalk message."
		}
		ids := append([]string(nil), current.Files...)
		for _, f := range files {
			ids = append(ids, f.ID)
		}
		current.Files = ids
		s.execution.SetState(st, current, "queued", current.Phase, "", nil)
		st.Files = append(st.Files, files...)
		for i := range st.Messages {
			m := &st.Messages[i]
			if m.RunID == r.ID && m.Role == "user" {
				m.Files = ids
			}
		}
		saved = true
		return nil
	})
	if !state.KeepStagedResource(saved, err) {
		for _, f := range files {
			_ = os.Remove(f.LocalPath)
		}
	}
	if saved && err == nil {
		s.execution.Wake()
	}
}

func (s *Service) dingTalkArtifact(p dingtalk.Receipt, id string) *state.StoredFile {
	st, _ := s.store.Snapshot()
	var file *state.StoredFile
	for i := range st.Files {
		f := &st.Files[i]
		r := st.Run(f.RunID)
		if f.ID == id && f.Kind == "artifact" && f.ConversationID == p.Conversation && r != nil && r.Status == "completed" && r.DingTalkReceipt == p.ID && RunAllowed(&st, *r) {
			file = f
			break
		}
	}
	return file
}

func readDingTalkArtifact(file *state.StoredFile) []byte {
	handle, err := os.Open(file.LocalPath)
	if err != nil {
		return nil
	}
	data, err := workspace.ReadLimited(handle, 20<<20)
	if err != nil || len(data) > 20<<20 || hash(string(data)) != file.Checksum {
		return nil
	}
	return data
}

func (s *Service) sendArtifact(ctx context.Context, a dingtalk.Account, p dingtalk.Receipt, id string) (string, bool, dingtalk.SentPart) {
	part := dingtalk.SentPart{}
	file := s.dingTalkArtifact(p, id)
	if file == nil || !s.replyAllowed(a, p) {
		return "revoked", false, part
	}
	data := readDingTalkArtifact(file)
	if data == nil {
		return "failed", false, part
	}
	return s.sender.Artifact(ctx, a, p, file.Name, data, file.DingTalkVoice, s.mediaTools())
}

func (s *Service) mediaTools() dingtalk.MediaTools {
	if s.execution.RuntimePath == nil {
		return dingtalk.MediaTools{}
	}
	return dingtalk.MediaTools{Path: s.execution.RuntimePath()}
}

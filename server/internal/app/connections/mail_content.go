package connections

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

func connAppFromBinding(st *state.State, b connectors.WorkBinding) string {
	if c := st.Connection(b.ConnectionID); c != nil {
		return c.AppID
	}
	return ""
}

func (c *Service) freezeMailAttachments(r state.Run, p *connectors.ConnectorPayload) error {
	if len(p.Attachments) > 10 || len(p.HTML) > 64<<10 || strings.ContainsRune(p.HTML, 0) {
		return errors.New("Invalid mail content")
	}
	total := 0
	for i, attachment := range p.Attachments {
		file, err := c.work.File(attachment.FileID)
		if err != nil || file.ConversationID != r.ConversationID {
			return errors.New("File not found.")
		}
		f, err := os.Open(file.LocalPath)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, connectors.MailAttachmentLimit+1))
		f.Close()
		total += len(data)
		if err != nil || total > connectors.MailAttachmentLimit || hash(string(data)) != file.Checksum {
			return errors.New("The attachment could not be read or is too large.")
		}
		p.Attachments[i] = connectors.ConnectorMailAttachment{FileID: file.ID, Name: filepath.Base(file.Name), ContentType: http.DetectContentType(data), Size: len(data), Checksum: file.Checksum, Data: data}
	}
	return nil
}

func (c *Service) saveMailAttachment(r state.Run, raw []byte) (string, error) {
	var attachment connectors.DownloadedMailAttachment
	if json.Unmarshal(raw, &attachment) != nil || len(attachment.Data) > connectors.MailAttachmentLimit {
		return "", errors.New("The attachment could not be read or is too large.")
	}
	root, err := os.OpenRoot(r.Workdir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir := filepath.Join(".yobo-mail", state.ID())
	if err = root.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := filepath.Base(strings.ReplaceAll(attachment.Name, "\\", "/"))
	if name == "." || name == "/" || strings.ContainsRune(name, 0) || name == "" {
		name = "attachment"
	}
	path := filepath.Join(dir, name)
	if err = root.WriteFile(path, attachment.Data, 0600); err != nil {
		return "", err
	}
	file, err := c.work.Publish(root, r, path, "")
	if err != nil {
		return "", err
	}
	return marshal(map[string]any{"file": file, "path": path, "contentType": attachment.ContentType}), nil
}

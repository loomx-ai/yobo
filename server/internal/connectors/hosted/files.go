package hosted

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
)

type Attachment struct {
	FileID      string `json:"fileId"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int    `json:"size"`
	Checksum    string `json:"checksum"`
}

func (a Attachment) Valid(limit int) bool {
	return a.FileID != "" && a.Size >= 0 && a.Size <= limit
}

func (c Client) Download(ctx context.Context, a Attachment, limit int) ([]byte, error) {
	if !a.Valid(limit) {
		return nil, errors.New("Invalid cloud attachment")
	}
	req, err := c.request(ctx, http.MethodGet, "/files/"+url.PathEscape(a.FileID), nil)
	if err != nil {
		return nil, errors.New("Attachment download failed")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("Attachment download failed")
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil || res.StatusCode != http.StatusOK || len(data) != a.Size {
		return nil, errors.New("Attachment integrity verification failed")
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != a.Checksum {
		return nil, errors.New("Attachment integrity verification failed")
	}
	return data, nil
}

func (c Client) Upload(ctx context.Context, name, contentType, checksum string, data []byte) (string, error) {
	req, err := c.request(ctx, http.MethodPost, "/files", bytes.NewReader(data))
	if err != nil {
		return "", errors.New("Frozen attachment upload did not complete")
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-File-Name", url.PathEscape(name))
	res, err := c.http.Do(req)
	if err != nil {
		return "", errors.New("Frozen attachment upload did not complete")
	}
	defer res.Body.Close()
	var out struct {
		ID       string `json:"id"`
		Checksum string `json:"checksum"`
		Size     int    `json:"size"`
	}
	if res.StatusCode != http.StatusCreated || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&out) != nil ||
		out.ID == "" || out.Checksum != checksum || out.Size != len(data) {
		return "", errors.New("Frozen attachment upload failed")
	}
	return out.ID, nil
}

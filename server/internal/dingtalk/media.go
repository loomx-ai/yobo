package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

var errFileUnavailable = errors.New("DingTalk did not provide access to this file.")

func MediaStage(err error) string {
	var stage *mediaError
	if errors.As(err, &stage) {
		return stage.stage
	}
	return "attachment is unavailable"
}

func InboundMedia(parts []Media, target Target) []Media {
	media := make([]Media, 0, min(len(parts), 10))
	seen := map[[4]string]bool{}
	for _, p := range parts {
		if len(media) == 10 {
			break
		}
		if len(p.PictureCode) > 8192 {
			p.PictureCode = ""
		}
		if len(p.Code) > 8192 {
			p.Code = p.PictureCode
		}
		if target.Staff == "" || len(p.Space) > 256 || len(p.File) > 256 {
			p.Space, p.File = "", ""
		}
		if target.Kind != "group" || target.Staff == "" {
			p.CreatedAt = 0
		}
		if len(p.URL) > 8192 || !validMediaURL(p.URL) {
			p.URL = ""
		}
		if p.Code == "" && p.URL == "" && (p.Space == "" || p.File == "") && p.CreatedAt <= 0 {
			continue
		}
		key := [4]string{p.Code, p.Space, p.File, p.URL}
		if key != [4]string{} && seen[key] {
			continue
		}
		seen[key] = true
		p.Name = truncateRunes(filepath.Base(p.Name), 120)
		if p.Name == "" || p.Name == "." || p.Name == "/" {
			p.Name = "attachment"
		}
		media = append(media, p)
	}
	return media
}

func (c *Client) downloadMedia(ctx context.Context, robot, token string, m Media, limit int64) ([]byte, error) {
	var info struct {
		URL  string `json:"downloadUrl"`
		Data struct {
			URL string `json:"downloadUrl"`
		} `json:"data"`
	}
	err := c.request(ctx, http.MethodPost, api+"/v1.0/robot/messageFiles/download", token, object{"downloadCode": m.Code, "robotCode": robot}, &info)
	if err != nil {
		return nil, &mediaError{stage: "download code exchange", cause: err}
	}
	address := strings.TrimSpace(info.URL)
	if address == "" {
		address = strings.TrimSpace(info.Data.URL)
	}
	if strings.HasPrefix(address, "http://") {
		// DingTalk can return an HTTP OSS link. Use TLS without rewriting its signed path or query.
		address = "https://" + strings.TrimPrefix(address, "http://")
	}
	if !validMediaURL(address) {
		return nil, &mediaError{stage: "download URL missing or outside trusted hosts"}
	}
	return c.fetchMedia(ctx, address, nil, limit)
}

type mediaError struct {
	stage string
	cause error
}

func (e *mediaError) Error() string { return e.stage }
func (e *mediaError) Unwrap() error { return e.cause }

func validMediaURL(address string) bool {
	return validURL(address, "https", "dingtalk.com") || validURL(address, "https", "alicdn.com") || validURL(address, "https", "aliyuncs.com")
}

func (c *Client) fetchMedia(ctx context.Context, address string, headers map[string]string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Follow only verified media redirects. Do not pass the signed URL in Referer.
	client := *c.HTTP
	client.Timeout = 30 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for redirects := 0; redirects <= 3; redirects++ {
		if !validMediaURL(address) {
			return nil, &mediaError{stage: "untrusted media host"}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
		if err != nil {
			return nil, &mediaError{stage: "invalid media URL"}
		}
		for key, value := range headers {
			if key = strings.ToLower(key); strings.HasPrefix(key, "x-oss-") || key == "authorization" || key == "date" {
				req.Header.Set(key, value)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, &mediaError{stage: "media network request"}
		}
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			location := resp.Header.Get("Location")
			next, locErr := req.URL.Parse(location)
			_ = resp.Body.Close()
			if location == "" || locErr != nil || next.String() == address {
				return nil, &mediaError{stage: "invalid media redirect"}
			}
			if !strings.EqualFold(next.Host, req.URL.Host) {
				headers = nil
			}
			address = next.String()
			continue
		case http.StatusOK:
		default:
			_ = resp.Body.Close()
			return nil, &mediaError{stage: "media server response", cause: httpError{resp.StatusCode}}
		}
		defer resp.Body.Close()
		if resp.ContentLength > limit {
			return nil, &mediaError{stage: "media size limit"}
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(data) == 0 || int64(len(data)) > limit {
			return nil, &mediaError{stage: "media body unavailable or outside size limit"}
		}
		return data, nil
	}
	return nil, &mediaError{stage: "too many media redirects"}
}

func (c *Client) UploadMedia(ctx context.Context, token, kind, name string, data []byte) string {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	field, err := form.CreateFormFile("media", name)
	if err != nil {
		return ""
	}
	if _, err = field.Write(data); err != nil || form.Close() != nil {
		return ""
	}
	address := registration + "/media/upload?" + url.Values{"access_token": {token}, "type": {kind}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, address, &body)
	if err != nil {
		return ""
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var result struct {
		Code    int    `json:"errcode"`
		MediaID string `json:"media_id"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&result) != nil || result.Code != 0 {
		return ""
	}
	return strings.TrimSpace(result.MediaID)
}

func (c *Client) DownloadAttachment(ctx context.Context, token string, tokenErr error, to Destination, m Media, limit int64) ([]byte, string, error) {
	checkImage := func(m Media, data []byte, err error) error {
		if err == nil && m.Type == "picture" {
			kind := http.DetectContentType(data)
			if !strings.HasPrefix(kind, "image/") && (strings.HasPrefix(kind, "text/") || kind == "application/pdf") {
				return &mediaError{stage: "response did not contain an image"}
			}
		}
		return err
	}
	var data []byte
	var e error = errFileUnavailable
	name := m.Name
	if tokenErr == nil {
		for _, code := range []string{m.Code, m.PictureCode} {
			if code == "" || len(code) > 8192 {
				continue
			}
			part := m
			part.Code = code
			data, e = c.downloadMedia(ctx, to.Robot, token, part, limit)
			e = checkImage(m, data, e)
			if e == nil || m.Code == m.PictureCode {
				break
			}
		}
	} else {
		e = &mediaError{stage: "app authentication", cause: tokenErr}
	}
	if e != nil && m.URL != "" {
		data, e = c.fetchMedia(ctx, m.URL, nil, limit)
		e = checkImage(m, data, e)
	}
	if e != nil && tokenErr == nil && (m.Space != "" && m.File != "" || m.CreatedAt > 0) {
		var resolved string
		data, resolved, e = c.downloadDrive(ctx, token, to, m, limit)
		if resolved != "" {
			name = truncateRunes(filepath.Base(resolved), 120)
		}
	}
	return data, name, e
}

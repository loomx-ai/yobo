package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/websocket"
)

const api = "https://api.dingtalk.com"
const registration = "https://oapi.dingtalk.com"
const directSendPath = "/v1.0/robot/oToMessages/batchSend"

type object = map[string]any

type Destination struct {
	Kind, Conversation, Staff, Robot string
}

type Client struct {
	HTTP *http.Client
	Dial func(context.Context, *websocket.Config) (*websocket.Conn, error)
}

func NewClient() *Client {
	return &Client{
		HTTP: &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		Dial: func(ctx context.Context, c *websocket.Config) (*websocket.Conn, error) { return c.DialContext(ctx) },
	}
}

func ValidWebhook(address string) bool {
	return validURL(address, "https", "dingtalk.com")
}

func HTTPStatus(err error) int {
	var status httpError
	_ = errors.As(err, &status)
	return status.status
}

func ErrorCode(err error) string {
	var result apiError
	_ = errors.As(err, &result)
	return result.code
}

type httpError struct{ status int }

func (e httpError) Error() string { return http.StatusText(e.status) }

var apiErrorCode = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,96}$`)

type apiError struct {
	httpError
	code string
}

func (e apiError) Unwrap() error { return e.httpError }

func validURL(raw, scheme, domain string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != scheme || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == domain || strings.HasSuffix(host, "."+domain)
}

func (c *Client) request(ctx context.Context, method, address, token string, payload, result any) error {
	data, e := json.Marshal(payload)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(data))
	if e != nil {
		return errors.New("Invalid DingTalk endpoint.")
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("x-acs-dingtalk-access-token", token)
	}
	res, e := c.HTTP.Do(req)
	if e != nil {
		return errors.New("DingTalk network request did not complete.")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		status := httpError{res.StatusCode}
		if req.URL.Path == "/v1.0/robot/messageFiles/download" ||
			req.URL.Path == directSendPath && res.StatusCode == http.StatusBadRequest {
			var fields struct{ Code string }
			_ = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&fields)
			if apiErrorCode.MatchString(fields.Code) {
				return apiError{status, fields.Code}
			}
		}
		return status
	}
	body, e := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(body) > 2<<20 {
		return errors.New("DingTalk response was incomplete.")
	}
	var fields struct {
		ErrCode int   `json:"errcode"`
		Success *bool `json:"success"`
	}
	if json.Unmarshal(body, &fields) != nil {
		return errors.New("DingTalk response was invalid.")
	}
	if fields.ErrCode != 0 || fields.Success != nil && !*fields.Success {
		return httpError{400}
	}
	if result != nil && json.Unmarshal(body, result) != nil {
		return errors.New("DingTalk response was invalid.")
	}
	return nil
}
func (c *Client) AccessToken(ctx context.Context, id, secret string) (string, error) {
	var out struct {
		AccessToken string `json:"accessToken"`
	}
	e := c.request(ctx, http.MethodPost, api+"/v1.0/oauth2/accessToken", "", object{"appKey": id, "appSecret": secret}, &out)
	if e == nil && out.AccessToken == "" {
		e = errors.New("DingTalk did not return an access token.")
	}
	return out.AccessToken, e
}

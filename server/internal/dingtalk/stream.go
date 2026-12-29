package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/net/websocket"
)

const BotTopic = "/v1.0/im/bot/messages/get"

type Frame struct {
	Type    string            `json:"type"`
	Headers map[string]string `json:"headers"`
	Data    string            `json:"data"`
}

func (c *Client) Stream(ctx context.Context, id, secret string, ready func(), receive func(context.Context, Message) error) error {
	var ticket struct{ Endpoint, Ticket string }
	e := c.request(ctx, http.MethodPost, api+"/v1.0/gateway/connections/open", "", object{
		"clientId": id, "clientSecret": secret, "ua": "yobo",
		"subscriptions": []object{{"type": "CALLBACK", "topic": BotTopic}},
	}, &ticket)
	if e != nil {
		return e
	}
	if !validURL(ticket.Endpoint, "wss", "dingtalk.com") || ticket.Ticket == "" {
		return errors.New("DingTalk returned an invalid Stream endpoint.")
	}
	u, _ := url.Parse(ticket.Endpoint)
	q := u.Query()
	q.Set("ticket", ticket.Ticket)
	u.RawQuery = q.Encode()
	config, e := websocket.NewConfig(u.String(), "https://api.dingtalk.com")
	if e != nil {
		return e
	}
	handshake, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ws, e := c.Dial(handshake, config)
	if e != nil {
		return e
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stop()
	ws.MaxPayloadBytes = 1 << 20
	ready()
	for ctx.Err() == nil {
		_ = ws.SetReadDeadline(time.Now().Add(90 * time.Second))
		var f Frame
		if e := websocket.JSON.Receive(ws, &f); e != nil {
			return e
		}
		ack, disconnect := Acknowledge(ctx, f, receive)
		if ack != nil {
			_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if e := websocket.JSON.Send(ws, ack); e != nil {
				return e
			}
		}
		if disconnect {
			return nil
		}
	}
	return ctx.Err()
}

// Acknowledge waits for receive to finish before it reports successful acceptance.
func Acknowledge(ctx context.Context, f Frame, receive func(context.Context, Message) error) (object, bool) {
	id, topic := f.Headers["messageId"], f.Headers["topic"]
	if f.Type == "SYSTEM" && topic == "disconnect" {
		return nil, true
	}
	if id == "" {
		return nil, false
	}
	data := `{"response":null}`
	code := 200
	switch {
	case f.Type == "SYSTEM" && topic == "ping":
		data = f.Data
	case f.Type == "CALLBACK" && topic == BotTopic:
		var msg Message
		if json.Unmarshal([]byte(f.Data), &msg) == nil {
			if err := receive(ctx, msg); err != nil {
				code = 500
			}
		}
	default:
		return nil, false
	}
	return object{"code": code, "headers": object{"messageId": id, "contentType": "application/json"}, "message": http.StatusText(code), "data": data}, false
}

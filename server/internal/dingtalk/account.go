package dingtalk

import (
	"context"
	"net/http"
	"net/url"
	"strings"
)

func (c *Client) GroupBotName(ctx context.Context, token, chat, id string) (string, error) {
	var out struct {
		Robots []struct {
			Code string `json:"robotCode"`
			Name string `json:"name"`
		} `json:"chatbotInstanceVOList"`
	}
	if err := c.request(ctx, http.MethodPost, api+"/v1.0/robot/getBotListInGroup", token, object{"openConversationId": chat}, &out); err != nil {
		return "", err
	}
	for _, robot := range out.Robots {
		name := truncateRunes(strings.TrimSpace(robot.Name), 100)
		if robot.Code == id && name != "" && name != id {
			return name, nil
		}
	}
	return "", nil
}

type Staff struct{ Name, UnionID string }

func (c *Client) Staff(ctx context.Context, token, id string) (Staff, error) {
	var out struct{ Result Staff }
	err := c.request(ctx, http.MethodPost, registration+"/topapi/v2/user/get?access_token="+url.QueryEscape(token), "", object{"userid": id}, &out)
	return out.Result, err
}

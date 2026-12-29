package dingtalk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
)

type CardImage struct{ ID, Name string }

const StructuredTemplate = "675cde2f-f526-40cb-b828-f5b2b57b8b77.schema"

func (c *Client) CreateCard(ctx context.Context, token, template, id string) error {
	params := object{"content": "", "flowStatus": "1"}
	if template == StructuredTemplate {
		params["blockList"], params["copy_content"], params["hasAction"] = "[]", "", "false"
	}
	return c.request(ctx, http.MethodPost, api+"/v1.0/card/instances", token, object{
		"cardTemplateId": template, "outTrackId": id, "callbackType": "STREAM",
		"cardData":              object{"cardParamMap": params},
		"imGroupOpenSpaceModel": object{"supportForward": false}, "imRobotOpenSpaceModel": object{"supportForward": false},
	}, nil)
}

func (c *Client) PublishCard(ctx context.Context, token, id string, to Destination) ([]string, error) {
	body := object{"outTrackId": id, "userIdType": 1}
	if to.Kind == "group" {
		body["openSpaceId"] = "dtv1.card//IM_GROUP." + to.Conversation
		body["imGroupOpenDeliverModel"] = object{"robotCode": to.Robot}
	} else {
		body["openSpaceId"] = "dtv1.card//IM_ROBOT." + to.Staff
		body["imRobotOpenDeliverModel"] = object{"robotCode": to.Robot, "spaceType": "IM_ROBOT"}
	}
	var response struct {
		Result struct {
			Success        *bool
			DeliverResults []struct{ Success *bool }
		}
	}
	var raw json.RawMessage
	if err := c.request(ctx, http.MethodPost, api+"/v1.0/card/instances/deliver", token, body, &raw); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, errors.New("DingTalk response was invalid.")
	}
	if response.Result.Success != nil && !*response.Result.Success {
		return nil, httpError{400}
	}
	for _, r := range response.Result.DeliverResults {
		if r.Success != nil && !*r.Success {
			return nil, httpError{400}
		}
	}
	return DeliveryIDs(raw), nil
}

func (c *Client) UpdateCard(ctx context.Context, token, card, template, text string, done bool, images []CardImage) error {
	streamText := text
	if done && template == StructuredTemplate {
		streamText = ""
	}
	var guid [16]byte
	_, _ = rand.Read(guid[:])
	if err := c.request(ctx, http.MethodPut, api+"/v1.0/card/streaming", token, object{
		"outTrackId": card, "guid": hex.EncodeToString(guid[:]), "key": "content", "content": streamText, "isFull": true, "isFinalize": done, "isError": false,
	}, nil); err != nil {
		return err
	}
	if !done {
		return nil
	}
	params := object{"content": text, "flowStatus": "3"}
	if template == StructuredTemplate {
		blocks := []object{{"type": 0, "markdown": text}}
		for _, image := range images {
			blocks = append(blocks, object{"type": 3, "mediaId": image.ID, "text": image.Name})
		}
		encoded, _ := json.Marshal(blocks)
		params["blockList"], params["copy_content"], params["hasAction"] = string(encoded), text, "false"
	}
	return c.request(ctx, http.MethodPut, api+"/v1.0/card/instances", token, object{
		"outTrackId": card, "cardData": object{"cardParamMap": params},
		"cardUpdateOptions": object{"updateCardDataByKey": true},
	}, nil)
}

func (c *Client) React(ctx context.Context, token string, to Destination, message, action, emotion, id string) error {
	return c.request(ctx, http.MethodPost, api+"/v1.0/robot/emotion/"+action, token, object{
		"robotCode": to.Robot, "openMsgId": message, "openConversationId": to.Conversation, "emotionType": 2,
		"emotionName": emotion, "textEmotion": object{"emotionId": id, "emotionName": emotion, "text": emotion, "backgroundId": "im_bg_1"},
	}, nil)
}

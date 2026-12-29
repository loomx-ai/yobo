package dingtalk

import (
	"encoding/json"
	"slices"
	"strings"
)

type messageIDs struct {
	MessageID       string `json:"messageId"`
	MsgID           string `json:"msgId"`
	OpenMessageID   string `json:"openMessageId"`
	OpenMsgID       string `json:"openMsgId"`
	ProcessQueryKey string `json:"processQueryKey"`
	OutTrackID      string `json:"outTrackId"`
	CardInstanceID  string `json:"cardInstanceId"`
}

func AppendMessageIDs(ids []string, values ...string) []string {
	for _, id := range values {
		if id = strings.TrimSpace(id); id != "" && len(id) <= 512 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (d messageIDs) ids() []string {
	return AppendMessageIDs(nil, d.MessageID, d.MsgID, d.OpenMessageID, d.OpenMsgID, d.ProcessQueryKey, d.OutTrackID, d.CardInstanceID)
}

func DeliveryIDs(raw json.RawMessage) []string {
	var response struct {
		messageIDs
		Result struct {
			messageIDs
			DeliverResults []messageIDs
		}
	}
	_ = json.Unmarshal(raw, &response)
	ids := AppendMessageIDs(response.ids(), response.Result.ids()...)
	for _, d := range response.Result.DeliverResults {
		ids = AppendMessageIDs(ids, d.ids()...)
	}
	return ids
}

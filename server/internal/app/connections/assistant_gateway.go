package connections

import (
	"context"
	"net/http"

	"yobo/server/internal/assistant"
	"yobo/server/internal/connectors/hosted"
	"yobo/server/internal/loomxaccount"
)

func (c *Service) AssistantGateway(ctx context.Context, owner string, command assistant.SyncCommand) (assistant.SyncResult, error) {
	var result assistant.SyncResult
	token, user, err := c.account.Access(ctx)
	if err != nil || owner == "" || owner != user {
		return result, loomxaccount.ErrLogin
	}
	origin, transport := c.account.Gateway()
	client := hosted.New(transport, origin, token)
	if command.Action == "enroll" {
		if err = client.JSON(ctx, http.MethodPost, "/devices", struct{}{}, nil); err != nil {
			return result, err
		}
	}
	err = client.JSON(ctx, http.MethodPost, "/assistant", command, &result)
	return result, err
}

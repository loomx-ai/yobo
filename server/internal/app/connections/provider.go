package connections

import (
	"context"
	"encoding/json"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/hosted"
	"yobo/server/internal/loomxaccount"
)

type Provider interface {
	Begin(context.Context, string, string, connectors.ConnectorLinkInput) (connectors.AuthorizationAttempt, error)
	Check(context.Context, connectors.ConnectorLink) (connectors.Connection, bool, error)
	CancelAttempt(context.Context, connectors.ConnectorLink) error
	Resources(context.Context, connectors.Connection) ([]connectors.ConnectorResource, error)
	Read(context.Context, connectors.Connection, string, connectors.ConnectorPayload) (json.RawMessage, error)
	Inspect(context.Context, connectors.Connection, string, *connectors.ConnectorPayload) (string, error)
	Execute(context.Context, connectors.Connection, string, connectors.ConnectorPayload, string) (connectors.ConnectorReceipt, error)
	Revoke(context.Context, connectors.Connection) error
}

type AccountSession interface {
	Status() loomxaccount.Status
	Begin(context.Context) error
	CancelLogin()
	Authorization() (string, error)
	Logout(context.Context) error
	Close()
}

type Account interface {
	AccountSession
	hosted.GatewayAccount
	WithUser(func(string) error) error
}

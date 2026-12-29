package hosted

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"yobo/server/internal/connectors"
	"yobo/server/internal/loomxaccount"
)

type GatewayAccount interface {
	Access(context.Context) (token, user string, err error)
	Gateway() (string, *http.Client)
}

type Provider struct {
	account GatewayAccount
}

func NewProvider(account GatewayAccount) *Provider {
	return &Provider{account: account}
}

func validConnectorAuthURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Port() == "" && slices.Contains([]string{"accounts.google.com", "github.com"}, u.Hostname())
}
func ValidAuthorizationURL(app, raw string) bool {
	if app == "gmail" || app == "github" {
		return validConnectorAuthURL(raw)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.Contains(host, ".") && net.ParseIP(host) == nil && !strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local")
}
func (p *Provider) requestFor(ctx context.Context, conn connectors.Connection, method, path string, input, out any) error {
	if conn.RemoteID == "" {
		return loomxaccount.ErrLogin
	}
	return p.requestAs(ctx, conn.OwnerID, method, path, input, out)
}

func (p *Provider) clientAs(ctx context.Context, owner string) (Client, error) {
	if owner == "" {
		return Client{}, loomxaccount.ErrLogin
	}
	token, user, err := p.account.Access(ctx)
	if err != nil {
		return Client{}, err
	}
	if user != owner {
		return Client{}, loomxaccount.ErrLogin
	}
	origin, http := p.account.Gateway()
	return New(http, origin, token), nil
}

func (p *Provider) requestAs(ctx context.Context, owner, method, path string, input, out any) error {
	client, err := p.clientAs(ctx, owner)
	if err != nil {
		return err
	}
	if err = client.JSON(ctx, method, path, input, out); errors.Is(err, ErrUnauthorized) {
		return loomxaccount.ErrLogin
	}
	return err
}
func (p *Provider) Begin(ctx context.Context, app, owner string, input connectors.ConnectorLinkInput) (connectors.AuthorizationAttempt, error) {
	var out struct {
		ID  string `json:"id"`
		URL string `json:"authorizationUrl"`
	}
	request := map[string]any{
		"appId": app, "email": input.Email, "authorizationCode": input.AuthorizationCode,
		"alias": input.Alias, "actions": input.Actions, "authType": input.AuthType,
		"credentials": input.Credentials,
	}
	err := p.requestAs(ctx, owner, http.MethodPost, "/connection-attempts", request, &out)
	if err != nil {
		return connectors.AuthorizationAttempt{}, err
	}
	if out.ID == "" || out.URL != "" && !ValidAuthorizationURL(app, out.URL) {
		return connectors.AuthorizationAttempt{}, errors.New("Invalid provider authorization response")
	}
	return connectors.AuthorizationAttempt{ID: out.ID, URL: out.URL}, nil
}
func (p *Provider) Check(ctx context.Context, link connectors.ConnectorLink) (connectors.Connection, bool, error) {
	var out struct {
		Status     string                 `json:"status"`
		Connection *connectors.Connection `json:"connection"`
	}
	err := p.requestAs(ctx, link.OwnerID, "GET", "/connection-attempts/"+url.PathEscape(link.ProviderID), nil, &out)
	if err != nil {
		return connectors.Connection{}, false, err
	}
	if slices.Contains([]string{"canceled", "failed", "expired"}, out.Status) {
		return connectors.Connection{}, false, connectors.AuthorizationEnded(out.Status)
	}
	if out.Status != "connected" || out.Connection == nil {
		return connectors.Connection{}, false, nil
	}
	conn := *out.Connection
	if conn.AppID != link.AppID || conn.ID == "" || conn.Revision < 1 || conn.Subject == "" {
		return connectors.Connection{}, false, errors.New("Cloud account identity was not verified")
	}
	conn.OwnerID = link.OwnerID
	conn.RemoteID = conn.ID
	conn.RemoteRevision = conn.Revision
	return conn, true, nil
}
func (p *Provider) Resources(ctx context.Context, conn connectors.Connection) ([]connectors.ConnectorResource, error) {
	var out []connectors.ConnectorResource
	err := p.requestFor(ctx, conn, "GET", "/connections/"+url.PathEscape(conn.RemoteID)+"/resources", nil, &out)
	return out, err
}
func (p *Provider) Read(ctx context.Context, conn connectors.Connection, action string, input connectors.ConnectorPayload) (json.RawMessage, error) {
	var out json.RawMessage
	err := p.requestFor(ctx, conn, "POST", "/connections/"+url.PathEscape(conn.RemoteID)+"/read", map[string]any{"action": action, "payload": input}, &out)
	if err != nil {
		return nil, err
	}
	if action == "mail_download_attachment" {
		var metadata Attachment
		if json.Unmarshal(out, &metadata) != nil || !metadata.Valid(connectors.MailAttachmentLimit) {
			return nil, errors.New("Invalid cloud attachment")
		}
		client, err := p.clientAs(ctx, conn.OwnerID)
		if err != nil {
			return nil, loomxaccount.ErrLogin
		}
		data, err := client.Download(ctx, metadata, connectors.MailAttachmentLimit)
		if err != nil {
			return nil, err
		}
		out, _ = json.Marshal(connectors.DownloadedMailAttachment{Name: metadata.Name, ContentType: metadata.ContentType, Data: data})
	}
	return out, nil
}
func (p *Provider) upload(ctx context.Context, conn connectors.Connection, attachment connectors.ConnectorMailAttachment) (connectors.ConnectorMailAttachment, error) {
	sum := sha256.Sum256(attachment.Data)
	if len(attachment.Data) != attachment.Size || hex.EncodeToString(sum[:]) != attachment.Checksum {
		return attachment, errors.New("Frozen attachment changed")
	}
	client, err := p.clientAs(ctx, conn.OwnerID)
	if err != nil {
		return attachment, loomxaccount.ErrLogin
	}
	id, err := client.Upload(ctx, attachment.Name, attachment.ContentType, attachment.Checksum, attachment.Data)
	if err != nil {
		return attachment, err
	}
	attachment.RemoteFileID = id
	return attachment, nil
}
func hostedPayload(input connectors.ConnectorPayload) map[string]any {
	input.RequestDigest = ""
	input.RemoteDigest = ""
	input.RemoteBaseline = ""
	input.Attachments = append([]connectors.ConnectorMailAttachment(nil), input.Attachments...)
	for i := range input.Attachments {
		input.Attachments[i].Data = nil
		input.Attachments[i].FileID = input.Attachments[i].RemoteFileID
		input.Attachments[i].RemoteFileID = ""
	}
	raw, _ := json.Marshal(input)
	var payload map[string]any
	_ = json.Unmarshal(raw, &payload)
	return payload
}
func (p *Provider) Inspect(ctx context.Context, conn connectors.Connection, action string, input *connectors.ConnectorPayload) (string, error) {
	for i, attachment := range input.Attachments {
		if attachment.RemoteFileID == "" {
			var err error
			input.Attachments[i], err = p.upload(ctx, conn, attachment)
			if err != nil {
				return "", err
			}
		}
	}
	var out struct {
		Payload  connectors.ConnectorPayload `json:"payload"`
		Baseline string                      `json:"baseline"`
		Digest   string                      `json:"payloadDigest"`
	}
	err := p.requestFor(ctx, conn, "POST", "/connections/"+url.PathEscape(conn.RemoteID)+"/inspect", map[string]any{"action": action, "payload": hostedPayload(*input)}, &out)
	if err != nil {
		return "", err
	}
	if out.Baseline == "" || out.Digest == "" {
		return "", errors.New("Cloud approval content could not be verified")
	}
	requestDigest := input.RequestDigest
	attachments := input.Attachments
	*input = out.Payload
	input.RequestDigest = requestDigest
	input.RemoteDigest = out.Digest
	input.RemoteBaseline = out.Baseline
	for i := range input.Attachments {
		if i < len(attachments) {
			input.Attachments[i].Data = attachments[i].Data
			input.Attachments[i].RemoteFileID = input.Attachments[i].FileID
			input.Attachments[i].FileID = attachments[i].FileID
		}
	}
	return out.Baseline, nil
}
func (p *Provider) Execute(ctx context.Context, conn connectors.Connection, action string, input connectors.ConnectorPayload, intentID string) (connectors.ConnectorReceipt, error) {
	if conn.RemoteID == "" {
		return connectors.ConnectorReceipt{}, connectors.Rejected{Cause: errors.New("Connect this account again after signing in to LoomX")}
	}
	client, err := p.clientAs(ctx, conn.OwnerID)
	if err != nil {
		return connectors.ConnectorReceipt{}, connectors.Rejected{Cause: err}
	}
	request := map[string]any{
		"intentId": intentID, "connectionId": conn.RemoteID, "connectionRevision": conn.RemoteRevision,
		"action": action, "contractVersion": connectors.ActionVersion, "payload": hostedPayload(input),
		"payloadDigest": input.RemoteDigest, "baseline": input.RemoteBaseline,
	}
	var out hostedExecution
	err = client.JSON(ctx, http.MethodPost, "/executions", request, &out)
	// No transport or HTTP failure proves whether a write was submitted. Never retry this POST.
	if err != nil {
		return connectors.ConnectorReceipt{}, errors.New("Cloud execution result is unknown; it will not be resent")
	}
	receipt, confirmed := out.confirmedReceipt()
	if !confirmed {
		return connectors.ConnectorReceipt{}, errors.New("Cloud execution result is unknown; query its receipt before creating another operation")
	}
	if receipt.Status == "failed" {
		return connectors.ConnectorReceipt{}, connectors.Rejected{Cause: errors.New("Cloud connector rejected this operation before completion")}
	}
	return receipt, nil
}

func (p *Provider) CancelAttempt(ctx context.Context, link connectors.ConnectorLink) error {
	var result struct{ Status string }
	err := p.requestAs(ctx, link.OwnerID, "DELETE", "/connection-attempts/"+url.PathEscape(link.ProviderID), nil, &result)
	if err == nil && slices.Contains([]string{"processing", "connected"}, result.Status) {
		return errors.New("Authorization is already finishing. Check the connection before trying again.")
	}
	return err
}

func (p *Provider) Revoke(ctx context.Context, conn connectors.Connection) error {
	// A previous DELETE may have succeeded without returning a response.
	var connections []connectors.Connection
	if err := p.requestFor(ctx, conn, "GET", "/connections", nil, &connections); err != nil {
		return err
	}
	for _, remote := range connections {
		if remote.ID != conn.RemoteID || remote.AppID != conn.AppID {
			continue
		}
		if remote.Status == "disconnected" {
			return nil
		}
		var result struct{ Status string }
		err := p.requestFor(ctx, conn, "DELETE", "/connections/"+url.PathEscape(conn.RemoteID), nil, &result)
		if err != nil {
			return err
		}
		if result.Status == "disconnected" {
			return nil
		}
		break
	}
	return connectors.ErrRevocationPending
}

func (p *Provider) Connections(ctx context.Context, owner string) ([]connectors.RemoteConnection, error) {
	var out []connectors.RemoteConnection
	err := p.requestAs(ctx, owner, http.MethodGet, "/connections", nil, &out)
	return out, err
}

func (p *Provider) Recover(ctx context.Context, owner, intentID string) (connectors.ConnectorReceipt, error) {
	var out hostedExecution
	if err := p.requestAs(ctx, owner, http.MethodPost, "/recovery/executions", map[string]string{"intentId": intentID}, &out); err != nil {
		return connectors.ConnectorReceipt{}, err
	}
	receipt, confirmed := out.confirmedReceipt()
	if out.IntentID != intentID || !confirmed {
		return connectors.ConnectorReceipt{}, errors.New("The cloud result is still unknown.")
	}
	return receipt, nil
}

type hostedExecution struct {
	IntentID string                      `json:"intentId"`
	State    string                      `json:"state"`
	Receipt  connectors.ConnectorReceipt `json:"receipt"`
}

func (out hostedExecution) confirmedReceipt() (connectors.ConnectorReceipt, bool) {
	switch out.State {
	case "succeeded":
		if out.Receipt.ProviderID != "" {
			out.Receipt.Status = "succeeded"
			return out.Receipt, true
		}
	case "rejected_before_dispatch", "failed_confirmed":
		return connectors.ConnectorReceipt{Status: "failed", Summary: "Cloud connector rejected this operation before completion"}, true
	}
	return connectors.ConnectorReceipt{}, false
}

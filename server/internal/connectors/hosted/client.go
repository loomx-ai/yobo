package hosted

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"
)

var ErrUnauthorized = errors.New("Sign in to LoomX to use cloud connectors")

type Client struct {
	http   *http.Client
	origin string
	token  string
}

func New(client *http.Client, origin, token string) Client {
	return Client{http: client, origin: origin, token: token}
}

func (c Client) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+"/v1/yobo"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	return req, nil
}

func (c Client) JSON(ctx context.Context, method, path string, input, out any) error {
	var body io.Reader
	if input != nil {
		raw, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := c.request(ctx, method, path, body)
	if err != nil {
		return err
	}
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *c.http
	client.Timeout = 65 * time.Second
	res, err := client.Do(req)
	if err != nil {
		return errors.New("Cloud connector request did not complete")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return ErrUnauthorized
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return rejection(res.Body)
	}
	if out != nil && json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(out) != nil {
		return errors.New("Invalid cloud connector response")
	}
	return nil
}

func rejection(body io.Reader) error {
	var result struct {
		Error struct{ Code string }
	}
	if json.NewDecoder(io.LimitReader(body, 4096)).Decode(&result) == nil {
		switch result.Error.Code {
		case "tenant_not_provisioned":
			return errors.New("This account has not been enabled for cloud connectors")
		case "provider_not_ready", "unsupported_auth_type":
			return errors.New("This connection method is not available")
		case "invalid_credentials", "credentials_required":
			return errors.New("Check the connection credentials and try again")
		case "invalid_actions":
			return errors.New("Choose tools supported by this connection method")
		case "provider_scope_missing", "action_not_allowed":
			return errors.New("The tool is outside the authorized scope.")
		case "github_authorization_failed":
			return errors.New("GitHub rejected the credential or denied access to the target.")
		case "authorization_in_progress":
			return errors.New("An authorization is already in progress")
		}
	}
	return errors.New("Cloud connector is unavailable or the request was rejected")
}

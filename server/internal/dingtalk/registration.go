package dingtalk

import (
	"context"
	"errors"
	"strings"
)

type Credentials struct {
	Name     string `json:"name"`
	ClientID string `json:"clientId"`
	Secret   string `json:"secret"`
	Bot      string `json:"bot"`
	Replace  string `json:"replace"`
}

func (p Credentials) Normalize() (Credentials, error) {
	p.ClientID, p.Name = strings.TrimSpace(p.ClientID), strings.TrimSpace(p.Name)
	if p.ClientID == "" || strings.TrimSpace(p.Secret) == "" || len(p.ClientID) > 200 || len(p.Secret) > 1000 {
		return p, errors.New("Enter the DingTalk Client ID and Client Secret.")
	}
	return p, nil
}

func (c *Client) VerifyCredentials(ctx context.Context, p Credentials) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	if _, err = c.AccessToken(ctx, p.ClientID, p.Secret); err != nil {
		return errors.New("DingTalk could not verify the credentials. Check the application and try again.")
	}
	return ctx.Err()
}

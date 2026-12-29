package connectors

import (
	"errors"
	"slices"
)

func NormalizeAuthorization(appID string, p *ConnectorLinkInput) error {
	if (p.AuthType == "oauth2" || p.AuthType == "") && len(p.Credentials) != 0 ||
		appID == "github" && p.AuthType == "custom_credential" {
		return errors.New("Invalid connector authorization method")
	}
	if p.AuthType != "" {
		if !slices.Contains([]string{"oauth2", "no_auth", "api_key", "custom_credential"}, p.AuthType) || appID == "126" || appID == "163" {
			return errors.New("Invalid connector authorization method")
		}
		p.Read, p.Send = true, true
	} else if !BuiltIn(appID) {
		return errors.New("Choose a connector authorization method")
	} else if p.Actions != nil {
		if len(p.Actions) == 0 || len(p.Actions) > len(Actions(appID)) {
			return errors.New("Select at least one connector tool")
		}
		p.Read, p.Send = false, false
		for i, action := range p.Actions {
			if !slices.Contains(Actions(appID), action) || slices.Contains(p.Actions[:i], action) {
				return errors.New("Unknown connector action")
			}
			if IsWrite(action) {
				p.Send = true
				if !IsDelivery(action) {
					p.Read = true
				}
			} else {
				p.Read = true
			}
		}
		if (slices.Contains(p.Actions, "mail_reply_message") || slices.Contains(p.Actions, "mail_forward_message")) && !slices.Contains(p.Actions, "mail_read_message") {
			return errors.New("Reply also requires reading the original message")
		}
	}
	if len(p.Alias) > 100 || len(p.AuthorizationCode) > 512 || (!p.Read && !p.Send) {
		return errors.New("Select reading or sending and provide a short alias")
	}
	return nil
}

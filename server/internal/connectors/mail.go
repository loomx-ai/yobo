package connectors

import (
	"errors"
	"slices"
	"strings"
)

const MailAttachmentLimit = 20 << 20

func MailRecipients(p ConnectorPayload) []string {
	out := []string{}
	for _, value := range append(append([]string{p.To}, p.CC...), p.BCC...) {
		for _, address := range strings.Split(value, ",") {
			if address != "" && !slices.Contains(out, address) {
				out = append(out, address)
			}
		}
	}
	return out
}
func NormalizeMailRecipients(p *ConnectorPayload, app string) error {
	if app == "gmail" {
		to, err := NormalizeAddress(p.To)
		p.To = to
		return err
	}
	normalize := func(values []string) ([]string, error) {
		out := []string{}
		for _, value := range values {
			for _, v := range strings.Split(value, ",") {
				address, err := NormalizeAddress(strings.TrimSpace(strings.ToLower(v)))
				if err != nil {
					return nil, err
				}
				if !slices.Contains(out, address) {
					out = append(out, address)
				}
			}
		}
		return out, nil
	}
	to, err := normalize([]string{p.To})
	if err != nil {
		return err
	}
	p.To = strings.Join(to, ",")
	p.CC, err = normalize(p.CC)
	if err != nil {
		return err
	}
	p.BCC, err = normalize(p.BCC)
	if err != nil {
		return err
	}
	if len(MailRecipients(*p)) > 20 {
		return errors.New("Permission selection is too large")
	}
	return nil
}

type DownloadedMailAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Data        []byte `json:"data"`
}

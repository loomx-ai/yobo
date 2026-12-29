package connectors

import (
	"encoding/base64"
	"encoding/json"
	"errors"

	"yobo/server/internal/secrets"
)

func SealPayload(vault *secrets.Vault, id string, payload ConnectorPayload) (string, error) {
	plain, _ := json.Marshal(payload)
	sealed, err := vault.Seal(id, plain)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}
func OpenPayload(vault *secrets.Vault, intent ConnectorIntent) (ConnectorPayload, error) {
	var payload ConnectorPayload
	b, err := base64.StdEncoding.DecodeString(intent.SealedPayload)
	if err != nil {
		return payload, errors.New("Approval content unavailable")
	}
	plain, err := vault.Open(intent.ID, b)
	if err != nil {
		return payload, err
	}
	err = json.Unmarshal(plain, &payload)
	return payload, err
}

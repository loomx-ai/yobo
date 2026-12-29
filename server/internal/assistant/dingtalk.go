package assistant

import "time"

type DingTalkTarget struct {
	AccountID         string    `json:"accountId"`
	ReceiptID         string    `json:"receiptId"`
	Robot             string    `json:"robot"`
	Org               string    `json:"org"`
	Owner             string    `json:"owner"`
	Staff             string    `json:"staff"`
	Chat              string    `json:"chat"`
	CredentialVersion string    `json:"credentialVersion"`
	Version           string    `json:"version"`
	ObservationSince  time.Time `json:"observationSince,omitempty"`
}

type DingTalkTargetView struct {
	AccountID   string `json:"accountId"`
	ReceiptID   string `json:"receiptId"`
	AccountName string `json:"accountName"`
	Recipient   string `json:"recipient"`
	Status      string `json:"status"`
}

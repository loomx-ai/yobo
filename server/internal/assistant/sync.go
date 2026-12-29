package assistant

import "time"

type QuietHours struct {
	TimeZone   string `json:"timeZone"`
	QuietStart string `json:"quietStart"`
	QuietEnd   string `json:"quietEnd"`
}

type SyncedItem struct {
	ID          string `json:"id"`
	Version     int    `json:"version"`
	Status      Status `json:"status"`
	CheckAt     string `json:"checkAt,omitempty"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
	EvidenceKey string `json:"evidenceKey,omitempty"`
}

type SyncedDelivery struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	ReceiptID string `json:"receiptId,omitempty"`
	Epoch     int64  `json:"epoch,omitempty"`
}

type SyncCommand struct {
	Action           string          `json:"action"`
	Scopes           []string        `json:"scopes,omitempty"`
	Epoch            int64           `json:"epoch,omitempty"`
	ExpectedRevision *int64          `json:"expectedRevision,omitempty"`
	Preferences      *QuietHours     `json:"preferences,omitempty"`
	Items            *[]SyncedItem   `json:"items,omitempty"`
	Delivery         *SyncedDelivery `json:"delivery,omitempty"`
}

type SyncResult struct {
	Enabled     bool             `json:"enabled"`
	Enrolled    bool             `json:"enrolled"`
	Scopes      []string         `json:"scopes"`
	Epoch       int64            `json:"epoch"`
	Revision    int64            `json:"revision"`
	Mine        bool             `json:"mine"`
	ExpiresAt   time.Time        `json:"expiresAt"`
	Preferences *QuietHours      `json:"preferences"`
	Items       []SyncedItem     `json:"items"`
	Deliveries  []SyncedDelivery `json:"deliveries"`
	Admitted    bool             `json:"admitted"`
}

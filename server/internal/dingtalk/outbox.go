package dingtalk

import (
	"errors"
	"slices"
)

func QueueNotice(outbox *[]Delivery, receipt, id, text string) {
	QueueDelivery(outbox, receipt, id, text, Delivery{Kind: "notice"})
}

func QueueDelivery(outbox *[]Delivery, receipt, id, text string, d Delivery) *Delivery {
	id = receipt + ":" + id
	for _, existing := range *outbox {
		if existing.ID == id {
			return nil
		}
	}
	return appendDelivery(outbox, receipt, id, text, d)
}

func IndexDeliveries(outbox *[]Delivery) func(receipt, id, text string, d Delivery) *Delivery {
	known := make(map[string]struct{}, len(*outbox))
	for _, d := range *outbox {
		known[d.ID] = struct{}{}
	}
	return func(receipt, id, text string, d Delivery) *Delivery {
		id = receipt + ":" + id
		if _, exists := known[id]; exists {
			return nil
		}
		known[id] = struct{}{}
		return appendDelivery(outbox, receipt, id, text, d)
	}
}

func appendDelivery(outbox *[]Delivery, receipt, id, text string, d Delivery) *Delivery {
	d.ID, d.Receipt, d.Text, d.State = id, receipt, text, "pending"
	*outbox = append(*outbox, d)
	return &(*outbox)[len(*outbox)-1]
}

func (a *Account) RevokeReceipts(receipts []Receipt, workspaceChanged bool) {
	for i := range receipts {
		p := &receipts[i]
		if p.Account == a.ID && !p.Revoked && (workspaceChanged && p.Run != "" || !a.AllowsDestination(p.Target)) {
			p.Revoked = true
		}
	}
}

func (a *Account) AllowsDelivery(p *Receipt) bool {
	return p != nil && !p.Revoked && a.AllowsDestination(p.Target) && a.ClientID == p.Robot
}

func RetryDelivery(outbox []Delivery, receipts []Receipt, accounts []Account, id string) error {
	for i := range outbox {
		d := &outbox[i]
		if d.ID != id || d.State != "failed" {
			continue
		}
		j := slices.IndexFunc(receipts, func(p Receipt) bool { return p.ID == d.Receipt })
		if j < 0 {
			break
		}
		p := &receipts[j]
		k := slices.IndexFunc(accounts, func(a Account) bool { return a.ID == p.Account })
		if k < 0 || !accounts[k].AllowsDelivery(p) {
			break
		}
		d.State, d.FailureReason = "pending", ""
		return nil
	}
	return errors.New("Only a confirmed failed delivery can be resent.")
}

func RecoverDeliveries(outbox []Delivery, receipts []Receipt) {
	for i := range outbox {
		if outbox[i].State == "sending" {
			outbox[i].State = "unknown"
		}
	}
	for i := range receipts {
		if receipts[i].CardState == "publishing" {
			receipts[i].CardState = "unknown"
		}
	}
}

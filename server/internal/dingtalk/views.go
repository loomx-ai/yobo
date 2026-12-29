package dingtalk

import (
	"errors"
	"time"
)

type NotificationTarget struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Chat     string `json:"chat"`
	Verified bool   `json:"verified"`
}

type BindingCandidate struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Identity string `json:"identity"`
}

type Conversation struct {
	ID     string `json:"id"`
	Bot    string `json:"bot"`
	Kind   string `json:"kind"`
	Sender string `json:"sender"`
	Chat   string `json:"chat"`
}

type ConversationHistory struct {
	Conversation
	AccountID string `json:"accountId"`
	SenderID  string `json:"senderId,omitempty" public:"-"`
}

func (p Receipt) ConversationHistory() ConversationHistory {
	return ConversationHistory{
		Conversation: Conversation{ID: p.Conversation, Bot: p.Bot, Kind: p.Target.Kind, Sender: p.Target.Staff, Chat: p.Target.Conversation},
		AccountID:    p.Account,
		SenderID:     p.Target.Sender,
	}
}

func (a *Account) CanBind(p *Receipt, at time.Time) bool {
	if a == nil || a.Disabled || a.Owner != "" || p == nil || p.Revoked || p.Account != a.ID || p.BindingVersion != a.CredentialVersion {
		return false
	}
	received, err := time.Parse(time.RFC3339Nano, p.BindingAt)
	return err == nil && received.Add(10*time.Minute).After(at)
}

func (a *Account) BindOwner(p *Receipt, at time.Time) error {
	if !a.CanBind(p, at) {
		return errors.New("This sender is no longer available. Send a new private message and try again.")
	}
	a.Owner, a.Org, a.LastDecision = p.Target.Sender, p.Target.Org, "verified"
	return nil
}

func (a *Account) BindingCandidates(receipts []Receipt, at time.Time) []BindingCandidate {
	candidates := []BindingCandidate{}
	if a.Disabled || a.Owner != "" {
		return candidates
	}
	seen := map[[2]string]bool{}
	for i := len(receipts) - 1; i >= 0 && len(candidates) < 5; i-- {
		r := &receipts[i]
		key := [2]string{r.Target.Org, r.Target.Sender}
		if !a.CanBind(r, at) || seen[key] {
			continue
		}
		seen[key] = true
		identity := r.Target.Staff
		if identity == "" {
			identity = r.Target.Sender
		}
		candidates = append(candidates, BindingCandidate{ID: r.ID, Name: r.BindingName, Identity: identity})
	}
	return candidates
}

func (a *Account) CanNotify(p *Receipt) bool {
	return p != nil && p.Account == a.ID && !p.Revoked && p.Run != "" && a.AllowsDestination(p.Target) &&
		(p.Target.Kind == "group" || p.Target.Sender == a.Owner && p.Target.Staff != "")
}

func (a *Account) ChannelHistory(receipts []Receipt, history []ConversationHistory) ([]Conversation, []NotificationTarget) {
	conversations := []Conversation{}
	targets := []NotificationTarget{}
	targetIndex := map[string]int{}
	seen := map[string]bool{}
	for _, receipt := range receipts {
		if receipt.Account != a.ID {
			continue
		}
		if a.CanNotify(&receipt) {
			target := NotificationTarget{ID: receipt.ID, Kind: receipt.Target.Kind, Chat: receipt.Target.Conversation, Verified: receipt.Proactive}
			if at, ok := targetIndex[target.Chat]; !ok {
				targetIndex[target.Chat] = len(targets)
				targets = append(targets, target)
			} else if target.ID == a.NotifyReceipt || targets[at].ID != a.NotifyReceipt && !targets[at].Verified && target.Verified {
				targets[at] = target
			}
		}
		if receipt.Conversation != "" && !seen[receipt.Conversation] {
			seen[receipt.Conversation] = true
			conversations = append(conversations, receipt.ConversationHistory().Conversation)
		}
	}
	for _, row := range history {
		if row.AccountID == a.ID && row.ID != "" && !seen[row.ID] {
			seen[row.ID] = true
			conversations = append(conversations, row.Conversation)
		}
	}
	return conversations, targets
}

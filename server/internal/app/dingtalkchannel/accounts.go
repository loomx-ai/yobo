package dingtalkchannel

import (
	"context"
	"errors"
	"slices"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
)

func PublicAccount(a dingtalk.Account) dingtalk.Account {
	a.CredentialVersion = ""
	a.Rules = publicList(slices.Clone(a.Rules))
	a.Groups = publicList(slices.Clone(a.Groups))
	for i := range a.Groups {
		a.Groups[i].Members = slices.Clone(a.Groups[i].Members)
	}
	a.Members = publicList(slices.Clone(a.Members))
	a.NotifyRoutines = slices.Clone(a.NotifyRoutines)
	return a
}

func (s *Service) Connect(ctx context.Context, p dingtalk.Credentials) (dingtalk.Account, error) {
	if err := s.client.VerifyCredentials(ctx, p); err != nil {
		return dingtalk.Account{}, err
	}
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	return s.connectLocked(p)
}

func (s *Service) connectLocked(p dingtalk.Credentials) (dingtalk.Account, error) {
	var err error
	p, err = p.Normalize()
	if err != nil {
		return dingtalk.Account{}, err
	}
	st, _ := s.store.Snapshot()
	next := dingtalk.Account{ID: state.ID(), Name: truncateRunes(p.Name, 100), ClientID: p.ClientID, CredentialVersion: state.ID(), Access: "owner", DefaultBot: p.Bot}
	var old dingtalk.Account
	if p.Replace == "" {
		if id := st.DingTalkRegistrationID(p.ClientID); id != "" && Account(&st, id) == nil {
			next.ID = id
		}
	} else {
		existing := Account(&st, p.Replace)
		if existing == nil {
			return next, errDingTalkAccount
		}
		if !st.DingTalkOwned(existing) || st.DingTalkMigrationFrozen(existing.ID) ||
			existing.ClientID != p.ClientID && st.DingTalkAwaitingOnline(existing) {
			return next, state.ErrMigrationLocked
		}
		old = *existing
		if old.ClientID == p.ClientID {
			next = old
			next.CredentialVersion, next.Disabled = state.ID(), false
			if p.Name != "" {
				next.Name = truncateRunes(p.Name, 100)
			}
		} else {
			next.DefaultBot = old.DefaultBot
		}
	}
	for _, a := range st.DingTalkAccounts {
		if a.ClientID == next.ClientID && a.ID != next.ID && st.DingTalkOwned(&a) {
			return dingtalk.Account{}, errors.New("This DingTalk robot already has an account. Open it in Chat channels.")
		}
	}
	if next.Name == "" {
		next.Name = next.ClientID
	}
	if next.DefaultBot != "" && st.Bot(next.DefaultBot) == nil {
		return next, errors.New("Bot not found.")
	}
	if !st.DingTalkRegistrationAllowed(next) {
		return dingtalk.Account{}, state.ErrMigrationDingTalkConflict
	}
	if e := s.secrets.Set(dingTalkCredentialKey(next), p.Secret); e != nil {
		return dingtalk.Account{}, errors.New("System credential storage is unavailable.")
	}
	var recorded bool
	e := s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		if !st.DingTalkRegistrationAllowed(next) {
			return state.ErrMigrationDingTalkConflict
		}
		if old.ID != "" {
			existing := Account(st, old.ID)
			if !st.DingTalkOwned(existing) || st.DingTalkMigrationFrozen(old.ID) ||
				old.ClientID != next.ClientID && st.DingTalkAwaitingOnline(existing) {
				return state.ErrMigrationLocked
			}
		}
		if current := Account(st, next.ID); current != nil {
			*current = next
		} else {
			if old.ID != "" {
				current := Account(st, old.ID)
				current.Disabled = true
				current.RevokeReceipts(st.DingTalkReceipts, false)
				// Old history and receipts retain their identity and can be inspected.
			}
			st.DingTalkAccounts = append(st.DingTalkAccounts, next)
		}
		recorded = true
		return nil
	})
	if e != nil {
		if !state.KeepStagedResource(recorded, e) {
			_ = s.secrets.Delete(dingTalkCredentialKey(next))
		}
		return next, e
	}
	if old.ID != "" {
		_ = s.secrets.Delete(dingTalkCredentialKey(old))
	}
	s.execution.Wake()
	return next, nil
}

func (s *Service) Save(id string, p dingtalk.Settings) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		a := Account(st, id)
		if a == nil {
			return errDingTalkAccount
		}
		if !st.DingTalkOwned(a) || st.DingTalkMigrationFrozen(a.ID) {
			return state.ErrMigrationLocked
		}
		workspaceChanged := a.Workspace != p.Workspace
		if err := p.Apply(a, func(id string) bool { return st.Bot(id) != nil }, state.ID); err != nil {
			return err
		}
		a.RevokeReceipts(st.DingTalkReceipts, workspaceChanged)
		return nil
	})
}

type DingTalkDeliveryStatus struct {
	ID                 string `json:"id"`
	Conversation       string `json:"conversation"`
	State              string `json:"state"`
	MessageID          string `json:"messageId,omitempty"`
	FileID             string `json:"fileId,omitempty"`
	FailureReason      string `json:"failureReason,omitempty"`
	CanRetry           bool   `json:"canRetry,omitempty"`
	NotificationTarget string `json:"notificationTarget,omitempty"`
}

type DingTalkChannel struct {
	Account           dingtalk.Account              `json:"account"`
	Status            string                        `json:"status"`
	Warnings          []string                      `json:"warnings"`
	Conversations     []dingtalk.Conversation       `json:"conversations"`
	Deliveries        []DingTalkDeliveryStatus      `json:"deliveries"`
	Targets           []dingtalk.NotificationTarget `json:"targets"`
	BindingCandidates []dingtalk.BindingCandidate   `json:"bindingCandidates"`
}

func (s *Service) BindOwner(account, candidate string) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	return s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		a := Account(st, account)
		p := Receipt(st, candidate)
		if a != nil && (!st.DingTalkOwned(a) || st.DingTalkMigrationFrozen(a.ID)) {
			return state.ErrMigrationLocked
		}
		return a.BindOwner(p, time.Now())
	})
}

func publicList[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}

func (s *Service) Channels() []DingTalkChannel {
	st, _ := s.store.ReadOnly()
	accounts := []DingTalkChannel{}
	deliveriesByReceipt := dingTalkDeliveryStatuses(st)
	statusByAccount := s.listeners.Status()
	receiptsByAccount := make(map[string][]dingtalk.Receipt)
	for _, receipt := range st.DingTalkReceipts {
		receiptsByAccount[receipt.Account] = append(receiptsByAccount[receipt.Account], receipt)
	}
	for _, p := range st.DingTalkAccounts {
		receipts := receiptsByAccount[p.ID]
		status := statusByAccount[p.ID]
		if !st.DingTalkOwned(&p) {
			p.Disabled, status = true, "migrated"
			if st.DingTalkNeedsOwnershipReview(p) {
				status = "migration_recovery"
			}
		} else if p.Disabled {
			status = "offline"
		} else if status == "" {
			status = "connecting"
		}
		candidates := p.BindingCandidates(receipts, time.Now())
		conversations, targets := p.ChannelHistory(receipts, st.DingTalkHistory)
		deliveries := []DingTalkDeliveryStatus{}
		for _, receipt := range receipts {
			deliveries = append(deliveries, deliveriesByReceipt[receipt.ID]...)
		}
		accounts = append(accounts, DingTalkChannel{Account: PublicAccount(p), Status: status, Warnings: dingtalk.RuleWarnings(p.Rules), Conversations: conversations, Deliveries: deliveries, Targets: targets, BindingCandidates: candidates})
	}
	return accounts
}

func (s *Service) Match(id string, t dingtalk.Target) (dingtalk.Match, error) {
	st, _ := s.store.Snapshot()
	account := Account(&st, id)
	if account == nil {
		return dingtalk.Match{}, errDingTalkAccount
	}
	t.Org = account.Org
	if t.Sender == "" {
		t.Sender = t.Staff
	}
	return account.Match(t, func(id string) bool { return st.Bot(id) != nil }), nil
}

func (s *Service) VerifyTemplate(ctx context.Context, id, template string) error {
	st, _ := s.store.Snapshot()
	account := Account(&st, id)
	if !st.DingTalkAvailable(account) {
		return errDingTalkAccount
	}
	if template == "" || len(template) > 160 {
		return errors.New("Enter an AI card template ID.")
	}
	token, e := s.token(ctx, *account)
	if e == nil {
		e = s.client.CreateCard(ctx, token, template, "yobo-"+state.ID())
	}
	return e
}

func (s *Service) SetNotifications(id, targetID string, test bool, routineIDs []string) error {
	return s.store.Update("dingtalk.notifications", "", "", func(st *state.State) error {
		channel := Account(st, id)
		if !st.DingTalkAvailable(channel) || st.DingTalkMigrationFrozen(id) {
			return errDingTalkAccount
		}
		if targetID == "" && !test && len(routineIDs) == 0 {
			channel.NotifyReceipt, channel.NotifyRoutines = "", nil
			return nil
		}
		target := Receipt(st, targetID)
		if !channel.CanNotify(target) {
			return errors.New("Choose a verified private chat or enabled group.")
		}
		if test {
			const id = "notification_test"
			if dingtalk.QueueDelivery(&st.DingTalkOutbox, target.ID, id, dingTalkCopy("Yobo \u00b7 DingTalk notification test"), dingtalk.Delivery{Kind: id, Proactive: true}) == nil {
				_ = dingtalk.RetryDelivery(st.DingTalkOutbox, st.DingTalkReceipts, st.DingTalkAccounts, target.ID+":"+id)
			}
			return nil
		}
		if !target.Proactive {
			return errors.New("Verify proactive delivery to this chat first.")
		}
		for _, id := range routineIDs {
			if !slices.ContainsFunc(st.Routines, func(r routines.Routine) bool { return r.ID == id && !r.Deleted }) {
				return errors.New("Routine not found.")
			}
			for _, other := range st.DingTalkAccounts {
				if other.ID != channel.ID && st.DingTalkAvailable(&other) && slices.Contains(other.NotifyRoutines, id) {
					return errors.New("This routine already has a DingTalk notification channel.")
				}
			}
		}
		channel.NotifyReceipt, channel.NotifyRoutines = targetID, routineIDs
		return nil
	})
}

func (s *Service) Disconnect(id string) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	var account dingtalk.Account
	e := s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		p := Account(st, id)
		if p == nil {
			return errDingTalkAccount
		}
		if !st.DingTalkOwned(p) || st.DingTalkMigrationFrozen(p.ID) || st.DingTalkAwaitingOnline(p) {
			return state.ErrMigrationLocked
		}
		p.Disabled = true
		account = *p
		p.RevokeReceipts(st.DingTalkReceipts, false)
		return nil
	})
	if e == nil {
		_ = s.secrets.Delete(dingTalkCredentialKey(account))
	}
	return e
}

func (s *Service) Delete(id string) error {
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	st, _ := s.store.Snapshot()
	account := Account(&st, id)
	if account == nil {
		return errDingTalkAccount
	}
	if !st.DingTalkOwned(account) || st.DingTalkAwaitingOnline(account) {
		return state.ErrMigrationLocked
	}
	if !account.Disabled {
		return errors.New("Disconnect the DingTalk robot before deleting it.")
	}
	if err := s.secrets.Delete(dingTalkCredentialKey(*account)); err != nil {
		return errors.New("Could not remove the DingTalk credential from system storage.")
	}
	err := s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		st.DingTalkAccounts = slices.DeleteFunc(st.DingTalkAccounts, func(account dingtalk.Account) bool { return account.ID == id })
		return nil
	})
	if err == nil {
		s.listeners.Forget(id)
	}
	return err
}

func (s *Service) Retry(id string) error {
	return s.store.Update("dingtalk.delivery", "", "", func(st *state.State) error {
		for _, d := range st.DingTalkOutbox {
			if d.ID == id && d.Kind == assistantNotice && st.Assistant.SyncEnabled {
				return errors.New("This delivery needs a new device coordination receipt.")
			}
			if d.ID == id && !assistantDeliveryAllowed(st, d, time.Now()) {
				return errors.New("This reminder can no longer be delivered.")
			}
		}
		return dingtalk.RetryDelivery(st.DingTalkOutbox, st.DingTalkReceipts, activeDingTalkAccounts(st), id)
	})
}

func (s *Service) Reconnect(id string) { s.listeners.Reconnect(id) }

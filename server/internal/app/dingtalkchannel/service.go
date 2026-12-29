package dingtalkchannel

import (
	"context"
	"errors"
	"sync"
	"time"

	"yobo/server/internal/dingtalk"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
)

type Service struct {
	store     *state.Store
	dataDir   string
	execution Execution
	secrets   *secrets.Vault
	client    *dingtalk.Client
	sender    dingtalk.Sender
	ctx       context.Context
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	changeMu  sync.Mutex
	listeners *dingtalk.Listeners

	idleDeliverySequence int64
}

func New(parent context.Context, store *state.Store, dataDir string, secrets *secrets.Vault, client *dingtalk.Client, execution Execution) *Service {
	ctx, cancel := context.WithCancel(parent)
	s := &Service{
		store: store, dataDir: dataDir, execution: execution,
		ctx: ctx, cancel: cancel, secrets: secrets, client: client,
	}
	s.listeners = dingtalk.NewListeners(s.client, s.secret, s.Accept, s.saveRobotName)
	s.sender = dingtalk.Sender{
		Client: s.client, Token: s.token, Allowed: s.replyAllowed, Webhook: s.dingTalkWebhook,
		SaveCard: s.cardState, ID: state.ID, Continued: dingTalkCopy("Continued"),
	}
	return s
}

func dingTalkCredentialKey(a dingtalk.Account) string {
	return "dingtalk:" + a.ID + ":" + a.CredentialVersion
}

func (s *Service) secret(a dingtalk.Account) (string, error) {
	return s.secrets.Get(dingTalkCredentialKey(a))
}

func (s *Service) token(ctx context.Context, a dingtalk.Account) (string, error) {
	st := s.store.BusinessView()
	current := Account(&st, a.ID)
	if !st.DingTalkAvailable(current) || current.CredentialVersion != a.CredentialVersion || st.DingTalkMigrationFrozen(a.ID) {
		return "", errors.New("DingTalk access was revoked.")
	}
	secret, e := s.secret(a)
	if e != nil {
		return "", errors.New("DingTalk credential is unavailable.")
	}
	return s.client.AccessToken(ctx, a.ClientID, secret)
}

func (s *Service) Start() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.store.Update("dingtalk.recovered", "", "", func(st *state.State) error {
			dingtalk.RecoverDeliveries(st.DingTalkOutbox, st.DingTalkReceipts)
			return nil
		})
		s.listeners.Run(s.ctx, func() []dingtalk.Account {
			st := s.store.BusinessView()
			return activeDingTalkAccounts(&st)
		})
	}()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				s.Deliver()
			}
		}
	}()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-tick.C:
				s.PrepareMedia()
			}
		}
	}()
}

func (s *Service) Close() { s.cancel(); s.wg.Wait() }

func (s *Service) saveRobotName(a dingtalk.Account, chat, name string) {
	_ = s.store.Update("dingtalk.account", "", "", func(st *state.State) error {
		current := Account(st, a.ID)
		if !st.DingTalkAvailable(current) || current.CredentialVersion != a.CredentialVersion || current.Name != "" && current.Name != current.ClientID {
			return nil
		}
		if g := current.Group(chat); g != nil && g.Enabled {
			current.Name = name
		}
		return nil
	})
}

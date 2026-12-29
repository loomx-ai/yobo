package dingtalk

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

type streamListener struct {
	version string
	ctx     context.Context
	stop    context.CancelFunc
	done    chan struct{}
}

// Listeners keeps one stream connection per enabled robot.
type Listeners struct {
	client     *Client
	secret     func(Account) (string, error)
	receive    func(context.Context, Account, Message) error
	saveName   func(Account, string, string)
	mu         sync.Mutex
	listeners  map[string]*streamListener
	status     map[string]string
	nameProbes map[string]string
}

func NewListeners(client *Client, secret func(Account) (string, error), receive func(context.Context, Account, Message) error, saveName func(Account, string, string)) *Listeners {
	return &Listeners{
		client: client, secret: secret, receive: receive, saveName: saveName,
		listeners: map[string]*streamListener{}, status: map[string]string{}, nameProbes: map[string]string{},
	}
}

func (s *Listeners) Status() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.status)
}

func (s *Listeners) Reconnect(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.listeners[id]; l != nil {
		l.stop()
	}
}

func (s *Listeners) StopAndWait(ctx context.Context, id string) error {
	s.mu.Lock()
	l := s.listeners[id]
	if l != nil {
		l.stop()
	}
	s.mu.Unlock()
	if l == nil {
		return nil
	}
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Listeners) ConnectionStatus(id, version string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.listeners[id]
	if l == nil || l.version != version || l.ctx.Err() != nil {
		return ""
	}
	return s.status[id]
}

func (s *Listeners) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.nameProbes, id)
}

func (s *Listeners) Run(ctx context.Context, accounts func() []Account) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var workers sync.WaitGroup
	defer workers.Wait()
	for ctx.Err() == nil {
		s.reconcile(ctx, accounts, &workers)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Listeners) reconcile(ctx context.Context, snapshot func() []Account, workers *sync.WaitGroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Fetch ownership under the same lock used to stop a retired listener.
	accounts := snapshot()
	for id, l := range s.listeners {
		i := slices.IndexFunc(accounts, func(a Account) bool { return a.ID == id })
		if i < 0 || accounts[i].Disabled || accounts[i].CredentialVersion != l.version {
			l.stop()
		}
		select {
		case <-l.done:
			delete(s.listeners, id)
			delete(s.status, id)
		default:
		}
	}
	for _, a := range accounts {
		if ctx.Err() == nil && !a.Disabled && s.status[a.ID] == "online" &&
			(a.Name == "" || a.Name == a.ClientID) && s.nameProbes[a.ID] != a.CredentialVersion {
			for _, group := range a.Groups {
				if !group.Enabled {
					continue
				}
				s.nameProbes[a.ID] = a.CredentialVersion
				workers.Go(func() { s.LookupRobotName(ctx, a, group.ID) })
				break
			}
		}
		if a.Disabled || s.listeners[a.ID] != nil {
			continue
		}
		child, cancel := context.WithCancel(ctx)
		l := &streamListener{version: a.CredentialVersion, ctx: child, stop: cancel, done: make(chan struct{})}
		s.listeners[a.ID], s.status[a.ID] = l, "connecting"
		workers.Go(func() {
			defer cancel()
			defer close(l.done)
			s.listen(child, a)
		})
	}
}

func (s *Listeners) LookupRobotName(ctx context.Context, a Account, chat string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	secret, err := s.secret(a)
	if err != nil {
		return
	}
	token, err := s.client.AccessToken(ctx, a.ClientID, secret)
	if err != nil {
		return
	}
	name, err := s.client.GroupBotName(ctx, token, chat, a.ClientID)
	if err == nil && name != "" {
		s.saveName(a, chat, name)
	}
}

func (s *Listeners) setStatus(id, state string) {
	s.mu.Lock()
	s.status[id] = state
	s.mu.Unlock()
}

func (s *Listeners) listen(ctx context.Context, a Account) {
	for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
		secret, e := s.secret(a)
		if e != nil {
			s.setStatus(a.ID, "credentials_required")
		} else {
			e = s.client.Stream(ctx, a.ClientID, secret, func() { delay = time.Second; s.setStatus(a.ID, "online") }, func(ctx context.Context, msg Message) error {
				return s.receive(ctx, a, msg)
			})
			status := HTTPStatus(e)
			switch {
			case ctx.Err() != nil:
				return
			case status == 400 || status == 401 || status == 403:
				s.setStatus(a.ID, "credentials_required")
			default:
				s.setStatus(a.ID, "reconnecting")
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

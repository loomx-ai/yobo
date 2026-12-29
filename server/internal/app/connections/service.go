package connections

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/catalog"
	"yobo/server/internal/connectors/hosted"
	dingevents "yobo/server/internal/eventapps/dingtalk"
	"yobo/server/internal/loomxaccount"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

type Workflows struct {
	CancelUnstarted func(*state.State, string, string)
	CancelPending   func(func(*state.State) (string, error)) error
	Suspended       func() bool
	Wake            func()
	RunAllowed      func(*state.State, state.Run) bool
	Settle          func(*state.State, *work.WorkItem, string, string)
	Continue        func(*state.State, *work.WorkItem, state.Run, string, string, string) state.Run
	Delivery        func(*state.State, *work.WorkItem) work.Delivery
	SyncReplies     func(*state.State)
	File            func(string) (state.StoredFile, error)
	Publish         func(*os.Root, state.Run, string, string, ...bool) (workspace.File, error)
}

type Config struct {
	Skills          *connectors.SkillCatalog
	Workflows       Workflows
	Account         Account
	Providers       map[string]Provider
	DingTalkEvents  *dingevents.App
	DingTalkChanged func()
}

type Service struct {
	account         Account
	providers       map[string]Provider
	store           *state.Store
	ctx             context.Context
	work            Workflows
	skills          *connectors.SkillCatalog
	dingTalkEvents  *dingevents.App
	dingTalkChanged func()
	secrets         *secrets.Vault
	linkOpsMu       sync.Mutex
	linkMu          sync.Mutex
	linkURLs        map[string]string
	dispatchMu      sync.Mutex
	revocations     sync.Map
}

func New(ctx context.Context, store *state.Store, vault *secrets.Vault, config Config) *Service {
	c := &Service{
		ctx:             ctx,
		store:           store,
		secrets:         vault,
		skills:          config.Skills,
		work:            config.Workflows,
		account:         config.Account,
		providers:       config.Providers,
		dingTalkEvents:  config.DingTalkEvents,
		dingTalkChanged: config.DingTalkChanged,
	}
	if c.account == nil {
		c.account = loomxaccount.New(vault.Store, c.accountChanged)
	}
	if c.providers == nil {
		p := hosted.NewProvider(c.account)
		c.providers = map[string]Provider{"gmail": p, "126": p, "163": p}
	}
	if c.skills == nil {
		c.skills = &connectors.SkillCatalog{}
	}
	return c
}

func (c *Service) Account() AccountSession { return c.account }

func (c *Service) accountChanged(previous, current string) error {
	return c.store.Update("connection.changed", "", "", func(st *state.State) error {
		if st.Sync.OwnerSubject != "" && previous != current {
			st.Sync.CloseSharing()
		}
		st.Assistant.SourceOwner = current
		st.Assistant.Generation++
		st.Assistant.LeaseEpoch = 0
		expireConnectorApprovals(st, st.OnOwnerChanged())
		return nil
	})
}

func (c *Service) RestoreAssistantOwner() error {
	return c.WithSourceOwner(func(owner string) error {
		return c.store.Update("assistant.identity.restored", "", "", func(st *state.State) error {
			if st.Assistant.SourceOwner != owner {
				st.Assistant.SourceOwner = owner
				st.Assistant.Generation++
			}
			return nil
		})
	})
}

func hash(s string) string       { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }
func stamp(t time.Time) string   { return t.UTC().Format(time.RFC3339Nano) }
func (c *Service) provider(app string) Provider {
	if app == dingevents.AppID {
		return nil
	}
	if p := c.providers[app]; p != nil {
		return p
	}
	if p, ok := c.providers["gmail"].(*hosted.Provider); ok && connectors.ValidApp(app) {
		return p
	}
	return nil
}
func (c *Service) Install(ctx context.Context, id string, enabled bool) error {
	if !connectors.ValidApp(id) {
		return errors.New("Unknown connector")
	}
	if !enabled {
		if id == dingevents.AppID {
			return c.removeDingTalkEvents()
		}
		return c.removeConnectorApp(id)
	}
	if id == dingevents.AppID {
		if c.dingTalkEvents == nil {
			return errors.New("DingTalk is unavailable on this device.")
		}
		if err := c.dingTalkEvents.Prepare(ctx); err != nil {
			return err
		}
	} else if id != connectors.WritingAppID && !connectors.BuiltIn(id) {
		if _, err := catalog.Setup(id); err != nil {
			return err
		}
	}
	c.linkMu.Lock()
	defer c.linkMu.Unlock()
	err := c.store.Update("connector_app.changed", "", "", func(st *state.State) error {
		st.SetInstalled(id, true)
		return nil
	})
	if id == dingevents.AppID && err == nil && c.dingTalkChanged != nil {
		c.dingTalkChanged()
	}
	return err
}
func (c *Service) Resources(ctx context.Context, id string) ([]connectors.ConnectorResource, error) {
	st, _ := c.store.Snapshot()
	conn := st.Connection(id)
	if conn == nil || conn.Status != "active" || !st.Install(conn.AppID).Enabled {
		return nil, errors.New("Account is not connected")
	}
	p := c.provider(conn.AppID)
	if p == nil {
		return nil, errors.New("Connector unavailable")
	}
	return p.Resources(ctx, *conn)
}
func Invalidate(st *state.State, match func(connectors.ConnectorIntent) bool) {
	expireConnectorApprovals(st, st.ExpireIntents(match))
}

func expireConnectorApprovals(st *state.State, ids []string) {
	for _, id := range ids {
		if p := st.Approval(id); p != nil {
			p.Status = "expired"
		}
	}
}

func (c *Service) ExpireLegacyAccounts() error {
	st, _ := c.store.Snapshot()
	legacy := st.LegacyAccounts()
	if len(legacy) == 0 {
		return nil
	}
	return c.store.Update("connection.changed", "", "", func(st *state.State) error {
		expireConnectorApprovals(st, st.ExpireLegacyAccounts(legacy))
		return nil
	})
}

func (c *Service) Rename(id, alias string, revision int) error {
	if strings.TrimSpace(alias) == "" || len(alias) > 100 {
		return errors.New("Provide a short account alias")
	}
	return c.store.Update("connection.changed", "", "", func(st *state.State) error {
		v := st.Connection(id)
		if v == nil || v.Revision != revision {
			return errors.New("Account changed; refresh first")
		}
		v.Alias = strings.TrimSpace(alias)
		return nil
	})
}
func marshal(v any) string { raw, _ := json.Marshal(v); return string(raw) }
func ValidateAppRefs(st *state.State, refs []connectors.AppRef) error {
	if len(refs) > 4 {
		return errors.New("Choose at most four applications")
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		if !connectors.ValidApp(ref.AppID) || seen[ref.AppID] {
			return errors.New("Invalid application selection")
		}
		seen[ref.AppID] = true
		if ref.ConnectionID != "" {
			conn := st.Connection(ref.ConnectionID)
			if conn == nil || conn.AppID != ref.AppID || conn.Status != "active" {
				return errors.New("Selected account is unavailable")
			}
		}
	}
	return nil
}
func RefsForChild(r state.Run, botID string) []connectors.AppRef {
	out := append([]connectors.AppRef{}, r.AppRefs...)
	if botID != r.BotID {
		for i := range out {
			out[i].ConnectionID = ""
			out[i].Label = ""
			out[i].SkillID = ""
		}
	}
	return out
}

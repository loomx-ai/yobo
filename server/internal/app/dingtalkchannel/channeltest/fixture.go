package channeltest

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/bots"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/secrets"
	"yobo/server/internal/secrets/secretstest"
	"yobo/server/internal/state"
)

type Transport func(*http.Request) (*http.Response, error)

func (f Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type Fixture struct {
	*dingtalkchannel.Service
	Store   *state.Store
	Client  *dingtalk.Client
	Vault   *secrets.Vault
	Context context.Context
}

func New(t *testing.T, store *state.Store, connect func(*secrets.Vault, *dingtalk.Client) *dingtalkchannel.Service) *Fixture {
	t.Helper()
	client := dingtalk.NewClient()
	vault := &secrets.Vault{Store: secretstest.NewStore()}
	f := &Fixture{Service: connect(vault, client), Store: store, Client: client, Vault: vault, Context: t.Context()}
	t.Cleanup(f.Close)
	client.HTTP.Transport = Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1.0/oauth2/accessToken" {
			return Response(200, `{"accessToken":"fixture"}`), nil
		}
		t.Errorf("unexpected network request: %s %s", r.Method, r.URL.Path)
		return nil, fmt.Errorf("offline fixture")
	})
	return f
}

func (s *Fixture) Pair(t *testing.T, client string) (dingtalk.Account, string, string) {
	t.Helper()
	st, _ := s.Store.Snapshot()
	primary := st.Bots[0].ID
	secondary := "bot-" + client
	if err := s.Store.Update("test.bots", "", "", func(st *state.State) error {
		st.Bots[0].ApprovalMode = "full"
		st.Bots = append(st.Bots, bots.Bot{ID: secondary, Name: "Secondary", Engine: "codex", ApprovalMode: "full"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	account, err := s.Connect(s.Context, dingtalk.Credentials{Name: "Robot", ClientID: client, Secret: "test-secret", Bot: primary})
	if err != nil {
		t.Fatal(err)
	}
	dm := Message(account, "pair", false, "owner", "org", "hello")
	if err := s.Accept(s.Context, account, dm); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Store.Snapshot()
	if dingtalkchannel.Account(&st, account.ID).Owner != "" || len(st.Runs) != 0 {
		t.Fatal("A private message granted access before desktop confirmation")
	}
	if err := s.BindOwner(account.ID, fmt.Sprintf("%x", sha256.Sum256([]byte(account.ID+"\x00"+dm.ID)))); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Store.Snapshot()
	verified := dingtalkchannel.Account(&st, account.ID)
	if verified.Owner != "owner" || verified.Org != "org" || len(st.Runs) != 0 {
		t.Fatalf("verification executed a Bot: %+v", verified)
	}
	return *verified, primary, secondary
}

func Message(a dingtalk.Account, id string, group bool, sender, org, text string) dingtalk.Message {
	m := dingtalk.Message{ID: id, Type: "1", Chat: "dm-" + sender, Sender: sender, Staff: "staff-" + sender, Org: org, RobotOrg: "org", Robot: a.ClientID,
		Webhook: "https://oapi.dingtalk.com/robot/sendBySession?session=private-token", Expires: time.Now().Add(time.Hour).UnixMilli()}
	if group {
		m.Type, m.Chat, m.Mention, m.Title = "2", "group", true, "Fixture group"
	}
	m.Text.Content = text
	return m
}

func Response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

package devicesync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"yobo/server/internal/app/dingtalkchannel/channeltest"
	"yobo/server/internal/app/execution"
	"yobo/server/internal/app/migration"
	"yobo/server/internal/chat"
	"yobo/server/internal/dingtalk"
	"yobo/server/internal/secrets"
	"yobo/server/internal/state"
	"yobo/server/internal/workspace"
)

type migrationTestVault struct {
	secrets.Store
	failDelete *atomic.Bool
}

func (s migrationTestVault) Delete(id string) error {
	if strings.HasPrefix(id, "dingtalk:") && s.failDelete.Load() {
		return errors.New("fixture vault delete failed")
	}
	return s.Store.Delete(id)
}

func TestDedicatedDingTalkMigration(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	const clientID, credential, webhook = "dedicated-robot", "migration-fixture-client-secret", "old-webhook-fixture"
	var legacy, legacyHistory, rejectCredential, losePrepare, losePublish, holdSource atomic.Bool
	var failSourceDelete atomic.Bool
	a.host.vault = migrationTestVault{Store: a.host.vault, failDelete: &failSourceDelete}
	var prepareCount, publishCount, targetDials atomic.Int32
	sourceDial, sourceStopping, releaseSource := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	release := func() { unblock.Do(func() { close(releaseSource) }) }
	t.Cleanup(release)
	sourceSocketClosed := make(chan struct{}, 1)
	type callback struct {
		group bool
		ack   chan int
	}
	type replyRequest struct{ side, path, body string }
	targetInbound := make(chan callback)
	replies := make(chan replyRequest, 4)
	socket := httptest.NewTLSServer(websocket.Handler(func(ws *websocket.Conn) {
		if ws.Request().URL.Query().Get("ticket") == "source" {
			_, _ = io.Copy(io.Discard, ws)
			sourceSocketClosed <- struct{}{}
			return
		}
		for {
			var request callback
			select {
			case request = <-targetInbound:
			case <-t.Context().Done():
				return
			}
			msg := channeltest.Message(dingtalk.Account{ClientID: clientID}, state.ID(), request.group, "owner", "org", "New message on the destination")
			data, _ := json.Marshal(msg)
			if err := websocket.JSON.Send(ws, dingtalk.Frame{Type: "CALLBACK", Headers: map[string]string{"topic": dingtalk.BotTopic, "messageId": state.ID()}, Data: string(data)}); err != nil {
				request.ack <- 0
				return
			}
			var ack struct{ Code int }
			_ = websocket.JSON.Receive(ws, &ack)
			request.ack <- ack.Code
		}
	}))
	t.Cleanup(socket.Close)
	socketURL, _ := url.Parse(socket.URL)
	for i, f := range []fixture{a, b} {
		side := []string{"source", "target"}[i]
		client := dingtalk.NewClient()
		client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
			payload, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			switch r.URL.Path {
			case "/v1.0/oauth2/accessToken":
				if !bytes.Contains(payload, []byte(credential)) {
					t.Error("the DingTalk credential did not reach verification")
				}
				if side == "target" && rejectCredential.Load() {
					return channeltest.Response(401, "{}"), nil
				}
				return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
			case "/v1.0/gateway/connections/open":
				if !bytes.Contains(payload, []byte(credential)) {
					t.Error("the committed listener did not receive the DingTalk credential")
				}
				return channeltest.Response(200, `{"endpoint":"wss://wss-open-connection.dingtalk.com/connect","ticket":"`+side+`"}`), nil
			case "/v1.0/robot/oToMessages/batchSend", "/v1.0/robot/groupMessages/send", "/robot/sendBySession":
				select {
				case replies <- replyRequest{side, r.URL.Path, string(payload)}:
				default:
					t.Error("DingTalk sent too many replies after migration")
				}
				return channeltest.Response(200, `{"success":true}`), nil
			default:
				return channeltest.Response(200, `{"success":true}`), nil
			}
		})
		client.Dial = func(ctx context.Context, c *websocket.Config) (*websocket.Conn, error) {
			if side == "source" && holdSource.Load() {
				close(sourceDial)
				<-ctx.Done()
				close(sourceStopping)
				<-releaseSource
				return nil, ctx.Err()
			}
			if side == "target" {
				targetDials.Add(1)
			}
			c.Location.Host = socketURL.Host
			c.TlsConfig = socket.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			return c.DialContext(ctx)
		}
		_, f.host.DingTalk = f.host.exec.(*execution.Service).Connect(&secrets.Vault{Store: f.host.vault}, client)
		t.Cleanup(f.host.DingTalk.Close)
	}
	t.Cleanup(release)

	targetRemote := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if action, ok := strings.CutPrefix(r.URL.Path, "/sync/v1/migration-transfer/"); ok {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if action == "prepare" {
				prepareCount.Add(1)
				if !bytes.Contains(raw, []byte(credential)) {
					t.Error("signed preparation did not carry the credential")
				}
				if losePrepare.Load() {
					out := httptest.NewRecorder()
					b.remote.ServeHTTP(out, r)
					if out.Code != 200 {
						t.Errorf("expected preparation to succeed before losing its response, got %d", out.Code)
					}
					writeError(w, 502, "connection_failed")
					return
				}
			} else if bytes.Contains(raw, []byte(credential)) {
				t.Errorf("credential in %s", action)
			}
			if action == "preflight" && (legacy.Load() || legacyHistory.Load()) {
				out := httptest.NewRecorder()
				b.remote.ServeHTTP(out, r)
				reply := parseResponse[migrationReply](t, out)
				reply.DingTalk = !legacy.Load()
				reply.DingTalkHistory = false
				writeJSON(w, out.Code, reply)
				return
			}
			if action == "publish" {
				publishCount.Add(1)
				if losePublish.Load() {
					out := httptest.NewRecorder()
					b.remote.ServeHTTP(out, r)
					reply := parseResponse[migrationReply](t, out)
					if out.Code != 200 || reply.Online == "" {
						t.Errorf("expected an online confirmation before losing the response, got %d", out.Code)
					}
					writeError(w, 502, "connection_failed")
					return
				}
			}
		}
		b.remote.ServeHTTP(w, r)
	})
	pairMigrationDevices(t, a, b, targetRemote)
	account, err := a.host.DingTalk.Connect(t.Context(), dingtalk.Credentials{ClientID: clientID, Secret: credential, Name: "Robot", Bot: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	attachment, path, err := workspace.WriteAttachment(filepath.Join(a.dir, "files"), state.ID(), "earlier.txt", strings.NewReader("old channel attachment"))
	if err != nil {
		t.Fatal(err)
	}
	attachment.ConversationID = "old-channel-chat"
	oldTarget := dingtalk.Target{Kind: "direct", Conversation: "dm-owner", Sender: "owner", Staff: "staff-owner", Org: "org"}
	updateMigrationTest(t, a, func(st *state.State) {
		channel := &st.DingTalkAccounts[0]
		channel.Owner, channel.Org, channel.Workspace = "owner", "org", a.dir
		channel.Reply.Mode = "markdown"
		channel.Rules = []dingtalk.Rule{{Bot: "private", Disabled: true}, {Kind: "group", Bot: "bot"}}
		channel.Groups = []dingtalk.Group{{ID: "group", Enabled: true, Access: "owner", Epoch: "group-epoch"}}
		st.Conversations = append(st.Conversations, chat.Conversation{ID: "old-channel-chat", BotID: "bot",
			Source: "dingtalk:" + channel.ConversationKey("bot", oldTarget), Workdir: a.dir, Created: state.Now()})
		st.Files = append(st.Files, state.StoredFile{File: attachment, LocalPath: path})
		st.Messages = append(st.Messages, chat.Message{ID: "old-channel-message", ConversationID: "old-channel-chat", Role: "user",
			Text: "Earlier DingTalk request", Files: []string{attachment.ID}, Created: state.Now()})
		st.DingTalkReceipts = []dingtalk.Receipt{{ID: "old-receipt", Account: channel.ID, Bot: "bot", Conversation: "old-channel-chat",
			Robot: clientID, Webhook: webhook, Target: oldTarget, ChatMessageID: "old-channel-message"}}
		st.DingTalkOutbox = []dingtalk.Delivery{{ID: "old-receipt:work:result", Receipt: "old-receipt", State: "unknown", Kind: "result"}}
	})
	a.host.DingTalk.Start()
	b.host.DingTalk.Start()
	waitMigrationCondition(t, func() bool { return a.host.DingTalk.Channels()[0].Status == "online" })

	start := func(id string, preflight, confirmed bool) *httptest.ResponseRecorder {
		return call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
			jsonRequest(t, migrationRequest{Bot: "bot", Target: b.environment, Preflight: preflight, IncludeDingTalk: confirmed})))
	}
	wantError := func(out *httptest.ResponseRecorder, code string) {
		t.Helper()
		wantStatus(t, out, 409)
		if parseResponse[struct{ Error string }](t, out).Error != code {
			t.Fatal(out.Body.String())
		}
	}
	updateMigrationTest(t, a, func(st *state.State) { st.DingTalkAccounts[0].Rules[0].Disabled = false })
	wantError(start(state.ID(), true, false), "migration_dingtalk_shared")
	updateMigrationTest(t, a, func(st *state.State) { st.DingTalkAccounts[0].Rules[0].Disabled = true })
	wantError(start(state.ID(), false, false), "migration_dingtalk_confirmation")
	legacy.Store(true)
	wantError(start(state.ID(), true, false), "migration_needs_update")
	legacy.Store(false)
	legacyHistory.Store(true)
	wantError(start(state.ID(), true, false), "migration_needs_update")
	legacyHistory.Store(false)
	updateMigrationTest(t, b, func(st *state.State) {
		st.DingTalkAccounts = []dingtalk.Account{{ID: "another", ClientID: clientID, Disabled: true}}
	})
	wantError(start(state.ID(), true, false), "migration_dingtalk_conflict")
	updateMigrationTest(t, b, func(st *state.State) { st.DingTalkAccounts = nil })
	if prepareCount.Load() != 0 || targetDials.Load() != 0 {
		t.Fatal("an unsupported migration contacted the target DingTalk robot")
	}

	failed := state.ID()
	wantStatus(t, start(failed, false, true), 200)
	rejectCredential.Store(true)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, failed, "cancelled")
	if got := a.host.DingTalk.Channels()[0].Status; got != "online" {
		t.Fatalf("failed preparation left the source %s", got)
	}
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, failed, "aborted")
	rejectCredential.Store(false)

	cancelled := state.ID()
	wantStatus(t, start(cancelled, false, true), 200)
	losePrepare.Store(true)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, cancelled, "transferring")
	assertMigrationPhase(t, b, cancelled, "prepared")
	staged := "dingtalk:" + migration.MappedID(cancelled, "dingtalk", account.ID) + ":" + cancelled
	if value, err := b.host.vault.Get(staged); err != nil || value != credential || targetDials.Load() != 0 {
		t.Fatal("preparation failed to stage the credential without opening a listener")
	}
	wantStatus(t, call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+cancelled,
		jsonRequest(t, migrationRequest{Cancel: true}))), 200)
	assertMigrationPhase(t, a, cancelled, "cancelled")
	losePrepare.Store(false)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, cancelled, "aborted")
	if _, err := b.host.vault.Get(staged); err == nil || a.host.DingTalk.Channels()[0].Status != "online" {
		t.Fatal("cancellation kept the staged credential or disrupted the source")
	}

	holdSource.Store(true)
	a.host.DingTalk.Reconnect(account.ID)
	waitMigrationSignal(t, sourceSocketClosed)
	waitMigrationSignal(t, sourceDial)
	id := state.ID()
	pre := start(id, true, false)
	wantStatus(t, pre, 200)
	if !parseResponse[migrationResult](t, pre).DingTalk {
		t.Fatal("preflight omitted the dedicated robot")
	}
	accepted := start(id, false, true)
	wantStatus(t, accepted, 200)
	target := parseResponse[migrationResult](t, accepted).Target
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		a.host.MigrationCoordinator().Advance(t.Context())
	}()
	waitMigrationSignal(t, sourceStopping)
	assertMigrationPhase(t, a, id, "decided")
	assertMigrationPhase(t, b, id, "prepared")
	if targetDials.Load() != 0 || publishCount.Load() != 0 {
		t.Fatal("the target started before the source listener stopped")
	}
	archive, err := os.ReadFile(filepath.Join(a.host.migrationDirectory("source", id), "archive"))
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{credential, webhook, account.CredentialVersion} {
		if bytes.Contains(archive, []byte(private)) {
			t.Fatal("a source credential or receipt entered the archive")
		}
	}
	targetAccount := migration.MappedID(id, "dingtalk", account.ID)
	if err := b.host.vault.Delete("dingtalk:" + targetAccount + ":" + id); err != nil {
		t.Fatal(err)
	}
	failSourceDelete.Store(true)
	release()
	waitMigrationSignal(t, finished)
	assertMigrationPhase(t, a, id, "decided")
	assertMigrationPhase(t, b, id, "prepared")
	st, _ := a.store.ReadOnly()
	if st.Sync.Migrations[id].Error != "migration_dingtalk_credentials" || publishCount.Load() != 0 {
		t.Fatal("the source did not block publication and report its credential error")
	}
	failSourceDelete.Store(false)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, id, "published")
	st, _ = a.store.ReadOnly()
	if st.Sync.Migrations[id].Error != "migration_dingtalk_target_credentials" {
		t.Fatal("the source did not report that the destination needed credentials")
	}
	if len(st.DingTalkOutbox) != 1 || st.DingTalkOutbox[0].State != "unknown" {
		t.Fatal("the handover changed the old, unconfirmed delivery")
	}
	if _, err := a.host.vault.Get("dingtalk:" + account.ID + ":" + account.CredentialVersion); err == nil {
		t.Fatal("the source credential remained available after retirement")
	}
	source := a.host.DingTalk.Channels()[0]
	if source.Status != "migrated" || !source.Account.Disabled || len(source.Conversations) != 1 || source.Conversations[0].ID != "old-channel-chat" {
		t.Fatalf("source channel history is unavailable: %+v", source)
	}
	if err := a.host.DingTalk.Save(account.ID, dingtalk.Settings{Access: "owner", DefaultBot: "bot"}); !errors.Is(err, state.ErrMigrationLocked) {
		t.Fatalf("source settings were writable after migration: %v", err)
	}
	if _, err := a.host.DingTalk.Connect(t.Context(), dingtalk.Credentials{ClientID: clientID, Secret: credential, Bot: "bot"}); !errors.Is(err, state.ErrMigrationDingTalkConflict) {
		t.Fatalf("source allowed the same robot to reconnect: %v", err)
	}
	if err := b.host.DingTalk.Disconnect(targetAccount); !errors.Is(err, state.ErrMigrationLocked) {
		t.Fatalf("the destination disconnected before it acknowledged the handover: %v", err)
	}
	reverse := func(id string) *httptest.ResponseRecorder {
		return call(b.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
			jsonRequest(t, migrationRequest{Bot: target.Bot, Target: a.environment, IncludeDingTalk: true})))
	}
	wantError(reverse(state.ID()), "migration_busy")
	if _, err := b.host.DingTalk.Connect(t.Context(), dingtalk.Credentials{ClientID: clientID, Secret: credential, Replace: targetAccount}); err != nil {
		t.Fatalf("destination robot credential repair failed: %v", err)
	}
	waitMigrationCondition(t, func() bool { return b.host.DingTalk.Channels()[0].Status == "online" })
	b.host.MigrationCoordinator().Advance(t.Context())
	st, _ = b.store.ReadOnly()
	if st.Sync.Migrations[id].Online == "" {
		t.Fatal("the target did not record its online receipt with the source offline")
	}
	losePublish.Store(true)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "decided")
	remote := b.host.DingTalk.Channels()[0]
	importedConversation := migration.MappedID(id, "conversation", "old-channel-chat")
	if remote.Status != "online" || remote.Account.ClientID != clientID || remote.Account.DefaultBot != target.Bot ||
		remote.Account.Workspace != "" || len(remote.Account.Rules) != 2 || remote.Account.Rules[1].Bot != target.Bot ||
		len(remote.Account.Groups) != 1 || remote.Account.Owner != "owner" || len(remote.Conversations) != 1 ||
		remote.Conversations[0].ID != importedConversation || len(remote.Targets) != 0 {
		t.Fatalf("target channel changed settings or did not import its earlier private history: %+v", remote)
	}
	st, _ = b.store.ReadOnly()
	importedMessage := st.Message(migration.MappedID(id, "message", "old-channel-message"))
	if importedMessage == nil || !importedMessage.Historical || importedMessage.ConversationID != importedConversation ||
		importedMessage.Text != "Earlier DingTalk request" || len(importedMessage.Files) != 1 || len(st.DingTalkReceipts) != 0 {
		t.Fatal("target did not keep the channel transcript separate from live receipts")
	}
	for _, f := range st.Files {
		if f.ID == importedMessage.Files[0] {
			data, err := os.ReadFile(f.LocalPath)
			if err != nil || string(data) != "old channel attachment" || f.ConversationID != importedConversation {
				t.Fatalf("DingTalk attachment did not follow its conversation: %q, %v", data, err)
			}
		}
	}
	for _, group := range []bool{false, true} {
		ack := make(chan int, 1)
		select {
		case targetInbound <- callback{group: group, ack: ack}:
		case <-time.After(5 * time.Second):
			t.Fatal("the destination listener did not open")
		}
		select {
		case code := <-ack:
			if code != 200 {
				t.Fatalf("new destination callback returned %d", code)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the destination did not receive the callback")
		}
	}
	st, _ = b.store.ReadOnly()
	if len(st.DingTalkReceipts) != 2 {
		t.Fatalf("private and group callbacks created %d receipts", len(st.DingTalkReceipts))
	}
	for _, p := range st.DingTalkReceipts {
		if r := st.Run(p.Run); r == nil || p.Bot != target.Bot || r.BotID != target.Bot || r.Status != "queued" {
			t.Fatal("a destination callback did not queue work on the migrated Bot")
		}
		if p.Target.Kind == "direct" && p.Conversation != importedConversation {
			t.Fatal("a new private message started a fresh conversation after handover")
		}
	}
	updateMigrationTest(t, b, func(st *state.State) {
		for _, p := range st.DingTalkReceipts {
			st.Run(p.Run).SetState("completed", "done", "Reply to "+p.Target.Kind, nil)
		}
	})
	for _, want := range []struct{ path, recipient, text string }{
		{"/v1.0/robot/oToMessages/batchSend", `"userIds":["staff-owner"]`, "Reply to direct"},
		{"/v1.0/robot/groupMessages/send", `"openConversationId":"group"`, "Reply to group"},
	} {
		select {
		case got := <-replies:
			if got.side != "target" || got.path != want.path || !strings.Contains(got.body, want.recipient) || !strings.Contains(got.body, want.text) {
				t.Fatalf("wrong DingTalk reply after handover: %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("the destination did not reply to %s", want.path)
		}
	}
	waitMigrationCondition(t, func() bool {
		st, _ := b.store.ReadOnly()
		return len(st.DingTalkOutbox) == 2 && st.DingTalkOutbox[0].State == "sent" && st.DingTalkOutbox[1].State == "sent"
	})
	st, _ = b.store.ReadOnly()
	raw, _ := json.Marshal(st)
	if bytes.Contains(raw, []byte(credential)) || bytes.Contains(raw, []byte(webhook)) {
		t.Fatal("the target database contains a transferred secret or old webhook")
	}

	losePublish.Store(false)
	if err := b.host.DingTalk.Disconnect(targetAccount); err != nil {
		t.Fatal(err)
	}
	if err := b.host.DingTalk.Delete(targetAccount); err != nil {
		t.Fatal(err)
	}
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "published")
	reinstalled, err := b.host.DingTalk.Connect(t.Context(), dingtalk.Credentials{ClientID: clientID, Secret: credential, Bot: target.Bot})
	if err != nil || reinstalled.ID != targetAccount {
		t.Fatalf("the valid destination could not re-add its robot: %v", err)
	}
	if prepareCount.Load() != 3 {
		t.Fatalf("expected one failed and two successful preparations, got %d", prepareCount.Load())
	}
	holdSource.Store(false)
	back := state.ID()
	returned := reverse(back)
	wantStatus(t, returned, 200)
	returnedBot := parseResponse[migrationResult](t, returned).Target.Bot
	b.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, back, "published")
	if channels := a.host.DingTalk.Channels(); len(channels) != 2 || channels[0].Status != "migrated" ||
		channels[1].Status != "online" || channels[1].Account.DefaultBot != returnedBot {
		t.Fatalf("reverse migration did not preserve the old archive and connect the new owner: %+v", channels)
	}
}

func TestDingTalkMigrationPrunesPreparedCredentialAfterRevocation(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	remote := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sync/v1/migration-transfer/prepare" {
			b.remote.ServeHTTP(w, r)
			return
		}
		out := httptest.NewRecorder()
		b.remote.ServeHTTP(out, r)
		if out.Code != 200 {
			t.Errorf("target did not prepare the robot: %d", out.Code)
		}
		writeError(w, 502, "connection_failed")
	})
	pairMigrationDevices(t, a, b, remote)
	for _, f := range []fixture{a, b} {
		client := dingtalk.NewClient()
		client.HTTP.Transport = channeltest.Transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/v1.0/oauth2/accessToken" {
				t.Errorf("unexpected DingTalk request: %s", r.URL.Path)
			}
			return channeltest.Response(200, `{"accessToken":"fixture"}`), nil
		})
		_, f.host.DingTalk = f.host.exec.(*execution.Service).Connect(&secrets.Vault{Store: f.host.vault}, client)
		t.Cleanup(f.host.DingTalk.Close)
	}
	account, err := a.host.DingTalk.Connect(t.Context(), dingtalk.Credentials{ClientID: "robot", Secret: "fixture-secret", Bot: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	id := state.ID()
	wantStatus(t, call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
		jsonRequest(t, migrationRequest{Bot: "bot", Target: b.environment, IncludeDingTalk: true}))), 200)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "transferring")
	assertMigrationPhase(t, b, id, "prepared")
	key := "dingtalk:" + migration.MappedID(id, "dingtalk", account.ID) + ":" + id
	b.host.MigrationCoordinator().Advance(t.Context())
	if _, err := b.host.vault.Get(key); err != nil {
		t.Fatal("an authorized target lost its prepared credential before a decision")
	}
	wantStatus(t, groupLocal(t, b, "DELETE", "/members/"+a.environment, nil), 200)
	b.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, id, "aborted")
	if _, err := b.host.vault.Get(key); err == nil {
		t.Fatal("the revoked transfer retained its staged credential")
	}
	if _, err := a.host.vault.Get("dingtalk:" + account.ID + ":" + account.CredentialVersion); err != nil {
		t.Fatal("the source lost its credential before deciding")
	}
}

func pairMigrationDevices(t *testing.T, a, b fixture, target http.Handler) {
	t.Helper()
	source := httptest.NewTLSServer(a.remote)
	remote := httptest.NewTLSServer(target)
	t.Cleanup(source.Close)
	t.Cleanup(remote.Close)
	a.host.SetLANURL(source.URL)
	b.host.SetLANURL(remote.URL)
	for _, f := range []fixture{a, b} {
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), 200)
	}
	pair := parseResponse[struct{ Code string }](t, groupLocal(t, a, "POST", "/pairing", nil))
	if err := b.host.requestGroupPair(t.Context(), source.URL, pair.Code); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, groupLocal(t, a, "POST", "/decision", map[string]any{"id": a.host.group.window.pending, "approve": true}), 200)
	b.host.pollGroupPair(t.Context())
	a.host.syncGroupPeers(t.Context())
	b.host.syncGroupPeers(t.Context())
}

func waitMigrationSignal(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DingTalk migration")
	}
}

func waitMigrationCondition(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for DingTalk channel")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

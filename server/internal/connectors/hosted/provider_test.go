package hosted

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"yobo/server/internal/connectors"
)

type providerTestAccount struct {
	user   string
	server *httptest.Server
}

func (a *providerTestAccount) Access(context.Context) (string, string, error) {
	return "PRIVATE_ACCESS", a.user, nil
}

func (a *providerTestAccount) Gateway() (string, *http.Client) {
	return a.server.URL, a.server.Client()
}

func hostedFixture(t *testing.T, handler http.HandlerFunc) (*Provider, connectors.Connection, *providerTestAccount) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	account := &providerTestAccount{server: server, user: "alice"}
	return NewProvider(account), connectors.Connection{ID: "local", OwnerID: "alice", RemoteID: "remote", RemoteRevision: 3, AppID: "163", Subject: "me@163.com"}, account
}

func TestHostedWriteTransportFailureIsNeverReplayedOrClassifiedAsRefusal(t *testing.T) {
	var calls atomic.Int32
	p, conn, account := hostedFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/yobo/executions" {
			t.Error(r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer PRIVATE_ACCESS" {
			t.Error("missing host-only bearer")
		}
		http.Error(w, "ambiguous", 503)
	})
	_, err := p.Execute(context.Background(), conn, "mail_send_message", connectors.ConnectorPayload{To: "target@example.test", RemoteDigest: "digest", RemoteBaseline: "baseline"}, "unique-persisted-intent")
	if err == nil || calls.Load() != 1 {
		t.Fatal("write was retried or ambiguity hidden")
	}
	if _, ok := err.(connectors.Rejected); ok {
		t.Fatal("ambiguous request was falsely classified as pre-dispatch refusal")
	}
	account.user = "bob"
	if _, err = p.Resources(context.Background(), conn); err == nil {
		t.Fatal("cross-user mapping accepted")
	}
	if calls.Load() != 1 {
		t.Fatal("another user's mapping reached network")
	}
}
func TestHostedPayloadPreservesFrozenLocalBytesAndHidesHostMetadata(t *testing.T) {
	input := connectors.ConnectorPayload{SourceDigest: "host-source", RequestDigest: "host-request", RemoteDigest: "remote-digest", RemoteBaseline: "remote-baseline", Attachments: []connectors.ConnectorMailAttachment{{FileID: "local-file", RemoteFileID: "cloud-file", Data: []byte("PRIVATE_FROZEN_BYTES"), Name: "report.txt", Size: 20}}}
	payload := hostedPayload(input)
	raw, _ := json.Marshal(payload)
	for _, secret := range []string{"host-request", "remote-digest", "remote-baseline", "PRIVATE_FROZEN_BYTES", "local-file", "remoteFileId"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("hosted payload leaked", secret)
		}
	}
	if string(input.Attachments[0].Data) != "PRIVATE_FROZEN_BYTES" || input.Attachments[0].FileID != "local-file" {
		t.Fatal("remote projection mutated frozen local data")
	}
	if !strings.Contains(string(raw), "cloud-file") {
		t.Fatal("cloud manifest mapping missing")
	}
}
func TestHostedInspectRetainsLocalApprovalDigestAndAttachmentIdentity(t *testing.T) {
	p, conn, _ := hostedFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Payload map[string]any `json:"payload"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid body")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"payload": request.Payload, "baseline": "baseline", "payloadDigest": "remote-digest"})
	})
	input := connectors.ConnectorPayload{To: "target@example.test", RequestDigest: "local-request", Attachments: []connectors.ConnectorMailAttachment{{FileID: "local-file", RemoteFileID: "cloud-file", Data: []byte("frozen")}}}
	baseline, err := p.Inspect(context.Background(), conn, "mail_send_message", &input)
	if err != nil || baseline != "baseline" || input.RequestDigest != "local-request" || input.Attachments[0].FileID != "local-file" || input.Attachments[0].RemoteFileID != "cloud-file" || string(input.Attachments[0].Data) != "frozen" {
		t.Fatalf("frozen content changed: %+v %v", input, err)
	}
}
func TestHostedProviderAuthorizationDestinations(t *testing.T) {
	for _, raw := range []string{"https://accounts.google.com/o/oauth2/v2/auth", "https://github.com/login/oauth/authorize"} {
		if !validConnectorAuthURL(raw) {
			t.Fatal("valid provider rejected")
		}
	}
	for _, raw := range []string{"https://connect.composio.dev/", "http://github.com/", "https://github.com.evil.test/", "https://user:secret@github.com/", "https://github.com:8443/"} {
		if validConnectorAuthURL(raw) {
			t.Fatal("untrusted authorization accepted")
		}
	}
}

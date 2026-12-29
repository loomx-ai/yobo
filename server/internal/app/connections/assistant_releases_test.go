package connections

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/connectors"
	"yobo/server/internal/connectors/connectortest"
	"yobo/server/internal/state"
)

func TestGitHubObservationScopesAndDeduplicatesReleases(t *testing.T) {
	now := time.Date(2026, 11, 20, 8, 30, 0, 0, time.UTC)
	var calls atomic.Int32
	c := linkService(t)
	provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		var p struct {
			Action  string `json:"action"`
			Payload struct {
				Resource string `json:"resource"`
				Input    struct {
					Owner   string `json:"owner"`
					Repo    string `json:"repo"`
					PerPage int    `json:"perPage"`
					Page    int    `json:"page"`
				} `json:"input"`
			} `json:"payload"`
		}
		if r.Method != "POST" || r.URL.Path != "/v1/yobo/connections/remote/read" ||
			r.Header.Get("Authorization") != "Bearer PRIVATE_ACCESS" || json.NewDecoder(r.Body).Decode(&p) != nil ||
			p.Action != "read.github.list_releases" || p.Payload.Resource != "project/client" ||
			p.Payload.Input.Owner != "project" || p.Payload.Input.Repo != "client" || p.Payload.Input.PerPage != 8 || p.Payload.Input.Page != 1 {
			t.Errorf("unexpected release read: %s %s %+v", r.Method, r.URL.Path, p)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		i := calls.Add(1)
		first := releaseFixture(1, "v1.0-rc1", "project/client", now.Add(-time.Minute), "baseline")
		switch i {
		case 1:
			_, _ = fmt.Fprintf(w, `{"releases":[%s]}`, first)
		case 2, 3:
			second := releaseFixture(2, "v2.0-rc1", "project/client", now.Add(time.Minute), fmt.Sprint("release body ", i))
			_, _ = fmt.Fprintf(w, `{"releases":[%s,%s]}`, second, first)
		case 4:
			_, _ = fmt.Fprintf(w, `{"releases":[%s]}`, releaseFixture(3, "v3.0-rc1", "other/client", now, "wrong repository"))
		default:
			t.Errorf("unexpected release fetch %d", i)
		}
	})
	c.account, c.providers["github"] = account, provider
	conn.AppID, conn.Status, conn.CanRead, conn.Revision = "github", "active", true, 1
	conn.Actions = []string{assistant.GitHubReleaseAction}
	seedGitHubSourceAccount(t, c, conn, false)
	if _, err := c.AuthorizeGitHubSource(conn.ID, "project/client"); err == nil {
		t.Fatal("unauthorized before the introductory disclosure")
	}
	if err := c.PollGitHubSources(t.Context(), now); err != nil || calls.Load() != 0 {
		t.Fatalf("read before disclosure: err=%v, requests=%d", err, calls.Load())
	}
	if err := c.store.Update("assistant.introduced", "", "", func(st *state.State) error {
		st.Assistant.Introduced = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AuthorizeGitHubSource(conn.ID, "https://github.com/project/client"); err == nil {
		t.Fatal("accepted an arbitrary URL")
	}
	if _, err := c.AuthorizeGitHubSource("other-account", "project/client"); err == nil {
		t.Fatal("accepted a different owner's connection")
	}
	source, err := c.AuthorizeGitHubSource(conn.ID, "Project/Client")
	if err != nil || source.Repository != "project/client" || source.Status != "awaiting_baseline" {
		t.Fatalf("unexpected authorization: %+v, %v", source, err)
	}
	duplicate, err := c.AuthorizeGitHubSource(conn.ID, "project/client")
	if err != nil || duplicate.ID != source.ID || duplicate.Revision != source.Revision {
		t.Fatalf("replay changed the authorization: %+v, %v", duplicate, err)
	}
	if err := c.PollGitHubSources(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	if baseline := st.AssistantGitHubSource(source.ID); baseline.Status != "ready" || len(baseline.Facts) != 0 {
		t.Fatalf("the initial baseline created a fact: %+v", baseline)
	}
	for _, offset := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute} {
		if err := c.PollGitHubSources(t.Context(), now.Add(offset)); err != nil {
			t.Fatal(err)
		}
	}
	st, _ = c.store.Snapshot()
	updated := st.AssistantGitHubSource(source.ID)
	facts := updated.Facts
	if calls.Load() != 3 || len(facts) != 1 || facts[0].ID != "2" || facts[0].Tag != "v2.0-rc1" ||
		facts[0].URL != "https://github.com/project/client/releases/tag/v2.0-rc1" ||
		!facts[0].ObservedAt.Equal(now.Add(2*time.Minute)) {
		t.Fatalf("unexpected fact after a body-only update: requests=%d, facts=%+v", calls.Load(), facts)
	}
	evidence := updated.Evidence(facts[0])
	if st.AssistantGitHubFact("alice", evidence, now.Add(4*time.Minute)) == nil ||
		st.AssistantGitHubFact("bob", evidence, now.Add(4*time.Minute)) != nil {
		t.Fatal("release proof did not enforce the source owner")
	}
	if err := c.PollGitHubSources(t.Context(), now.Add(6*time.Minute)); err != nil {
		t.Fatal(err)
	}
	st, _ = c.store.Snapshot()
	if st.AssistantGitHubSource(source.ID).Status != "unavailable" ||
		st.AssistantGitHubFact("alice", evidence, now.Add(6*time.Minute)) != nil {
		t.Fatal("unexpected repository evidence remained eligible")
	}
	account.SetUser("bob")
	if rows := c.GitHubSourceViews(); len(rows) != 0 {
		t.Fatalf("another account can see the source: %+v", rows)
	}
	if err := c.RevokeGitHubSource(source.ID); err == nil {
		t.Fatal("another account revoked the source")
	}
	if err := c.PollGitHubSources(t.Context(), now.Add(time.Hour)); err != nil || calls.Load() != 4 {
		t.Fatalf("another account could poll the source: requests=%d, err=%v", calls.Load(), err)
	}
}

func TestGitHubObservationRevocationDiscardsLateResults(t *testing.T) {
	now := time.Date(2026, 11, 20, 8, 30, 0, 0, time.UTC)
	c := linkService(t)
	entered, release := make(chan struct{}), make(chan struct{})
	provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
			_, _ = fmt.Fprintf(w, `{"releases":[%s]}`, releaseFixture(1, "v1-rc1", "project/client", now, "late"))
		case <-r.Context().Done():
		}
	})
	c.account, c.providers["github"] = account, provider
	conn.AppID, conn.Status, conn.CanRead, conn.Revision = "github", "active", true, 1
	conn.Actions = []string{assistant.GitHubReleaseAction}
	seedGitHubSourceAccount(t, c, conn, true)
	source, err := c.AuthorizeGitHubSource(conn.ID, "project/client")
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() { result <- c.PollGitHubSources(ctx, now) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("the fixture did not receive the poll")
	}
	if err := c.RevokeGitHubSource(source.ID); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	st, _ := c.store.Snapshot()
	revoked := st.AssistantGitHubSource(source.ID)
	if !revoked.Revoked || revoked.Revision != 2 || revoked.Baseline || len(revoked.Facts) != 0 || len(c.GitHubSourceViews()) != 0 {
		t.Fatalf("late poll repopulated revoked data: %+v", revoked)
	}
}

func TestGitHubObservationDiscardsResultsAfterLeaseChanges(t *testing.T) {
	for _, change := range []string{"expiry", "takeover"} {
		t.Run(change, func(t *testing.T) {
			now := time.Now().UTC()
			c := linkService(t)
			entered, release := make(chan struct{}), make(chan struct{})
			provider, conn, account := connectortest.Gateway(t, func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				select {
				case <-release:
					_, _ = fmt.Fprintf(w, `{"releases":[%s]}`, releaseFixture(1, "v1-rc1", "project/client", now, "late"))
				case <-r.Context().Done():
				}
			})
			c.account, c.providers["github"] = account, provider
			conn.AppID, conn.Status, conn.CanRead, conn.Revision = "github", "active", true, 1
			conn.Actions = []string{assistant.GitHubReleaseAction}
			seedGitHubSourceAccount(t, c, conn, true)
			if err := c.store.Update("fixture.lease", "", "", func(st *state.State) error {
				s := &st.Assistant
				s.SyncEnabled, s.SyncOwner, s.SourceOwner = true, "alice", "alice"
				s.LeaseEpoch, s.LeaseUntil = 1, now.Add(time.Hour)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			source, err := c.AuthorizeGitHubSource(conn.ID, "project/client")
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			go func() { result <- c.PollGitHubSources(ctx, now) }()
			select {
			case <-entered:
			case <-ctx.Done():
				t.Fatal("the fixture did not receive the poll")
			}
			if err := c.store.Update("fixture.lease", "", "", func(st *state.State) error {
				if change == "expiry" {
					st.Assistant.LeaseUntil = now.Add(-time.Second)
				} else {
					st.Assistant.LeaseEpoch++
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			close(release)
			if err := <-result; err != nil {
				t.Fatal(err)
			}
			st, _ := c.store.Snapshot()
			if got := st.AssistantGitHubSource(source.ID); got.Baseline || len(got.Facts) != 0 || got.Status != "awaiting_baseline" {
				t.Fatalf("an old lease recorded a late source read: %+v", got)
			}
		})
	}
}

func seedGitHubSourceAccount(t *testing.T, c *Service, conn connectors.Connection, introduced bool) {
	t.Helper()
	if err := c.store.Update("fixture", "", "", func(st *state.State) error {
		st.Assistant.Enabled, st.Assistant.Introduced = true, introduced
		other := conn
		other.ID, other.OwnerID = "other-account", "bob"
		st.Connections = []connectors.Connection{conn, other}
		st.SetInstalled("github", true)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func releaseFixture(id int, tag, repository string, published time.Time, body string) string {
	data, _ := json.Marshal(map[string]any{
		"id": id, "tag_name": tag, "prerelease": true, "draft": false, "body": body,
		"html_url":     "https://github.com/" + repository + "/releases/tag/" + tag,
		"published_at": published,
	})
	return string(data)
}

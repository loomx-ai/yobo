package connections

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/connectors"
	"yobo/server/internal/state"
)

const githubReleasePageSize = 8

var (
	githubRepository = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/[a-z0-9_.-]{1,100}$`)
	githubRCTag      = regexp.MustCompile(`(?i)(^|[.\-_/])rc[0-9]*($|[.\-_/])`)
)

func (c *Service) WithSourceOwner(use func(string) error) error {
	return c.account.WithUser(use)
}

func (c *Service) GitHubSourceViews() []assistant.SourceView {
	out := []assistant.SourceView{}
	_ = c.WithSourceOwner(func(owner string) error {
		if owner == "" {
			return nil
		}
		st, _ := c.store.Snapshot()
		for _, source := range st.Assistant.Sources {
			if source.Revoked || source.OwnerID != owner {
				continue
			}
			status := source.Status
			if !st.AssistantGitHubSourceCurrent(source) {
				status = "authorization_changed"
			}
			out = append(out, assistant.SourceView{
				ID: source.ID, ConnectionID: source.ConnectionID, Repository: source.Repository, Status: status,
			})
		}
		return nil
	})
	return out
}

func (c *Service) AuthorizeGitHubSource(connectionID, repository string) (assistant.GitHubSource, error) {
	repository = strings.ToLower(strings.TrimSpace(repository))
	if !githubRepository.MatchString(repository) || strings.HasSuffix(repository, "/.") || strings.HasSuffix(repository, "/..") {
		return assistant.GitHubSource{}, errors.New("Enter a GitHub repository as owner/repository.")
	}
	var result assistant.GitHubSource
	err := c.WithSourceOwner(func(owner string) error {
		if owner == "" {
			return errors.New("Sign in to LoomX before adding a source.")
		}
		return c.store.Update("assistant.sources.changed", "", "", func(st *state.State) error {
			if !st.Assistant.Enabled || !st.Assistant.Introduced {
				return errors.New("Open the assistant conversation and enable proactive reminders first.")
			}
			conn := st.Connection(connectionID)
			if conn == nil || conn.OwnerID != owner {
				return errors.New("Choose a connected GitHub account with release read access.")
			}
			result = assistant.GitHubSource{
				ID: state.ID(), OwnerID: owner, ConnectionID: conn.ID, ConnectionRevision: conn.Revision,
				RemoteRevision: conn.RemoteRevision, InstallRevision: st.Install("github").Revision,
				Repository: repository, Revision: 1, Status: "awaiting_baseline",
			}
			if !st.AssistantGitHubSourceCurrent(result) {
				return errors.New("Choose a connected GitHub account with release read access.")
			}
			others := 0
			var previous *assistant.GitHubSource
			for i := range st.Assistant.Sources {
				source := &st.Assistant.Sources[i]
				if source.OwnerID != owner || source.Revoked {
					continue
				}
				if source.Repository == repository {
					if source.ConnectionID == connectionID && st.AssistantGitHubSourceCurrent(*source) {
						result = *source
						return nil
					}
					previous = source
					continue
				}
				others++
			}
			if others >= 5 {
				return errors.New("Choose up to five repositories to watch.")
			}
			if previous != nil {
				result.ID, result.Revision = previous.ID, previous.Revision+1
				*previous = result
			} else {
				st.Assistant.Sources = append(st.Assistant.Sources, result)
			}
			return nil
		})
	})
	return result, err
}

func (c *Service) RevokeGitHubSource(id string) error {
	return c.WithSourceOwner(func(owner string) error {
		return c.store.Update("assistant.sources.changed", "", "", func(st *state.State) error {
			source := st.AssistantGitHubSource(id)
			if owner == "" || source == nil || source.OwnerID != owner {
				return errors.New("GitHub source not found.")
			}
			if !source.Revoked {
				revision := source.Revision + 1
				*source = assistant.GitHubSource{ID: id, OwnerID: owner, Revision: revision, Revoked: true, Status: "revoked"}
			}
			return nil
		})
	})
}

func (c *Service) PollGitHubSources(ctx context.Context, now time.Time) error {
	var source assistant.GitHubSource
	var conn connectors.Connection
	var generation uint64
	var leaseEpoch int64
	err := c.WithSourceOwner(func(owner string) error {
		if owner == "" {
			return nil
		}
		st, _ := c.store.ReadOnly()
		if !st.Assistant.Processing(now) {
			return nil
		}
		var due string
		for _, candidate := range st.Assistant.Sources {
			if candidate.OwnerID == owner && !candidate.NextPoll.After(now) && st.AssistantGitHubSourceCurrent(candidate) {
				due = candidate.ID
				break
			}
		}
		if due == "" {
			return nil
		}
		return c.store.Update("assistant.sources.checked", "", "", func(st *state.State) error {
			candidate := st.AssistantGitHubSource(due)
			if candidate == nil || candidate.OwnerID != owner || candidate.NextPoll.After(now) ||
				!st.Assistant.Processing(now) || !st.AssistantGitHubSourceCurrent(*candidate) {
				return nil
			}
			candidate.NextPoll = now.Add(2 * time.Minute)
			candidate.Attempt = state.ID()
			source, conn, generation = *candidate, *st.Connection(candidate.ConnectionID), st.Assistant.Generation
			leaseEpoch = st.Assistant.LeaseEpoch
			return nil
		})
	})
	if err != nil || source.ID == "" {
		return err
	}
	request, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	releases, readErr := c.readGitHubReleases(request, conn, source.Repository, now)
	return c.WithSourceOwner(func(owner string) error {
		if owner != source.OwnerID || ctx.Err() != nil {
			return nil
		}
		return c.store.Update("assistant.sources.checked", "", "", func(st *state.State) error {
			current := st.AssistantGitHubSource(source.ID)
			if current == nil || current.Attempt != source.Attempt || current.Revision != source.Revision ||
				!st.Assistant.Processing(time.Now()) || st.Assistant.Generation != generation || st.Assistant.LeaseEpoch != leaseEpoch ||
				!st.AssistantGitHubSourceCurrent(*current) {
				return nil
			}
			current.Attempt = ""
			if readErr != nil {
				current.Status = "unavailable"
				current.NextPoll = now.Add(5 * time.Minute)
				return nil
			}
			applyGitHubReleases(current, releases, now.UTC())
			return nil
		})
	})
}

func (c *Service) readGitHubReleases(ctx context.Context, conn connectors.Connection, repo string, now time.Time) ([]assistant.ReleaseFact, error) {
	provider := c.provider(conn.AppID)
	if provider == nil {
		return nil, errors.New("GitHub is unavailable.")
	}
	owner, name, _ := strings.Cut(repo, "/")
	input, err := json.Marshal(map[string]any{"owner": owner, "repo": name, "perPage": githubReleasePageSize, "page": 1})
	if err != nil {
		return nil, err
	}
	raw, err := provider.Read(ctx, conn, assistant.GitHubReleaseAction, connectors.ConnectorPayload{Resource: repo, Input: input})
	if err != nil {
		return nil, err
	}
	var response struct {
		Releases *[]struct {
			ID          uint64    `json:"id"`
			Tag         string    `json:"tag_name"`
			HTMLURL     string    `json:"html_url"`
			PublishedAt time.Time `json:"published_at"`
			Draft       bool      `json:"draft"`
			Prerelease  bool      `json:"prerelease"`
		} `json:"releases"`
	}
	invalid := errors.New("GitHub did not return usable releases for this repository.")
	if len(raw) > 128*1024 || json.Unmarshal(raw, &response) != nil || response.Releases == nil ||
		len(*response.Releases) > githubReleasePageSize {
		return nil, invalid
	}
	seen := map[uint64]bool{}
	releases := make([]assistant.ReleaseFact, 0, len(*response.Releases))
	for _, rawRelease := range *response.Releases {
		tag := rawRelease.Tag
		origin, err := url.Parse(rawRelease.HTMLURL)
		if rawRelease.ID == 0 || tag == "" || len(tag) > 200 || strings.ContainsAny(tag, "\r\n\t") ||
			seen[rawRelease.ID] || err != nil || origin.Scheme != "https" || origin.Host != "github.com" ||
			origin.User != nil || !strings.HasPrefix(strings.ToLower(origin.Path), "/"+repo+"/releases/tag/") {
			return nil, invalid
		}
		seen[rawRelease.ID] = true
		release := assistant.ReleaseFact{ID: strconv.FormatUint(rawRelease.ID, 10), Version: "not_rc"}
		if !rawRelease.Draft && !rawRelease.PublishedAt.IsZero() && !rawRelease.PublishedAt.After(now.Add(5*time.Minute)) &&
			(rawRelease.Prerelease || githubRCTag.MatchString(tag)) {
			published := rawRelease.PublishedAt.UTC()
			release.Version = hash(release.ID + "\x00" + tag + "\x00" + published.Format(time.RFC3339Nano))
			release.Tag, release.Repository = tag, repo
			release.URL = "https://github.com/" + repo + "/releases/tag/" + url.PathEscape(tag)
			release.PublishedAt = published
		}
		releases = append(releases, release)
	}
	return releases, nil
}

func applyGitHubReleases(source *assistant.GitHubSource, releases []assistant.ReleaseFact, now time.Time) {
	seen := make([]assistant.SeenRelease, 0, len(releases)+len(source.Seen))
	facts := make([]assistant.ReleaseFact, 0, len(releases))
	for _, release := range releases {
		seen = append(seen, assistant.SeenRelease{ID: release.ID, Version: release.Version})
		if release.PublishedAt.IsZero() || !release.PublishedAt.Add(7*24*time.Hour).After(now) {
			continue
		}
		i := slices.IndexFunc(source.Seen, func(previous assistant.SeenRelease) bool { return previous.ID == release.ID })
		if source.Baseline && (i < 0 || source.Seen[i].Version != release.Version) {
			release.ObservedAt = now
			facts = append(facts, release)
		} else if j := slices.IndexFunc(source.Facts, func(previous assistant.ReleaseFact) bool {
			return previous.ID == release.ID && previous.Version == release.Version
		}); j >= 0 {
			facts = append(facts, source.Facts[j])
		}
	}
	for _, previous := range source.Seen {
		if len(seen) == 80 {
			break
		}
		if !slices.ContainsFunc(seen, func(latest assistant.SeenRelease) bool { return latest.ID == previous.ID }) {
			seen = append(seen, previous)
		}
	}
	source.Seen, source.Facts, source.LastSuccess = seen, facts, now
	source.Status, source.Baseline = "ready", true
}

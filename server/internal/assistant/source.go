package assistant

import "time"

const GitHubReleaseAction = "read.github.list_releases"

type GitHubSource struct {
	ID                 string        `json:"id"`
	OwnerID            string        `json:"ownerId"`
	ConnectionID       string        `json:"connectionId"`
	ConnectionRevision int           `json:"connectionRevision"`
	RemoteRevision     int           `json:"remoteRevision"`
	InstallRevision    int           `json:"installRevision"`
	Repository         string        `json:"repository"`
	Revision           int           `json:"revision"`
	Revoked            bool          `json:"revoked,omitempty"`
	Status             string        `json:"status"`
	Baseline           bool          `json:"baseline,omitempty"`
	Seen               []SeenRelease `json:"seen,omitempty"`
	Facts              []ReleaseFact `json:"facts,omitempty"`
	LastSuccess        time.Time     `json:"lastSuccess"`
	NextPoll           time.Time     `json:"nextPoll"`
	Attempt            string        `json:"attempt,omitempty"`
}

type SourceView struct {
	ID           string `json:"id"`
	ConnectionID string `json:"connectionId"`
	Repository   string `json:"repository"`
	Status       string `json:"status"`
}

type SeenRelease struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

type ReleaseFact struct {
	ID          string    `json:"id"`
	Version     string    `json:"version"`
	Tag         string    `json:"tag"`
	Repository  string    `json:"repository"`
	URL         string    `json:"url"`
	PublishedAt time.Time `json:"publishedAt"`
	ObservedAt  time.Time `json:"observedAt"`
}

type ReleaseEvidence struct {
	SourceID       string `json:"sourceId"`
	SourceRevision int    `json:"sourceRevision"`
	ReleaseID      string `json:"releaseId"`
	ReleaseVersion string `json:"releaseVersion"`
}

func (s GitHubSource) Evidence(f ReleaseFact) ReleaseEvidence {
	return ReleaseEvidence{s.ID, s.Revision, f.ID, f.Version}
}

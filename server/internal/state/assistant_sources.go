package state

import (
	"time"

	"yobo/server/internal/assistant"
	"yobo/server/internal/connectors"
)

func (st *State) AssistantGitHubSource(id string) *assistant.GitHubSource {
	for i := range st.Assistant.Sources {
		if st.Assistant.Sources[i].ID == id {
			return &st.Assistant.Sources[i]
		}
	}
	return nil
}

func (st *State) AssistantGitHubSourceCurrent(source assistant.GitHubSource) bool {
	conn := st.Connection(source.ConnectionID)
	app := st.Install("github")
	return !source.Revoked && conn != nil && conn.Status == "active" &&
		!conn.RevokedLocally && conn.AppID == "github" && conn.CanRead &&
		conn.RemoteID != "" && conn.OwnerID != "" && conn.OwnerID == source.OwnerID &&
		conn.Revision == source.ConnectionRevision && conn.RemoteRevision == source.RemoteRevision &&
		app.Enabled && app.Revision == source.InstallRevision &&
		connectors.Allows(*conn, assistant.GitHubReleaseAction)
}

func (st *State) AssistantGitHubFact(owner string, evidence assistant.ReleaseEvidence, at time.Time) *assistant.ReleaseFact {
	source := st.AssistantGitHubSource(evidence.SourceID)
	if source == nil || source.OwnerID != owner || source.Revision != evidence.SourceRevision ||
		source.Status != "ready" || !st.AssistantGitHubSourceCurrent(*source) ||
		!source.LastSuccess.Add(10*time.Minute).After(at) {
		return nil
	}
	for i := range source.Facts {
		fact := &source.Facts[i]
		if fact.ID == evidence.ReleaseID && fact.Version == evidence.ReleaseVersion &&
			fact.PublishedAt.Add(7*24*time.Hour).After(at) {
			return fact
		}
	}
	return nil
}

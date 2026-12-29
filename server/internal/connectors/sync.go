package connectors

import (
	"slices"
	"time"
)

type RemoteConnection struct {
	Connection
	OriginAttemptID string `json:"originAttemptId"`
}

type SyncChanges struct {
	ExpiredApprovals   []string
	PendingRevocations []Connection
}

// Sync reconciles one account's cloud catalog without importing duplicate or abandoned connections.
func (st *LocalState) Sync(owner, locale string, previous []AppInstall, connections []RemoteConnection, newID func() string) (changes SyncChanges) {
	remoteIDs := map[string]int{}
	remoteOrigins := map[[2]string]int{}
	for _, remote := range connections {
		remoteIDs[remote.ID]++
		remoteOrigins[[2]string{remote.AppID, remote.OriginAttemptID}]++
	}
	changedApps := map[string]bool{}
	for _, install := range st.AppInstalls {
		if install != findInstall(previous, install.ID) {
			changedApps[install.ID] = true
		}
	}
	discardingApps := map[string]bool{}
	discardedOrigins := map[[2]string]*ConnectorLink{}
	for i := range st.ConnectorLinks {
		l := &st.ConnectorLinks[i]
		if l.DiscardPending && l.OwnerID == owner {
			discardingApps[l.AppID] = true
			origin := [2]string{l.AppID, l.ProviderID}
			if _, duplicate := discardedOrigins[origin]; duplicate {
				discardedOrigins[origin] = nil
			} else {
				discardedOrigins[origin] = l
			}
		}
	}
	for _, row := range connections {
		remote := row.Connection
		if changedApps[remote.AppID] || !ValidApp(remote.AppID) || remote.ID == "" ||
			remoteIDs[remote.ID] != 1 || remote.Subject == "" || remote.Revision < 1 {
			continue
		}
		var existing *Connection
		for i := range st.Connections {
			if st.Connections[i].OwnerID == owner && st.Connections[i].RemoteID == remote.ID {
				existing = &st.Connections[i]
				break
			}
		}
		if existing != nil {
			if remote.AppID != existing.AppID {
				continue
			}
			if existing.RevokedLocally {
				if !existing.RevocationConfirmed && remote.Status == "disconnected" {
					existing.ConfirmRevocation(locale)
				}
				continue
			}
			hasRemoteActions := remote.Actions != nil || remote.AppID == "github"
			if existing.RemoteRevision != remote.Revision || existing.Status != remote.Status ||
				existing.CanRead != remote.CanRead || existing.CanSend != remote.CanSend ||
				hasRemoteActions && !slices.Equal(existing.Actions, remote.Actions) {
				existing.Revision++
				changes.ExpiredApprovals = append(changes.ExpiredApprovals, st.ExpireIntents(func(in ConnectorIntent) bool { return in.ConnectionID == existing.ID })...)
			}
			existing.RemoteRevision = remote.Revision
			existing.Status = remote.Status
			existing.CanRead, existing.CanSend, existing.Notice = remote.CanRead, remote.CanSend, remote.Notice
			if hasRemoteActions {
				existing.Actions = remote.Actions
			}
			continue
		}
		origin := [2]string{remote.AppID, row.OriginAttemptID}
		discarded, matchesDiscard := discardedOrigins[origin]
		if matchesDiscard {
			if row.OriginAttemptID == "" || discarded == nil || remoteOrigins[origin] != 1 ||
				!slices.Contains([]string{"active", "revocation_pending", "disconnected"}, remote.Status) {
				continue
			}
		} else if install := st.Install(remote.AppID); remote.Status != "active" ||
			discardingApps[remote.AppID] && (row.OriginAttemptID == "" || remoteOrigins[origin] != 1) ||
			install.ID != "" && !install.Enabled {
			continue
		}
		remote.RemoteID = remote.ID
		remote.ID = newID()
		remote.OwnerID = owner
		remote.RemoteRevision = remote.Revision
		remote.Revision = 1
		remote.Created = time.Now().UTC().Format(time.RFC3339Nano)
		if matchesDiscard {
			if remote.Status != "disconnected" {
				retired, expired := st.RetireUnlinked(remote, locale)
				changes.PendingRevocations = append(changes.PendingRevocations, retired)
				changes.ExpiredApprovals = append(changes.ExpiredApprovals, expired...)
			}
			discarded.DiscardPending, discarded.ProviderID = false, ""
			continue
		}
		st.Connections = append(st.Connections, remote)
		if !st.Install(remote.AppID).Enabled {
			st.AppInstalls = append(st.AppInstalls, AppInstall{ID: remote.AppID, Enabled: true, Revision: 1})
		}
	}
	return changes
}

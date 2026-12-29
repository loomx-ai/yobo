package migration

import "yobo/server/internal/state"

// Receiver checks the same transfer before I/O and in the committing transaction.
// Authorize verifies the live grant and the signed offer against the current row.
type Receiver struct {
	Request   state.Migration
	Authorize func(*state.State) error
}

func (r Receiver) Inspect(st *state.State, action string) (state.Migration, error) {
	if r.Authorize == nil {
		return state.Migration{}, state.ErrSyncForbidden
	}
	if err := r.Authorize(st); err != nil {
		return state.Migration{}, err
	}
	if st.EnvironmentHold != "" {
		return state.Migration{}, state.ErrMigrationLocked
	}
	m := r.Request
	prior, exists := st.Sync.Migrations[m.ID]
	if action == "preflight" {
		return prior, checkSuccessor(st, m)
	}
	if m.TargetEpoch != st.Sync.DataEpoch || m.Size <= 0 || m.Size > MaxBytes || !isHexID(m.Checksum, 32) {
		return prior, state.ErrSyncConflict
	}
	if prior.Phase == "published" {
		if action == "publish" && (prior.Prepared != m.Prepared || prior.Decision != m.Decision) {
			return prior, state.ErrSyncConflict
		}
		return prior, nil
	}
	if action == "abort" {
		return prior, nil
	}
	if action == "offer" && !exists {
		return prior, checkSuccessor(st, m)
	}
	if prior.Phase != "receiving" && prior.Phase != "prepared" {
		return prior, state.ErrSyncConflict
	}
	if action == "publish" && (prior.Phase != "prepared" || prior.Prepared == "" || prior.Prepared != m.Prepared || m.Decision == "") {
		return prior, state.ErrSyncConflict
	}
	return prior, nil
}

// Replay is evaluated outside the transaction. An expired staged credential
// requires a fresh prepare even though the target already signed the archive.
func Replay(action string, prior state.Migration, hasCredential func() bool) bool {
	return prior.Phase == "published" ||
		prior.Phase == "prepared" && (action == "offer" || action == "prepare") && hasCredential()
}

func (r Receiver) Prepare(st *state.State, bundle Bundle, proof string) error {
	prior, err := r.Inspect(st, "prepare")
	if err != nil {
		return err
	}
	if proof == "" || prior.Phase == "published" || prior.Phase == "prepared" && prior.Prepared != proof {
		return state.ErrSyncConflict
	}
	if err := checkSuccessor(st, r.Request); err != nil {
		return err
	}
	if err := bundle.Validate(st, r.Request); err != nil {
		return err
	}
	if prior.Phase != "prepared" {
		prior.Phase, prior.Prepared = "prepared", proof
		st.SaveMigration(prior)
	}
	return nil
}

func checkSuccessor(st *state.State, m state.Migration) error {
	if st.Bot(m.Target.Bot) != nil || st.Conversation(m.Target.Conversation) != nil {
		return state.ErrSyncConflict
	}
	var latest state.MigrationOwner
	for _, o := range st.Sync.MigrationOwners {
		if o.Identity != m.Identity {
			continue
		}
		if o.Phase != "retired" {
			return state.ErrMigrationLocked
		}
		if o.Version > latest.Version {
			latest = o
		}
	}
	if latest.Version > 0 && (m.Version <= latest.Version ||
		m.Version == latest.Version+1 && (m.PriorProof != latest.Proof || m.Source != latest.Address)) {
		return state.ErrSyncConflict
	}
	return nil
}

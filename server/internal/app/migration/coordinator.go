package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"yobo/server/internal/state"
)

const prepareTimeout = 5 * time.Minute

type Rejection interface {
	error
	Status() int
}

// Transport, credential and live-execution operations belong to the host.
// The coordinator chooses the next safe action from durable ownership state.
type Coordinator struct {
	Store                    *state.Store
	Revoked                  func(state.Migration) bool
	Prune                    func(state.Migration, bool)
	Current                  func(*state.State, state.Migration, bool) bool
	Online                   func(state.Migration) bool
	RecordOnline             func(state.Migration)
	Cancel                   func(string, string, func(*state.State) bool) error
	Transfer, Publish, Abort func(context.Context, *state.State, state.Migration) error
	Directory                func(string, string) string
}

func (h *Coordinator) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		h.Advance(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Coordinator) Advance(ctx context.Context) {
	st := h.Store.BusinessView()
	for _, m := range st.Sync.Migrations {
		if ctx.Err() != nil {
			return
		}
		if m.Source.Environment != st.Sync.EnvironmentID {
			if m.Target.Environment == st.Sync.EnvironmentID && (m.Phase == "receiving" || m.Phase == "prepared") {
				obsolete := m.DingTalk.Account != "" && (m.TargetEpoch != st.Sync.DataEpoch || h.Revoked(m))
				if obsolete || m.Phase == "receiving" && time.Since(time.Unix(m.Updated, 0)) > 24*time.Hour {
					h.Prune(m, obsolete)
				}
			}
			if m.Target.Environment == st.Sync.EnvironmentID && m.Phase == "published" && m.Online == "" &&
				m.DingTalk.Account != "" && h.Online(m) {
				h.RecordOnline(m)
			}
			continue
		}
		switch m.Phase {
		case "transferring":
			if time.Since(time.Unix(m.Updated, 0)) > prepareTimeout || !h.Current(&st, m, true) {
				_ = h.Cancel(m.ID, "migration_prepare_expired", nil)
				continue
			}
			err := h.Transfer(ctx, &st, m)
			var failure Rejection
			if errors.As(err, &failure) && failure.Status() >= 400 && failure.Status() < 500 && failure.Status() != 429 {
				_ = h.Cancel(m.ID, failure.Error(), nil)
			}
		case "decided":
			if h.Current(&st, m, true) {
				_ = h.Publish(ctx, &st, m)
			}
		case "cancelled":
			_ = os.Remove(filepath.Join(h.Directory("source", m.ID), "archive"))
			if m.Checksum == "" || !h.Current(&st, m, true) {
				continue
			}
			if h.Abort(ctx, &st, m) == nil {
				_ = h.Store.Update("conversation.migration.cleaned", "", "", func(st *state.State) error {
					m := st.Sync.Migrations[m.ID]
					m.Checksum = ""
					st.SaveMigration(m)
					return nil
				})
			}
		case "published":
			_ = os.Remove(filepath.Join(h.Directory("source", m.ID), "archive"))
		}
	}
}

func Decide(st *state.State, m state.Migration, currentBinding bool, checkIdle func() error) error {
	current := st.Sync.Migrations[m.ID]
	if current.Phase != "transferring" || !currentBinding {
		return state.ErrMigrationLocked
	}
	o := st.Sync.MigrationOwners[m.Source.Bot]
	if o.Phase != "frozen" || o.MigrationID != m.ID || o.Identity != m.Identity || o.Version+1 != m.Version || o.Proof != m.PriorProof {
		return state.ErrSyncConflict
	}
	active := o
	active.Phase = "active"
	st.SetMigrationOwner(m.Source.Bot, active)
	if err := checkIdle(); err != nil {
		return Conflict{err}
	}
	robot, _ := st.MigrationDingTalk(m.Source.Bot)
	if robot != m.DingTalk {
		return Conflict{state.ErrMigrationDingTalkShared}
	}
	if robot.Account != "" && !slices.Contains(o.DingTalk, robot) {
		o.DingTalk = append(o.DingTalk, robot)
	}
	st.SetMigrationOwner(m.Source.Bot, state.MigrationOwner{Identity: m.Identity, Version: m.Version, Address: m.Target,
		Phase: "retired", MigrationID: m.ID, Proof: m.Decision, DingTalk: o.DingTalk})
	m.Phase = "decided"
	st.SaveMigration(m)
	return nil
}

type Conflict struct{ error }

func (Conflict) Status() int { return 409 }

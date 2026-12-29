package execution

import (
	"errors"
	"slices"
	"sync"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/chat"
	"yobo/server/internal/state"
)

func (a *Service) PrepareHostHandover(cancel bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cancel {
		a.hostHandover.Store(false)
		a.signal()
		return nil
	}
	if len(a.active) != 0 {
		return ErrHostBusy
	}
	return a.EventTasks.WithListenersPaused(func() error {
		err := a.store.ReadSync(func(s state.SyncReader) error {
			for _, run := range s.State.Runs {
				if run.Status != "queued" && !terminal(run.Status) {
					return ErrHostBusy
				}
			}
			for _, intent := range s.State.ConnectorIntents {
				if intent.Status == "dispatching" {
					return ErrHostBusy
				}
			}
			// Publish the handover while still holding the same store lock
			// that protects a connector's transition to dispatching.
			a.hostHandover.Store(true)
			return nil
		})
		if err == nil {
			a.signal()
		}
		return err
	})
}

var ErrHostBusy = errors.New("Finish active work before switching host services.")

func (a *Service) HostHandover() bool { return a.hostHandover.Load() }

func (a *Service) CaptureSyncLive(scopes []string) (int64, []state.Run, map[string]chat.ReplyWindow, map[string][]chat.ProgressStep) {
	var sequence int64
	var active []state.Run
	var committed state.State
	progress := map[string][]chat.ProgressStep{}
	// Keep the inbox, reply window and durable state stable while sampling
	// each active attempt's tool progress. Project message positions afterward.
	a.mu.Lock()
	windows := a.replies.SnapshotWindows(func() {
		_ = a.store.ReadSync(func(r state.SyncReader) error {
			sequence = r.Sequence
			for run := range r.ActiveRuns {
				if !slices.Contains(scopes, run.ConversationID) {
					continue
				}
				if c := r.State.Conversation(run.ConversationID); c != nil && c.BotID == run.BotID {
					active = append(active, run)
					if inbox := a.liveInputs[run.ID]; inbox != nil {
						progress[run.ID] = inbox.progress.snapshot()
					}
				}
			}
			if len(active) != 0 {
				// Store updates replace the state, so this committed slice stays stable.
				committed = *r.State
			}
			return nil
		})
	})
	a.mu.Unlock()
	// Only a positioned stream needs history. Do that work outside the locks.
	messages := sync.OnceValue(committed.ChatMessages)
	for _, run := range active {
		window, ok := windows[run.ID]
		if !ok || window.Position.ID == "" {
			continue
		}
		history := messages()
		if i := chat.ReplyInsertIndex(history, run.ConversationID, window.Position.Created); i < len(history) {
			window.Position.BeforeMessageID = history[i].ID
			windows[run.ID] = window
		}
	}
	return sequence, active, windows, progress
}

func (a *Service) BotCommands() *botconfig.Commands {
	return &botconfig.Commands{Store: a.store, Engines: a.engines, Introduce: introduce, Wake: a.signal}
}

func (a *Service) CaptureState() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	return a.captureState(a.store.Snapshot)
}

func (a *Service) CaptureStateView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	return a.captureState(a.store.ReadOnly)
}

func (a *Service) CaptureLiveView() (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	return a.captureState(a.store.LiveView)
}

func (a *Service) captureState(read func() (state.State, int64)) (state.State, int64, map[string]string, map[string]chat.StreamPosition, []string, map[string][]chat.ProgressStep) {
	// Read persisted messages while holding the live reply lock across the handoff.
	var st state.State
	var sequence int64
	streams, positions := a.replies.Snapshot(func() { st, sequence = read() })
	a.mu.Lock()
	defer a.mu.Unlock()
	var viewing []string
	progress := map[string][]chat.ProgressStep{}
	for id, inbox := range a.liveInputs {
		if steps := inbox.progress.snapshot(); len(steps) > 0 {
			progress[id] = steps
		}
		if inbox.viewingImage.Load() {
			viewing = append(viewing, id)
		}
	}
	return st, sequence, streams, positions, viewing, progress
}

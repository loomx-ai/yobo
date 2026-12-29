package execution

import (
	"context"
	"errors"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
)

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
func instant(s string) time.Time { t, _ := time.Parse(time.RFC3339Nano, s); return t }

func (a *Service) signal() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

type runSlot struct{ bot, kind, work string }

func slotForRun(r state.Run) runSlot {
	if r.Automatic() {
		return runSlot{bot: r.BotID, kind: "automatic"}
	}
	if r.Role == "worker" || r.Phase == "worker" {
		return runSlot{bot: r.BotID, kind: "worker", work: r.WorkItemID}
	}
	return runSlot{bot: r.BotID, kind: "router"}
}

func (a *Service) DispatchNext() {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Make completed results visible before starting the next conversation turn.
	a.flushDeliveries()
	st := a.store.BusinessView()
	if a.ctx.Err() != nil || st.EnvironmentHold != "" || a.hostHandover.Load() {
		return
	}
	busy := map[runSlot]bool{}
	for _, r := range st.Runs {
		if a.active[r.ID] != nil {
			busy[slotForRun(r)] = true
		}
	}
	var candidates []work.Candidate
	for i := range st.Runs {
		r := &st.Runs[i]
		if r.Status != "queued" || busy[slotForRun(*r)] || st.MigrationLocked(r.BotID) || r.Historical {
			continue
		}
		if r.DingTalkReceipt != "" {
			if previous := dingtalkchannel.PreviousImageMessage(&st, *r); previous != nil {
				if prior := st.Run(previous.RunID); prior != nil && prior.Status == "preparing" {
					continue
				}
			}
		}
		if r.ParentID != "" && r.WorkItemID == "" && r.Role != "router_summary" {
			continue
		} // unverified legacy record
		background := r.Automatic()
		if background && r.Engine != "" && a.routineRuntimePending(r.Engine) {
			continue
		}
		candidates = append(candidates, work.Candidate{RunIndex: i, Background: background})
	}
	index, streak := work.Next(candidates, a.foregroundStreak)
	if index == -1 {
		return
	}
	a.foregroundStreak = streak
	r := &st.Runs[index]
	if w := st.WorkItem(r.WorkItemID); w != nil {
		expiry := w.QueueExpiry()
		if !expiry.At.IsZero() && time.Now().After(expiry.At) {
			_ = a.status(r.ID, expiry.Status, "expired", "", errors.New(expiry.Reason))
			a.signal()
			return
		}
	}
	dispatch := a.registerRun(*r)
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		dispatch()
	}()
	// Fill independent slots immediately, including when this Run awaits approval.
	a.signal()
}

// Register under mu before publishing the goroutine. A stop can commit in
// between registration and execution, before any native attempt exists.
func (a *Service) registerRun(r state.Run) func() {
	ctx, cancel := context.WithCancel(a.ctx)
	a.active[r.ID] = cancel
	a.openRunInbox(r.ID)
	return func() {
		defer cancel()
		defer func() {
			a.mu.Lock()
			delete(a.active, r.ID)
			a.closeRunInbox(r.ID)
			a.mu.Unlock()
			a.signal()
		}()
		if r.Source == eventWorkSource {
			a.runEventWork(ctx, r)
		} else if r.Role == "router_summary" {
			a.summarize(ctx, r)
		} else if r.Role == "worker" || r.Phase == "worker" {
			a.work(ctx, r)
		} else {
			a.process(ctx, r)
		}
	}
}

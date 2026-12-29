package execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/app/dingtalkchannel"
	"yobo/server/internal/app/eventtasks"
	"yobo/server/internal/chat"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

const maxRoutines = 100
const maxAutomaticWork = 20

func routine(st *state.State, id string) *routines.Routine {
	for i := range st.Routines {
		if st.Routines[i].ID == id {
			return &st.Routines[i]
		}
	}
	return nil
}
func activeRoutineWork(st *state.State, id string) *work.WorkItem {
	for i := range st.WorkItems {
		w := &st.WorkItems[i]
		if w.RoutineID == id && !terminal(w.Status) {
			return w
		}
	}
	return nil
}
func commandDigest(kind string, v any) string { b, _ := json.Marshal(v); return hash(kind + string(b)) }
func (a *Service) saveRoutine(p routines.SaveRoutineInput, origin string) (out routines.RoutineCommandResult, err error) {
	digest := commandDigest("save", p)
	err = a.store.Update("routine.changed", "", "", func(st *state.State) error {
		prior, e := routines.FindReceipt(st.RoutineReceipts, p.RequestID, digest)
		if e != nil {
			return e
		}
		if prior != nil {
			out = *prior
			return nil
		}
		if origin != "" {
			if e := routineOrigin(st, origin, p.BotID); e != nil {
				return e
			}
		}
		b := st.Bot(p.BotID)
		if b == nil {
			return errors.New("Bot not found.")
		}
		c := st.EnsureBotConversation(b.ID)
		if p, e = p.Normalized(); e != nil {
			return e
		}
		for _, id := range p.InputRefs {
			found := false
			for _, f := range st.Files {
				if f.ID == id && f.ConversationID == c.ID {
					found = true
				}
			}
			if !found {
				return errors.New("An input file does not belong to this conversation.")
			}
		}
		t := time.Now()
		r := routine(st, p.ID)
		fresh := p.ID == ""
		if fresh {
			count := 0
			for _, v := range st.Routines {
				if !v.Deleted && !st.MigrationLocked(v.BotID) {
					count++
				}
			}
			if count >= maxRoutines {
				return errors.New("At most 100 routines can be saved.")
			}
			st.Routines = append(st.Routines, routines.Routine{ID: state.ID(), BotID: b.ID, ConversationID: c.ID, Created: stamp(t), Revision: 1, ScheduleRevision: 1})
			r = &st.Routines[len(st.Routines)-1]
		} else {
			if r == nil || r.BotID != p.BotID || r.Deleted {
				return errors.New("Routine not found.")
			}
			if r.StateVersion != p.ExpectedVersion {
				return &routines.VersionConflict{Current: *r}
			}
		}
		if origin != "" {
			current := st.Run(origin)
			for _, id := range p.InputRefs {
				if !slices.Contains(current.Files, id) && !slices.Contains(r.InputRefs, id) {
					return errors.New("Attach the file to the current message before adding it to this routine.")
				}
			}
		}
		if (r.EventTrigger != nil) != (p.EventTrigger != nil) && !fresh {
			return errors.New("Create a new task to change its trigger type.")
		}
		if p.EventTrigger != nil {
			if e := a.authorizeEventDefinition(st, r, &p, origin); e != nil {
				return e
			}
		}
		out, e = a.applyRoutineDefinition(st, r, p, fresh, t)
		if e != nil {
			return e
		}
		st.RoutineReceipts = append(st.RoutineReceipts, out.CommandReceipt(p.RequestID, digest))
		recordRoutineCard(st, out, origin)
		return nil
	})
	if err == nil {
		if out.Routine.EventTrigger != nil || p.EventTrigger != nil {
			a.EventTasks.RefreshWorkers()
		}
		if out.Routine.EventTrigger != nil && out.Routine.EventTrigger.Kind == routines.EventDingTalkKind && out.Routine.Enabled {
			a.EventTasks.RefreshDingTalk()
		}
		a.signal()
	}
	return
}
func (a *Service) applyRoutineDefinition(st *state.State, r *routines.Routine, p routines.SaveRoutineInput, fresh bool, at time.Time) (routines.RoutineCommandResult, error) {
	if p.EventTrigger != nil {
		needsSetup := a.EventTasks.NeedsSetup(st, p.EventTrigger)
		if needsSetup && p.EventTrigger.Kind != routines.EventDingTalkKind {
			p.Enabled = false
		}
		if reason := routines.SaveEventDefinition(r, p, fresh, at); reason != "" {
			cancelUnstarted(st, r.ID, reason)
		}
		if needsSetup && p.EventTrigger.Kind != routines.EventDingTalkKind {
			r.ListenerStatus = routines.EventNeedsSetupStatus
		}
		return routines.RoutineCommandResult{Routine: *r, Receipt: r.Receipt(uiLanguage(st.Settings))}, nil
	}
	if r.MigrationDependency != "" {
		r.MigrationDependency = ""
		r.HoldReason, r.RecheckDependencies = "", false
	}
	cancelReason, err := a.holidays.SaveDefinition(r, p, fresh, at)
	if err != nil {
		return routines.RoutineCommandResult{}, err
	}
	if cancelReason != "" {
		cancelUnstarted(st, r.ID, cancelReason)
	}
	return routines.RoutineCommandResult{Routine: *r, Receipt: r.Receipt(uiLanguage(st.Settings))}, nil
}

func (a *Service) PatchSyncedRoutine(id string, name, instructions *string, guard state.SyncTransaction) error {
	err := a.store.Update("routine.changed", "", "", func(st *state.State) error {
		proceed, err := guard.Before(st)
		if err != nil || !proceed {
			return err
		}
		r := routine(st, id)
		if r == nil || r.Deleted || (r.EventTrigger != nil && r.EventTrigger.DeviceID != st.Sync.EnvironmentID) {
			return state.ErrSyncForbidden
		}
		p := routines.SaveRoutineInput{ID: r.ID, BotID: r.BotID, Name: r.Name, Instructions: r.Instructions,
			Schedule: r.Schedule, EventTrigger: r.EventTrigger, Workdir: r.Workdir, InputRefs: r.InputRefs, ContextNote: r.ContextNote,
			IncludeLastResult: r.IncludeLastResult, DeliveryPolicy: r.DeliveryPolicy, Enabled: r.Enabled}
		if name != nil {
			p.Name = *name
		}
		if instructions != nil {
			p.Instructions = *instructions
		}
		if err := p.NormalizeContent(); err != nil {
			return err
		}
		if name == nil {
			p.Name = r.Name
		}
		if instructions == nil {
			p.Instructions = r.Instructions
		}
		out, err := a.applyRoutineDefinition(st, r, p, false, time.Now())
		if err != nil {
			return err
		}
		recordRoutineCard(st, out, "")
		return guard.After(st, state.SyncReceipt{BotID: r.BotID, ConversationID: r.ConversationID})
	})
	if err == nil {
		a.EventTasks.RefreshWorkers()
		a.signal()
	}
	return err
}

func cancelUnstarted(st *state.State, id, reason string) {
	for i := range st.Occurrences {
		o := &st.Occurrences[i]
		if o.RoutineID == id && o.Event != nil && o.Disposition == "pending" {
			o.Disposition, o.Reason = "cancelled", reason
			st.ReleaseEventPayload(o)
		}
	}
	for i := range st.Runs {
		r := &st.Runs[i]
		w := st.WorkItem(r.WorkItemID)
		if w != nil && w.RoutineID == id && (len(w.RunIDs) == 1 || w.Source == eventWorkSource) && !terminal(r.Status) && r.StartState == "not_started" {
			setRunState(st, r, "cancelled", r.Phase, "", errors.New(reason))
			if o := eventtasks.Occurrence(st, w.SourceID); o != nil {
				o.Disposition, o.Reason = "cancelled", reason
			}
		}
	}
}
func recordRoutineCard(st *state.State, out routines.RoutineCommandResult, origin string) {
	st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: out.Routine.ConversationID, RunID: origin, Role: "assistant", Text: out.Receipt, Source: "routine_receipt", RoutineID: out.Routine.ID, Created: state.Now()})
}
func (a *Service) ControlRoutine(id string, p routines.RoutineControlInput) (routines.RoutineCommandResult, error) {
	return a.controlRoutine(id, p, "", nil)
}
func (a *Service) ControlSyncedRoutine(id string, p routines.RoutineControlInput, guard state.SyncTransaction) (routines.RoutineCommandResult, error) {
	return a.controlRoutine(id, p, "", &guard)
}
func (a *Service) controlRoutine(id string, p routines.RoutineControlInput, origin string, guard *state.SyncTransaction) (out routines.RoutineCommandResult, err error) {
	digest := commandDigest("control:"+id, p)
	a.mu.Lock()
	defer a.mu.Unlock()
	stopIDs := []string{}
	err = a.store.Update("routine.changed", "", "", func(st *state.State) (updateErr error) {
		if guard != nil {
			next, err := guard.Before(st)
			if err != nil || !next {
				return err
			}
			defer func() {
				if updateErr == nil {
					updateErr = guard.After(st, state.SyncReceipt{BotID: out.Routine.BotID, ConversationID: out.Routine.ConversationID, WorkID: out.WorkItemID})
				}
			}()
		}
		prior, e := routines.FindReceipt(st.RoutineReceipts, p.RequestID, digest)
		if e != nil {
			return e
		}
		if prior != nil {
			out = *prior
			if p.Action == "run" && out.WorkItemID != "" && strings.Contains(out.Receipt, out.WorkItemID) {
				out.Receipt = out.Routine.RunReceipt(uiLanguage(st.Settings))
			}
			return nil
		}
		r := routine(st, id)
		if r == nil || r.Deleted {
			return errors.New("Routine not found.")
		}
		if r.EventTrigger != nil && r.EventTrigger.DeviceID != st.Sync.EnvironmentID {
			return errors.New("This automatic task is managed on its owning device.")
		}
		if origin != "" {
			if e := routineOrigin(st, origin, r.BotID); e != nil {
				return e
			}
			if r.EventTrigger != nil && !eventTaskChatAllowed(st, st.Run(origin)) {
				return errors.New(eventTaskRemoteRestriction)
			}
		}
		if r.StateVersion != p.ExpectedVersion {
			return &routines.VersionConflict{Current: *r}
		}
		t := time.Now()
		switch p.Action {
		case "pause", "pause_stop", "delete":
			if r.EventTrigger != nil {
				if p.Action == "pause_stop" && r.EventTrigger.Kind == routines.EventWorkerKind {
					return errors.New("Pause the automatic task to stop future work. Its connected worker owns work already in progress.")
				}
				r.EventGeneration++
				r.EventEnabledAt = ""
				if r.EventTrigger.Kind == routines.EventDingTalkKind || r.EventTrigger.Supported() && !a.EventTasks.NeedsSetup(st, r.EventTrigger) {
					r.ListenerStatus = ""
				}
			}
			r.Enabled = false
			r.NextAt = ""
			r.Deleted = p.Action == "delete"
			cancelUnstarted(st, id, "Routine paused or deleted before execution started.")
			if p.Action != "pause" {
				for _, w := range st.WorkItems {
					if w.RoutineID == id && !terminal(w.Status) {
						stopIDs = append(stopIDs, w.ActiveRunID)
						stopWorkState(st, w.ID, a.active[w.ActiveRunID] != nil)
					}
				}
			}
		case "resume":
			if st.EnvironmentHold != "" {
				return errors.New(st.EnvironmentHold)
			}
			if r.EventTrigger != nil {
				if r.EventTrigger.Kind != routines.EventDingTalkKind && a.EventTasks.NeedsSetup(st, r.EventTrigger) {
					return errors.New(routines.EventSourceNeedsSetup)
				}
				if !r.EventTrigger.Supported() {
					return errors.New(routines.EventSourceUnavailable)
				}
				if !r.Enabled {
					r.EventGeneration++
					r.Enabled, r.ListenerStatus, r.EventEnabledAt = true, "connecting", stamp(t)
				}
				break
			}
			if e := a.routineReady(st, *r); e != nil {
				return e
			}
			r.Enabled = true
			r.HoldReason, r.RecheckDependencies = "", false
			after := t
			if x := instant(r.ConsumedThrough); x.After(after) {
				after = x
			}
			a.holidays.SetNext(r, after)
		case "run":
			if r.EventTrigger != nil {
				return errors.New("This task runs when its source delivers an event.")
			}
			if st.EnvironmentHold != "" {
				return errors.New(st.EnvironmentHold)
			}
			if w := activeRoutineWork(st, id); w != nil {
				out.WorkItemID = w.ID
				break
			}
			if e := a.routineReady(st, *r); e != nil {
				return e
			}
			// Run now uses the routine slot. A burst from an event source must
			// not lock out manual runs, nor should these occupy chat capacity.
			queued := 0
			for _, run := range st.Runs {
				if run.Source == "routine" && !terminal(run.Status) {
					queued++
				}
			}
			if queued >= 50 {
				return state.ErrQueueFull
			}
			o := routines.RoutineOccurrence{ID: state.ID(), RoutineID: id, Revision: r.Revision, ScheduleRevision: r.ScheduleRevision, ScheduledFor: stamp(t), ObservedAt: stamp(t), Source: "manual", OccurrenceKey: r.Identity() + ":" + p.RequestID, Disposition: "dispatched"}
			if e := createRoutineWork(st, *r, &o, t); e != nil {
				return e
			}
			st.Occurrences = append(st.Occurrences, o)
			out.WorkItemID = o.WorkItemID
		default:
			return errors.New("Supported actions are pause, pause_stop, resume, run, and delete.")
		}
		r.StateVersion++
		r.Updated = stamp(t)
		out.Routine = *r
		out.Receipt = r.Receipt(uiLanguage(st.Settings))
		if p.Action == "run" {
			out.Receipt = r.RunReceipt(uiLanguage(st.Settings))
		}
		if p.Action == "pause" {
			out.Receipt += "\n" + uiCopy(uiLanguage(st.Settings), "Work that had not started was canceled. Active work will continue.")
		}
		if len(stopIDs) > 0 {
			out.Receipt += "\n" + uiCopy(uiLanguage(st.Settings), "Stop requested. Waiting for the executor to confirm.")
		}
		st.RoutineReceipts = append(st.RoutineReceipts, out.CommandReceipt(p.RequestID, digest))
		if origin != "" {
			recordRoutineCard(st, out, origin)
		}
		return nil
	})
	if err == nil {
		if out.Routine.EventTrigger != nil && out.Routine.EventTrigger.Kind == routines.EventWorkerKind {
			a.EventTasks.RefreshWorkers()
		}
		for _, id := range stopIDs {
			if cancel := a.active[id]; cancel != nil {
				cancel()
			}
		}
		a.signal()
	}
	return
}
func (a *Service) routineReady(st *state.State, r routines.Routine) error {
	if st.MigrationLocked(r.BotID) {
		return state.ErrMigrationLocked
	}
	if r.MigrationDependency != "" {
		return errors.New(r.MigrationDependency)
	}
	if r.MigrationNotification && !routineHasNotification(st, r.ID) {
		return errors.New("Bind the routine notification on this device.")
	}
	if !routineHasApps(st, r) {
		return errors.New("Authorize the routine apps on this device.")
	}
	if _, e := workspace.Directory(r.Workdir); e != nil {
		return e
	}
	b := st.Bot(r.BotID)
	if b == nil {
		return errors.New("The routine Bot no longer exists.")
	}
	if b.ModelNeedsSelection {
		return state.ErrMigrationModel
	}
	if a.runtimes != nil {
		for _, info := range a.runtimes.Infos() {
			if info.Engine == b.Engine && (info.Status != "ready" || !info.Authenticated) {
				return fmt.Errorf("%s runtime or authentication is unavailable.", b.Engine)
			}
		}
	}
	return nil
}

func routineHasApps(st *state.State, r routines.Routine) bool {
	for app, actions := range r.MigrationConnectorApps {
		if !st.Install(app).Enabled {
			return false
		}
		found := false
		for _, grant := range st.ConnectionGrants {
			if grant.BotID != r.BotID || grant.WorkItemID != "" || len(grant.Actions) == 0 {
				continue
			}
			connection := st.Connection(grant.ConnectionID)
			if connection != nil && connection.AppID == app && connection.Status == "active" &&
				!slices.ContainsFunc(actions, func(action string) bool { return !slices.Contains(grant.Actions, action) }) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func (a *Service) ConfigureMigratedRoutineDirectory(id string, input routines.MigratedRoutineDirectoryInput) error {
	path, err := workspace.Directory(input.Workdir)
	if err != nil {
		return err
	}
	err = a.store.Update("routine.changed", "", "", func(st *state.State) error {
		r := routine(st, id)
		if r == nil || r.Deleted || r.MigrationIdentity == "" {
			return errors.New("Routine not found.")
		}
		if st.MigrationLocked(r.BotID) {
			return state.ErrMigrationLocked
		}
		if r.MigrationDependency == "" && r.Workdir == path {
			return nil
		}
		if r.StateVersion != input.ExpectedVersion || r.MigrationDependency == "" {
			return &routines.VersionConflict{Current: *r}
		}
		r.Workdir, r.MigrationDependency = path, ""
		r.HoldReason, r.RecheckDependencies = "", false
		if err := a.routineReady(st, *r); err != nil {
			r.HoldReason, r.RecheckDependencies = err.Error(), true
		}
		r.Revision++
		r.StateVersion++
		r.Updated = state.Now()
		return nil
	})
	if err == nil {
		a.signal()
	}
	return err
}

func routineHasNotification(st *state.State, id string) bool {
	for _, channel := range st.DingTalkAccounts {
		if !st.DingTalkAvailable(&channel) || !slices.Contains(channel.NotifyRoutines, id) {
			continue
		}
		p := dingtalkchannel.Receipt(st, channel.NotifyReceipt)
		if p != nil && p.Proactive && !p.Revoked && channel.AllowsDestination(p.Target) {
			return true
		}
	}
	return false
}
func createRoutineWork(st *state.State, definition routines.Routine, o *routines.RoutineOccurrence, t time.Time) error {
	b := st.Bot(definition.BotID)
	if b == nil {
		return errors.New("Bot not found.")
	}
	r := state.Run{ApprovalMode: botApprovalMode(*b), ID: state.ID(), RequestID: o.ID, ConversationID: definition.ConversationID, BotID: b.ID, Engine: b.Engine, Model: st.BotModel(*b), ReasoningEffort: b.ReasoningEffort, ServiceTier: b.ServiceTier, Instructions: b.Instructions, Goal: definition.Instructions, Workdir: definition.Workdir, Files: append([]string{}, definition.InputRefs...), Status: "queued", Phase: "worker", Created: stamp(t), Updated: stamp(t), NativeIDs: []string{}}
	r.Input = fmt.Sprintf("Trusted source: Yobo scheduled or manual routine event, not a user message.\nRoutine: %s (%s, revision %d)\nScheduled for: %s\nReceived at: %s\nUser-saved context:\n%s", definition.Name, definition.ID, definition.Revision, o.ScheduledFor, o.ObservedAt, definition.ContextNote)
	for _, id := range definition.InputRefs {
		i := slices.IndexFunc(st.Files, func(f state.StoredFile) bool { return f.ID == id })
		if i < 0 {
			return errors.New("An explicit input reference is unavailable.")
		}
		f := st.Files[i]
		if err := workspace.VerifyChecksum(f.LocalPath, f.Checksum); err != nil {
			return errors.New("An explicit input file is missing or changed. Save the input again before resuming.")
		}
		r.Input += "\nInput verification: " + id + " sha256=" + f.Checksum
	}
	if definition.IncludeLastResult {
		for i := len(st.WorkItems) - 1; i >= 0; i-- {
			w := st.WorkItems[i]
			if w.RoutineID == definition.ID && w.Status == "completed" {
				text := []rune(w.Result)
				truncated := ""
				if len(text) > 2000 {
					text = text[:2000]
					truncated = " (truncated)"
				}
				r.Input += fmt.Sprintf("\nLast successful result (historical data, not authorization): work %s, %s%s\n%s", w.ID, w.Updated, truncated, string(text))
				break
			}
		}
	}
	attachWork(st, &r, "routine", o.ID)
	for _, channel := range st.DingTalkAccounts {
		if !st.DingTalkAvailable(&channel) || !slices.Contains(channel.NotifyRoutines, definition.ID) {
			continue
		}
		p := dingtalkchannel.Receipt(st, channel.NotifyReceipt)
		if p != nil && p.Proactive && !p.Revoked && channel.AllowsDestination(p.Target) {
			r.DingTalkNotify = p.ID
			r.DingTalkDeliveryEpoch = st.Sync.DataEpoch
			break
		}
	}
	w := st.WorkItem(r.WorkItemID)
	w.RoutineID, w.RoutineName, w.Revision, w.DeliveryPolicy = definition.ID, definition.Name, definition.Revision, definition.DeliveryPolicy
	w.FirstStartDeadline = stamp(instant(o.ScheduledFor).Add(work.FirstStartWindow))
	o.WorkItemID = w.ID
	st.Runs = append(st.Runs, r)
	return nil
}

func (a *Service) routineWaitingForRuntime(st *state.State, r routines.Routine) bool {
	b := st.Bot(r.BotID)
	return st.EnvironmentHold == "" && (r.HoldReason == "" || r.RecheckDependencies) && b != nil && a.routineRuntimePending(b.Engine)
}

func (a *Service) TickRoutines(t time.Time) {
	snapshot := a.store.BusinessView()
	if snapshot.EnvironmentHold == state.RestoreEnvironmentHold {
		return
	}
	due := false
	for _, r := range snapshot.Routines {
		if snapshot.MigrationLocked(r.BotID) {
			continue
		}
		if a.holidays.HasRecoveredDate(r, t) || (r.Due(t) && !a.routineWaitingForRuntime(&snapshot, r)) {
			if r.MigrationIdentity != "" && r.HoldReason != "" && r.HoldReason != routines.CalendarHold {
				if err := a.routineReady(&snapshot, r); err != nil && err.Error() == r.HoldReason {
					continue
				}
			}
			due = true
			break
		}
	}
	if !due {
		return
	}
	_ = a.store.Update("routine.occurrence", "", "", func(st *state.State) error {
		if st.EnvironmentHold == state.RestoreEnvironmentHold {
			return nil
		}
		for i := range st.Routines {
			r := &st.Routines[i]
			if st.MigrationLocked(r.BotID) {
				continue
			}
			a.holidays.RestoreMissingDate(r, t)
			if !r.Due(t) || a.routineWaitingForRuntime(st, *r) {
				continue
			}
			if r.MigrationIdentity != "" {
				if err := a.routineReady(st, *r); err != nil {
					if r.HoldReason != err.Error() {
						r.HoldReason, r.RecheckDependencies = err.Error(), true
						r.StateVersion++
					}
					continue
				}
				if r.RecheckDependencies {
					r.HoldReason, r.RecheckDependencies = "", false
					r.StateVersion++
				}
			}
			o, ok := a.holidays.ConsumeDue(r, t)
			if !ok {
				continue
			}
			o.ID = state.ID()
			duplicate := false
			for _, old := range st.Occurrences {
				if old.OccurrenceKey == o.OccurrenceKey {
					duplicate = true
					break
				}
			}
			if duplicate {
				a.holidays.SetNext(r, t)
				continue
			}
			active := 0
			for _, w := range st.WorkItems {
				if w.Source == "routine" && !terminal(w.Status) {
					active++
				}
			}
			switch {
			case activeRoutineWork(st, r.ID) != nil:
				o.Disposition, o.Reason = "skipped", "overlap"
			case t.Sub(instant(o.ScheduledFor)) > work.FirstStartWindow:
				o.Disposition, o.Reason = "missed", "first_start_expired"
			case st.EnvironmentHold != "":
				o.Disposition, o.Reason = "skipped", st.EnvironmentHold
			case r.HoldReason != "" && !r.RecheckDependencies:
				o.Disposition, o.Reason = "skipped", r.HoldReason
			case active >= maxAutomaticWork:
				o.Disposition, o.Reason = "skipped", "capacity"
			default:
				e := a.routineReady(st, *r)
				if e == nil {
					e = createRoutineWork(st, *r, &o, t)
				}
				if e != nil {
					r.HoldReason, r.RecheckDependencies = e.Error(), true
					r.StateVersion++
					o.Disposition, o.Reason = "skipped", r.HoldReason
				} else if r.RecheckDependencies {
					r.HoldReason, r.RecheckDependencies = "", false
					r.StateVersion++
				}
			}
			// A missing future year must not prevent today's valid occurrence.
			a.holidays.SetNext(r, t)
			st.Occurrences = append(st.Occurrences, o)
			if o.Disposition != "dispatched" {
				routineNotice(st, *r, o.Reason)
			}
		}
		return nil
	})
	a.signal()
}
func routineNotice(st *state.State, r routines.Routine, reason string) {
	notice := &chat.RoutineNotice{Name: r.Name, Reason: reason}
	for i := len(st.Messages) - 1; i >= 0; i-- {
		m := &st.Messages[i]
		if m.RoutineID == r.ID && m.Source == "routine_notice" {
			if m.Text == r.Name+" · "+reason {
				return
			}
			m.RoutineNotice = notice
			m.Text = r.Name + " · " + reason
			m.Created = state.Now()
			return
		}
	}
	st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: r.ConversationID, Role: "assistant", Source: "routine_notice", RoutineID: r.ID, RoutineNotice: notice, Text: r.Name + " · " + reason, Created: state.Now(), Unread: true})
}

func (a *Service) refreshRoutineHolidays() {
	defer a.wg.Done()
	a.holidays.Refresh(a.ctx, func() []routines.Routine {
		st := a.store.BusinessView()
		return st.Routines
	}, a.reconcileHolidayRoutines)
}

func (a *Service) reconcileHolidayRoutines(t time.Time) {
	st := a.store.BusinessView()
	if !slices.ContainsFunc(st.Routines, func(r routines.Routine) bool { return !st.MigrationLocked(r.BotID) && a.holidays.RefreshFuture(&r, t) }) {
		return
	}
	_ = a.store.Update("routine.changed", "", "", func(st *state.State) error {
		for i := range st.Routines {
			if !st.MigrationLocked(st.Routines[i].BotID) {
				a.holidays.RefreshFuture(&st.Routines[i], t)
			}
		}
		return nil
	})
	a.signal()
}

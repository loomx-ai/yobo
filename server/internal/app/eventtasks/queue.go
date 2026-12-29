package eventtasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"yobo/server/internal/app/botconfig"
	"yobo/server/internal/eventactions"
	"yobo/server/internal/eventsource"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/telemetry"
	"yobo/server/internal/work"
)

const eventWorkSource = work.SourceEventTask

var eventURLText = regexp.MustCompile(`https://\S+`)

func Occurrence(st *state.State, id string) *routines.RoutineOccurrence {
	for i := range st.Occurrences {
		if st.Occurrences[i].ID == id && st.Occurrences[i].Event != nil {
			return &st.Occurrences[i]
		}
	}
	return nil
}

func requestMentions(text string, prompts ...string) bool {
	text = strings.ToLower(eventURLText.ReplaceAllString(text, " "))
	for _, phrase := range prompts {
		if strings.Contains(text, strings.ToLower(phrase)) ||
			strings.Contains(text, strings.ToLower(automaticCopy(phrase, "zh-CN"))) ||
			strings.Contains(text, strings.ToLower(automaticCopy(phrase, "zh-TW"))) {
			return true
		}
	}
	return false
}

func (a *Scheduler) acceptTaskEvent(cfg listenerKey, members map[string]int, event eventsource.Event) error {
	source := "app"
	if cfg.Kind == routines.EventDingTalkKind {
		source = "channel"
	}
	telemetry.Count("event_source", source, "received")
	var subject string
	switch cfg.Kind {
	case "query":
		var candidate bool
		if subject, candidate = filterMRQuery(event); !candidate {
			telemetry.Count("event_source", source, "filtered")
			return nil
		}
	case routines.EventDingTalkKind:
		// One account stream can feed multiple tasks. Avoid a store transaction
		// for unrelated messages and recheck membership inside the transaction.
		st := a.store.BusinessView()
		if !slices.ContainsFunc(st.Routines, func(r routines.Routine) bool {
			return acceptsTaskEvent(&st, r, cfg, members, event)
		}) {
			telemetry.Count("event_source", source, "filtered")
			return nil
		}
		subject = event.ObjectID
	default:
		return nil
	}
	received := time.Now()
	var queued, duplicates int64
	err := a.store.Update("routine.event", "", "", func(st *state.State) error {
		if a.life.Suspended() || a.ctx.Err() != nil {
			return nil
		}
		for _, r := range st.Routines {
			if !acceptsTaskEvent(st, r, cfg, members, event) {
				continue
			}
			projected := routines.EventReceipt{
				Trigger: *r.EventTrigger, SourceID: event.ID, MessageID: event.MessageID,
				ConversationID: event.ConversationID, SenderID: event.SenderID, Group: event.Group,
			}
			projected.Subject = subject
			key := commandDigest("event:"+r.Identity(), []string{cfg.Kind, cfg.Profile, event.ID})
			if cfg.Kind == routines.EventDingTalkKind && event.MessageID != "" {
				projected.BusinessKey = commandDigest("message", []string{cfg.Profile, event.ConversationID, event.MessageID})
			}
			if slices.ContainsFunc(st.Occurrences, func(old routines.RoutineOccurrence) bool {
				return old.OccurrenceKey == key || projected.BusinessKey != "" && old.RoutineID == r.ID &&
					old.Event != nil && old.Event.BusinessKey == projected.BusinessKey
			}) {
				duplicates++
				continue
			}
			o := routines.RoutineOccurrence{
				ID: state.ID(), RoutineID: r.ID, Revision: r.Revision, ScheduledFor: stamp(event.CreatedAt), ObservedAt: stamp(received),
				Source: cfg.Kind, OccurrenceKey: key, Disposition: "pending", Event: &projected,
			}
			if cfg.Kind == routines.EventDingTalkKind {
				projected.Payload = event.Payload
				a.queueAgent(st, r, &o)
			}
			st.Occurrences = append(st.Occurrences, o)
			queued++
		}
		return nil
	})
	if err == nil {
		if queued > 0 {
			telemetry.Count("event_source", source, "matched")
			telemetry.Observe("event_source", source, "queued", queued)
		}
		if duplicates > 0 {
			telemetry.Observe("event_source", source, "deduplicated", duplicates)
		}
		a.life.Wake()
	}
	return err
}

func acceptsTaskEvent(st *state.State, r routines.Routine, cfg listenerKey, members map[string]int, e eventsource.Event) bool {
	generation, member := members[r.ID]
	if !member || generation != r.EventGeneration || !canListen(st, r) || eventConfig(r) != cfg || !acceptsEventAt(r, e) {
		return false
	}
	return cfg.Kind != routines.EventDingTalkKind || r.EventTrigger.Filter.Matches(e)
}

// CanStartAgent checks the live task again when committing the execution
// intent. A pause, edit or account change can race preflight or a continuation.
func CanStartAgent(st *state.State, run state.Run) bool {
	w := st.WorkItem(run.WorkItemID)
	if w == nil || w.ActiveRunID != run.ID || w.Source != eventWorkSource {
		return false
	}
	r := routine(st, w.RoutineID)
	o := Occurrence(st, w.SourceID)
	return r != nil && canListen(st, *r) && r.BotID == run.BotID && r.ConversationID == run.ConversationID &&
		r.EventTrigger.Kind == routines.EventDingTalkKind && o != nil && o.RoutineID == r.ID && o.Revision == r.Revision &&
		o.WorkItemID == w.ID && o.Disposition == "dispatched" && o.Event.Trigger.Supported() &&
		o.Event.Trigger.Kind == r.EventTrigger.Kind && o.Event.Trigger.Profile == r.EventTrigger.Profile &&
		o.Event.Trigger.DeviceID == st.Sync.EnvironmentID && json.Valid(o.Event.Payload)
}

// Commit the source receipt and queued work together. Only the normal Bot
// dispatcher may launch the Agent, including after a restart.
func (a *Scheduler) queueAgent(st *state.State, r routines.Routine, o *routines.RoutineOccurrence) {
	b := st.Bot(r.BotID)
	run := state.Run{
		ID: state.ID(), RequestID: o.ID, ConversationID: r.ConversationID, BotID: b.ID,
		Engine: b.Engine, Model: st.BotModel(*b), ReasoningEffort: b.ReasoningEffort, ServiceTier: b.ServiceTier,
		ApprovalMode: botconfig.ApprovalMode(*b), Instructions: b.Instructions, Goal: r.Instructions, Workdir: r.Workdir,
		Status: "queued", Phase: "worker", Created: o.ObservedAt, Updated: o.ObservedAt,
	}
	a.life.Attach(st, &run, eventWorkSource, o.ID)
	w := st.WorkItem(run.WorkItemID)
	w.RoutineID, w.RoutineName, w.Revision = r.ID, r.Name, r.Revision
	o.WorkItemID, o.Disposition = w.ID, "dispatched"
	st.Runs = append(st.Runs, run)
}

func filterMRQuery(event eventsource.Event) (string, bool) {
	mr, ok := eventactions.FindMR(event.Text)
	if ok && requestMentions(event.Text, "review", "take a look", "please check") {
		return mr.URL(), true
	}
	return "", false
}

func HasJobs(st *state.State, now time.Time) bool {
	for i := range st.Occurrences {
		if dueReview(st, &st.Occurrences[i], now) != nil {
			return true
		}
	}
	return false
}

// A blocked source must neither wake the resolver nor spend another Bot's slot.
func dueReview(st *state.State, o *routines.RoutineOccurrence, now time.Time) *routines.Routine {
	if o == nil || o.Disposition != "pending" || o.Event == nil || o.Event.Trigger.Kind != "query" ||
		!o.Event.Trigger.Supported() || instant(o.Event.ResolveAfter).After(now) {
		return nil
	}
	r := routine(st, o.RoutineID)
	if r == nil || r.Revision != o.Revision || !canListen(st, *r) || r.ListenerStatus == routines.EventNeedsSetupStatus ||
		r.EventTrigger.Kind != o.Event.Trigger.Kind ||
		r.EventTrigger.DeviceID != o.Event.Trigger.DeviceID || r.EventTrigger.Scope != o.Event.Trigger.Scope {
		return nil
	}
	return r
}

func (a *Scheduler) processEventJobs(now time.Time) {
	st := a.store.BusinessView()
	jobs := 0
	for i := 0; i < len(st.Occurrences) && jobs < 10; i++ {
		o := &st.Occurrences[i]
		if dueReview(&st, o, now) == nil {
			continue
		}
		if a.ctx.Err() != nil || a.life.Suspended() || a.store.SyncRecoveryPending() {
			return
		}
		jobs++
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		a.queueTaskWork(ctx, *o, now)
		cancel()
		// A lookup can outlive a pause, a migration, or a change of definition.
		st = a.store.BusinessView()
	}
}

func (a *Scheduler) queueTaskWork(ctx context.Context, incoming routines.RoutineOccurrence, now time.Time) {
	var revision eventactions.ReviewRevision
	var resolveErr error
	if mr, ok := eventactions.FindMR(incoming.Event.Subject); ok {
		revision, resolveErr = a.Actions.ReviewHead(ctx, mr)
	} else {
		resolveErr = errors.New("Unsupported merge request reference.")
	}
	if a.ctx.Err() != nil {
		return
	}
	err := a.store.Update("routine.event", "", "", func(st *state.State) error {
		o := Occurrence(st, incoming.ID)
		r := dueReview(st, o, now)
		if r == nil || a.life.Suspended() {
			return nil
		}
		e := o.Event
		if resolveErr != nil {
			e.ResolveAttempts++
			if e.ResolveAttempts < 3 {
				e.ResolveAfter = stamp(time.Now().Add(time.Duration(1<<e.ResolveAttempts) * time.Second))
				return nil
			}
		}
		if resolveErr == nil {
			e.HeadSHA, e.BaseSHA, e.BusinessKey = revision.HeadSHA, revision.BaseSHA, revision.Key()
			for _, old := range st.Occurrences {
				if old.ID != o.ID && old.RoutineID == r.ID && old.Event != nil && old.Event.BusinessKey == e.BusinessKey && old.Disposition == "dispatched" {
					o.Disposition, o.WorkItemID = "duplicate", old.WorkItemID
					return nil
				}
			}
		}
		o.Disposition = "dispatched"
		at := state.Now()
		run := state.Run{ID: state.ID(), RequestID: o.ID, ConversationID: r.ConversationID, BotID: r.BotID,
			Goal: r.Name + " · " + e.Subject, Instructions: r.Instructions, Workdir: r.Workdir,
			Status: "queued", Phase: "worker", Created: at, Updated: at}
		run.Engine = "codex"
		if bot := st.Bot(r.BotID); bot != nil && bot.Engine == "codex" {
			run.Model, run.ReasoningEffort, run.ServiceTier = st.BotModel(*bot), bot.ReasoningEffort, bot.ServiceTier
		}
		a.life.Attach(st, &run, eventWorkSource, o.ID)
		w := st.WorkItem(run.WorkItemID)
		w.RoutineID, w.RoutineName, w.Revision, w.FirstStartDeadline = r.ID, r.Name, o.Revision, ""
		o.WorkItemID = w.ID
		st.Runs = append(st.Runs, run)
		if resolveErr != nil {
			a.life.Finish(st, &st.Runs[len(st.Runs)-1], "failed", "resolve_event", "", resolveErr)
		}
		return nil
	})
	if err == nil {
		a.life.Wake()
	}
}

func SourceReference(e *routines.EventReceipt, language string) string {
	id := e.MessageID
	if id == "" {
		id = e.SourceID
	}
	return fmt.Sprintf(automaticCopy("Source message: %s", language), id)
}

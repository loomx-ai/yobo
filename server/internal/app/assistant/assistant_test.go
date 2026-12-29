package assistant

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	model "yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/engine"
	"yobo/server/internal/state"
)

//go:embed testdata/replay.json
var deadlineReplays []byte

type fixture struct {
	t   *testing.T
	dir string
	now time.Time
	*Service
}

func newFixture(t *testing.T, infer func(context.Context, engine.Input) (string, error)) *fixture {
	f := &fixture{t: t, dir: t.TempDir(), now: time.Date(2026, 11, 20, 8, 20, 0, 0, time.UTC)}
	f.open(infer)
	t.Cleanup(func() { f.store.Close() })
	return f
}

func (f *fixture) open(infer func(context.Context, engine.Input) (string, error)) {
	store, err := state.Open(f.dir, func() state.State {
		return state.State{
			Assistant:     model.State{Settings: model.Settings{BotID: "personal", Enabled: true, TimeZone: "Asia/Shanghai", QuietStart: "22:00", QuietEnd: "08:00"}},
			Bots:          []bots.Bot{{ID: "ordinary", Name: "Yobo", Engine: "deepseek"}, {ID: "personal", Name: "Yobo", Engine: "codex", Model: "explicit"}},
			Conversations: []chat.Conversation{{ID: "main", BotID: "personal", Workdir: f.dir}, {ID: "other", BotID: "ordinary"}, {ID: "dm", BotID: "personal", Source: "dingtalk:account"}},
		}
	}, func(*state.State) error { return nil })
	if err != nil {
		f.t.Fatal(err)
	}
	f.Service = New(store, infer)
	f.Service.now = func() time.Time { return f.now }
}

func (f *fixture) update(fn func(*state.State)) {
	f.t.Helper()
	if err := f.store.Update("test", "", "", func(st *state.State) error { fn(st); return nil }); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) snapshot() state.State { st, _ := f.store.Snapshot(); return st }

func (f *fixture) command(p model.Command) model.Result {
	f.t.Helper()
	res, err := f.Command(p)
	if err != nil {
		f.t.Fatal(err)
	}
	return res
}

func (f *fixture) user(id, conversation, text string, at time.Time) {
	f.update(func(st *state.State) {
		st.AssistantUserInput(st.Conversation(conversation), chat.SendMessageInput{Text: text})
		st.Messages = append(st.Messages, chat.Message{ID: id, ConversationID: conversation, Role: "user", Text: text, Created: at.Format(time.RFC3339Nano)})
	})
}

func (f *fixture) observe() {
	f.t.Helper()
	st := f.snapshot()
	if err := f.Service.observe(context.Background(), &st, f.now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) review() {
	f.t.Helper()
	if err := f.Service.review(f.now); err != nil {
		f.t.Fatal(err)
	}
}

func TestReintroducingRemindersDoesNotReadMessagesFromWhileDisabled(t *testing.T) {
	fixture := newFixture(t, nil)
	fixture.command(model.Command{Action: "introduce"})
	enabled := false
	fixture.command(model.Command{Action: "settings", Enabled: &enabled})
	fixture.now = fixture.now.Add(time.Hour)
	fixture.user("private", "main", "while disabled", fixture.now)
	fixture.update(func(st *state.State) { st.Assistant.Introduced = false })
	fixture.now = fixture.now.Add(time.Hour)
	enabled = true
	fixture.command(model.Command{Action: "settings", Enabled: &enabled})
	fixture.command(model.Command{Action: "introduce"})
	fixture.now = fixture.now.Add(time.Minute)
	fixture.user("current", "main", "after enabling", fixture.now)
	current := fixture.snapshot()
	batch, _ := newMessages(&current, fixture.now)
	if len(batch) != 1 || batch[0].ID != "current" {
		t.Fatalf("unexpected messages after re-enabling reminders: %+v", batch)
	}
}

func TestDelayedReminderCheckLimitsMessagesAtDispatch(t *testing.T) {
	var observed []entry
	fixture := newFixture(t, func(_ context.Context, input engine.Input) (string, error) {
		var prompt observation
		if err := json.Unmarshal([]byte(input.Prompt), &prompt); err != nil {
			t.Fatal(err)
		}
		observed = prompt.NewMessages
		return "[]", nil
	})
	fixture.command(model.Command{Action: "introduce"})
	fixture.user("old", "main", "expired", fixture.now)
	fixture.now = fixture.now.AddDate(0, 0, 10)
	fixture.user("edge", "main", "eligible", fixture.now.AddDate(0, 0, -7))
	fixture.observe()
	if len(observed) != 1 || observed[0].ID != "edge" {
		t.Fatalf("unexpected observation window: %+v", observed)
	}
}

func TestAssistantDeadlineReplays(t *testing.T) {
	var replay map[string]string
	if err := json.Unmarshal(deadlineReplays, &replay); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"deadline", "complete", "defer", "ambiguous", "forwarded"} {
		t.Run(scenario, func(t *testing.T) {
			evidence := replay["deadline"]
			var calls int
			f := newFixture(t, func(_ context.Context, in engine.Input) (string, error) {
				calls++
				var input observation
				if json.Unmarshal([]byte(in.Prompt), &input) != nil || len(input.NewMessages) != 1 || strings.Contains(in.Prompt, "PRIVATE_DECOY") || in.Engine != "codex" || in.Model != "explicit" || len(in.Tools) != 0 {
					t.Fatalf("Wrong scope, Agent or model: %+v", in)
				}
				p := candidate{Kind: "deadline", EvidenceID: "evidence", Excerpt: evidence, CheckAt: "2026-11-20T16:30:00+08:00", ExpiresAt: "2026-11-20T16:45:00+08:00"}
				switch {
				case scenario == "ambiguous":
					p.Kind, p.Excerpt = "suggestion", replay["ambiguous"]
				case calls == 2 && scenario == "complete":
					p = candidate{Kind: "done", EvidenceID: "follow", Excerpt: replay["complete"], ItemID: input.RelevantItems[0].ID}
				case calls == 2 && scenario == "defer":
					p = candidate{Kind: "reschedule", EvidenceID: "follow", Excerpt: replay["defer"], ItemID: input.RelevantItems[0].ID, CheckAt: "2026-11-27T16:30:00+08:00", ExpiresAt: "2026-11-27T16:45:00+08:00"}
				}
				b, _ := json.Marshal([]candidate{p})
				return string(b), nil
			})
			text := evidence
			if scenario == "ambiguous" {
				text = replay["ambiguous"]
			}
			if scenario == "forwarded" {
				text = replay["forwardedPrefix"] + evidence
			}
			f.user("evidence", "main", text, f.now.Add(-12*time.Minute))
			f.user("decoy1", "other", "PRIVATE_DECOY", f.now.Add(-12*time.Minute))
			f.user("decoy2", "dm", "PRIVATE_DECOY", f.now.Add(-12*time.Minute))
			f.observe()
			if calls != 0 {
				t.Fatal("Observation started before first-use disclosure")
			}
			f.command(model.Command{Action: "introduce"})
			f.observe()
			f.review()
			if scenario == "complete" || scenario == "defer" {
				f.user("follow", "main", replay[scenario], f.now.Add(time.Minute))
			}
			f.now = f.now.Add(10 * time.Minute)
			f.observe()
			f.review()
			f.review()
			st := f.snapshot()
			if scenario == "deadline" {
				if len(st.Assistant.Notices) != 1 {
					t.Fatalf("Expected one timely notice, got %+v", st.Assistant)
				}
				n := st.Assistant.Notices[0]
				m := st.Message(n.MessageID)
				if m == nil || !m.Unread || m.Reminder.EvidenceMessageID != "evidence" || n.Published != f.now {
					t.Fatalf("Missing original or proof: %+v", m)
				}
			} else if len(st.Assistant.Notices) != 0 {
				t.Fatal("Published a reminder that should stay quiet")
			}
			if scenario == "ambiguous" && (len(st.Assistant.Items) != 1 || st.Assistant.Items[0].Status != model.Suggestion) {
				t.Fatal("Ambiguous evidence did not stay in suggestions")
			}
			if scenario == "defer" && (!st.Assistant.Items[0].CheckAt.Equal(f.now.Add(7*24*time.Hour)) || st.Assistant.Items[0].EvidenceMessageID != "follow") {
				t.Fatal("Revision did not update the same item")
			}
			if scenario == "defer" {
				f.now = f.now.AddDate(0, 0, 7)
				f.review()
				st = f.snapshot()
				if len(st.Assistant.Notices) != 1 || !st.Assistant.Notices[0].Published.Equal(f.now) || st.Message(st.Assistant.Notices[0].MessageID).Reminder.EvidenceMessageID != "follow" {
					t.Fatal("The revised reminder did not publish once at the new time")
				}
			}
		})
	}
}

func TestAssistantModelChangeAndUnavailability(t *testing.T) {
	var inputs []engine.Input
	var f *fixture
	f = newFixture(t, func(_ context.Context, in engine.Input) (string, error) {
		inputs = append(inputs, in)
		if len(inputs) == 1 {
			f.update(func(st *state.State) { st.Bot("personal").Engine, st.Bot("personal").Model = "qoder", "" })
			return `[{"kind":"suggestion","evidenceId":"evidence","excerpt":"tomorrow"}]`, nil
		}
		return "", errors.New("provider unavailable")
	})
	f.user("evidence", "main", "tomorrow", f.now.Add(-20*time.Minute))
	f.command(model.Command{Action: "introduce"})
	f.observe()
	if len(f.snapshot().Assistant.Items) > 0 {
		t.Fatal("Old model output committed")
	}
	f.now = f.now.Add(time.Minute)
	f.observe()
	st := f.snapshot()
	if len(inputs) != 2 || inputs[1].Engine != "qoder" || inputs[1].Model != "" || st.Assistant.Cursor != "" || !strings.Contains(st.Assistant.ObservationStatus, "unavailable") {
		t.Fatalf("Default/provider/failure not preserved: %+v, %+v", inputs, st.Assistant)
	}
}

func TestAssistantPromiseSurvivesRestartAndHonorsBudget(t *testing.T) {
	f := newFixture(t, nil)
	f.command(model.Command{Action: "introduce"})
	f.user("evidence", "main", "Remind me at 17:00", f.now)
	f.update(func(st *state.State) { st.Assistant.Attempts = []time.Time{f.now, f.now, f.now, f.now} })
	enabled := true
	f.command(model.Command{Action: "settings", SystemNotifications: &enabled})
	p := model.Command{Action: "follow_up", RequestID: "promise-1", EvidenceMessageID: "evidence", CheckAt: f.now.Add(time.Minute).Format(time.RFC3339), ExpiresAt: f.now.Add(time.Hour).Format(time.RFC3339)}
	first := f.command(p)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(nil)
	if got := f.command(p); got.Item.ID != first.Item.ID {
		t.Fatal("Different item on request replay")
	}
	f.now = f.now.Add(time.Minute)
	f.review()
	claim := f.command(model.Command{Action: "claim_system"})
	if !claim.Claimed || f.command(model.Command{Action: "claim_system"}).Claimed {
		t.Fatal("System notification claim was missing or repeated")
	}
	f.command(model.Command{Action: "system_result", ReminderID: claim.ReminderID, Outcome: "requested"})
	f.command(model.Command{Action: "snooze", RequestID: "snooze-1", ReminderID: claim.ReminderID, CheckAt: f.now.Add(time.Minute).Format(time.RFC3339)})
	f.command(model.Command{Action: "done", ReminderID: claim.ReminderID})
	f.now = f.now.Add(time.Minute)
	f.review()
	st := f.snapshot()
	if len(st.Assistant.Notices) != 1 || st.Assistant.Notices[0].System != "requested" || st.Assistant.Items[0].Status != model.Done || !st.Message(claim.MessageID).Unread {
		t.Fatal("Snooze cancellation, receipt or unread state is wrong")
	}
	p.RequestID, p.CheckAt = "promise-2", f.now.Add(time.Minute).Format(time.RFC3339)
	f.command(p)
	f.user("other", "main", "Also remind me later", f.now)
	p.EvidenceMessageID, p.RequestID = "other", "promise-3"
	if _, err := f.Command(p); err == nil {
		t.Fatal("Accepted a promise without an available daily slot")
	}
	if len(f.snapshot().Assistant.Receipts) != 3 {
		t.Fatal("Rejected promise wrote a receipt")
	}
}

func TestAssistantQuietHoursAcrossSpringForward(t *testing.T) {
	s := model.Settings{TimeZone: "America/New_York", QuietStart: "22:00", QuietEnd: "02:30"}
	from := time.Date(2026, 3, 8, 6, 50, 0, 0, time.UTC)
	want := time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)
	if got := availableAt(s, from, from.Add(time.Hour)); !got.Equal(want) {
		t.Fatalf("Got %s, want first available at %s", got, want)
	}
	if got := availableAt(s, from, want); !got.IsZero() {
		t.Fatalf("Expired deadline could be booked at %s", got)
	}
}

func TestAssistantUnconfirmedPreferenceHasNoReminderEffect(t *testing.T) {
	const preference = "I usually need more time before review deadlines"
	f := newFixture(t, func(_ context.Context, in engine.Input) (string, error) {
		var input observation
		if err := json.Unmarshal([]byte(in.Prompt), &input); err != nil {
			t.Fatal(err)
		}
		if len(input.Preferences) != 0 {
			t.Fatal("Sent an unconfirmed preference to the reminder planner")
		}
		if input.NewMessages[0].ID != "preference" {
			return `[]`, nil
		}
		data, _ := json.Marshal([]candidate{{Kind: "preference", EvidenceID: "preference", Excerpt: preference}})
		return string(data), nil
	})
	f.command(model.Command{Action: "introduce"})
	f.user("preference", "main", preference, f.now.Add(-20*time.Minute))
	f.observe()
	view := f.View(0)
	if len(view.Preferences) != 1 || view.Preferences[0].Confirmed || len(view.Items) != 0 {
		t.Fatalf("Unexpected learned preference: %+v", view)
	}
	f.user("other-preference", "main", "Any updates?", f.now)
	f.now = f.now.Add(20 * time.Minute)
	f.observe()
	f.command(model.Command{Action: "save_preference", PreferenceID: view.Preferences[0].ID, Preference: "Give me one hour to review"})
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(nil)
	view = f.View(0)
	if len(view.Preferences) != 1 || !view.Preferences[0].Confirmed || view.Preferences[0].Text != "Give me one hour to review" {
		t.Fatalf("Confirmed preference failed to survive restart: %+v", view)
	}
}

func TestAssistantDirectPreferencesRequireMatchingContext(t *testing.T) {
	f := newFixture(t, nil)
	f.update(func(st *state.State) {
		const mute = "Stop reminding me about release results."
		const scoped = "Only tell me about these on the deadline day."
		main := st.Conversation("main")
		other := st.Conversation("other")
		if reply := st.AssistantUserInput(other, chat.SendMessageInput{Text: mute}); reply != "" {
			t.Fatal("an ordinary bot accepted an assistant preference")
		}
		if reply := st.AssistantUserInput(main, chat.SendMessageInput{Text: "Forwarded: " + mute}); reply != "" {
			t.Fatal("forwarded text changed a reminder preference")
		}
		if reply := st.AssistantUserInput(main, chat.SendMessageInput{Text: scoped}); reply != "" {
			t.Fatal("an unscoped request changed a scoped reminder preference")
		}
		if reply := st.AssistantUserInput(main, chat.SendMessageInput{Text: mute}); reply != "Reminder preference saved." || !st.Assistant.ReleaseRemindersMuted() {
			t.Fatal("the direct request did not save the global preference")
		}
		st.AssistantUserInput(main, chat.SendMessageInput{Text: mute})
		if len(st.Assistant.Preferences) != 1 {
			t.Fatal("repeating the same request duplicated the preference")
		}
		now := time.Now().UTC()
		st.Messages = append(st.Messages,
			chat.Message{ID: "basis", ConversationID: main.ID, Role: "user", Source: "live_input", Text: "Check the deadline", Created: now.Format(time.RFC3339Nano)},
			chat.Message{ID: "reminder", ConversationID: main.ID, Role: "assistant", Reminder: &chat.Reminder{ID: "notice"}})
		st.Assistant.Items = append(st.Assistant.Items, model.FollowUp{Item: model.Item{ID: "item", Status: model.Notified, ExpiresAt: now.Add(time.Hour)}, Version: 1, EvidenceMessageID: "basis"})
		st.Assistant.Notices = append(st.Assistant.Notices, model.Notice{ID: "notice", ItemID: "item", Version: 1})
		if reply := st.AssistantUserInput(main, chat.SendMessageInput{Text: scoped, Quote: &chat.MessageQuote{MessageID: "reminder"}}); reply != "Reminder preference saved." || len(st.Assistant.Preferences) != 2 || st.Assistant.Preferences[1].EvidenceMessageID != "basis" {
			t.Fatal("the quoted request did not save a preference scoped to the original evidence")
		}
		st.Assistant.Items[0].Version++
		if reply := st.AssistantUserInput(main, chat.SendMessageInput{Text: scoped, Quote: &chat.MessageQuote{MessageID: "reminder"}}); reply != "" {
			t.Fatal("a stale reminder accepted a preference change")
		}
	})
}

func TestAssistantSyncNeedsLocallyVerifiedEvidence(t *testing.T) {
	f := newFixture(t, nil)
	f.command(model.Command{Action: "introduce"})
	meta := model.SyncedItem{ID: "follow-up", Version: 2, Status: model.Snoozed,
		CheckAt: f.now.Add(time.Minute).Format(time.RFC3339Nano), ExpiresAt: f.now.Add(time.Hour).Format(time.RFC3339Nano)}
	message := chat.Message{ID: "source", ConversationID: "other", Role: "user", Text: "Private goal before 17:00", Created: f.now.Format(time.RFC3339Nano)}
	meta.EvidenceKey = syncEvidenceKey(&message)
	f.update(func(st *state.State) {
		applySyncedItem(st, meta, f.now)
		st.Messages = append(st.Messages, message)
		applySyncedItem(st, meta, f.now)
		if len(st.Assistant.Items) != 0 {
			t.Fatal("Restored a follow-up outside the assistant's main conversation")
		}
		st.Messages[len(st.Messages)-1].ConversationID = "main"
		applySyncedItem(st, meta, f.now)
		applySyncedItem(st, meta, f.now)
		if len(st.Assistant.Items) != 1 || st.Assistant.Items[0].Status != model.Snoozed {
			t.Fatal("Did not restore the follow-up exactly once")
		}
	})
	f.now = f.now.Add(time.Minute)
	f.review()
	f.review()
	if len(f.snapshot().Assistant.Notices) != 1 {
		t.Fatal("Restored follow-up did not publish exactly once")
	}
	f.command(model.Command{Action: "clear"})
	f.update(func(st *state.State) { applySyncedItem(st, meta, f.now) })
	st := f.snapshot()
	if len(st.Assistant.Items) != 0 || len(st.Assistant.Notices) != 1 {
		t.Fatal("Sync resurrected a cleared reminder or deleted its published history")
	}
}

package state

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"yobo/server/internal/assistant"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/connectors"
	"yobo/server/internal/routines"
	"yobo/server/internal/work"
)

func TestSyncBackfillsWorkResultForPublishedMessage(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := work.Delivery{ID: "delivery", State: "posted", MessageID: "result", Destination: "chat", RunID: "run",
		RoutineName: "PR🚦", WorkStatus: "interrupted", WorkError: "context canceled", Held: true}
	m := chat.Message{ID: d.MessageID, ConversationID: d.Destination, RunID: d.RunID, Role: "assistant", Text: d.MessageText(), Created: Now()}
	if err := store.Update("test.result", "chat", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}}
		st.Messages = []chat.Message{m}
		st.Deliveries = []work.Delivery{d}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sync_objects SET value=json_remove(value,'$.workResult') WHERE kind='message' AND id=?`, m.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReadSync(func(r SyncReader) error {
		rows, err := r.Objects("chat", "message", "", 10)
		if err != nil || len(rows) != 1 {
			return fmt.Errorf("read projected message: %v, %v", rows, err)
		}
		var value struct {
			Text       string
			WorkResult struct {
				WorkStatus string
				BodyEnd    int
				Held       bool
				HasError   bool
			}
		}
		if err := json.Unmarshal(rows[0].Value, &value); err != nil {
			return err
		}
		result := value.WorkResult
		if value.Text != m.Text || result.WorkStatus != "interrupted" || result.BodyEnd != 21 || !result.Held || !result.HasError {
			return fmt.Errorf("message was not backfilled with UTF-16 result offsets: %+v", value)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncBackfillsChatPresentation(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update("test.chat-presentation", "chat", "", func(st *State) error {
		st.Sync.PeerEnabled = true
		st.Assistant.Settings = assistant.Settings{BotID: "bot"}
		st.Bots = []bots.Bot{{ID: "other", Name: "Yobo", Role: "housekeeper"}, {ID: "bot", Name: "PR Bot"}}
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}, {ID: "other-chat", BotID: "other"}}
		st.EnvironmentHold = "Private host checks"
		st.Messages = []chat.Message{
			{ID: "apps", ConversationID: "chat", Role: "user", Text: "Check my PRs", Created: Now(),
				AppRefs: []connectors.AppRef{{AppID: "github", ConnectionID: "private-account", Label: "Private label"}}},
			{ID: "notice", ConversationID: "chat", Role: "assistant", Source: "routine_notice", Created: Now(),
				Text: "Check PRs · overlap", RoutineNotice: &chat.RoutineNotice{Name: "Check PRs", Reason: "overlap"}},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`UPDATE sync_objects SET value=json_remove(value,'$.routineNoticeName','$.selectedApps','$.executionPaused','$.summaryPresentation','$.isAssistant')`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.ReadSync(func(r SyncReader) error {
		for _, test := range []struct{ scope, kind, id, key, json string }{
			{"chat", "conversation", "chat", "executionPaused", `true`},
			{"chat", "message", "notice", "routineNoticeName", `"Check PRs"`},
			{"chat", "message", "apps", "selectedApps", `["github"]`},
			{"", "bot", "bot", "summaryPresentation", `{"routineNoticeName":"Check PRs"}`},
			{"", "bot", "bot", "isAssistant", `true`},
			{"", "bot", "other", "isAssistant", `false`},
		} {
			rows, err := r.Objects(test.scope, test.kind, "", 10)
			if err != nil {
				return err
			}
			index := slices.IndexFunc(rows, func(row SyncObject) bool { return row.ID == test.id })
			if index < 0 {
				return fmt.Errorf("missing %s row %s", test.kind, test.id)
			}
			var value map[string]json.RawMessage
			if err := json.Unmarshal(rows[index].Value, &value); err != nil {
				return err
			}
			if string(value[test.key]) != test.json || value["appRefs"] != nil || value["environmentHold"] != nil {
				return fmt.Errorf("unexpected %s projection: %s", test.id, rows[index].Value)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncLegacyWorkResultKeepsTheReportAndErrorBoundaries(t *testing.T) {
	item := work.WorkItem{RoutineName: "PR🚦"}
	const nativeError = "context canceled\nNative execution state is unknown: Codex interrupt confirmation timed out"
	for _, tc := range []struct {
		status, text        string
		hasResult, hasError bool
	}{
		{"completed", "## Daily report\n\nPRs completed successfully.", true, false},
		{"interrupted", "\n" + nativeError, false, true},
	} {
		m := chat.Message{ConversationID: "chat", Role: "assistant", RunID: "run", Text: item.RoutineName + " · " + tc.status + "\n\n" + tc.text}
		d := work.Delivery{State: "posted", RunID: m.RunID, Destination: m.ConversationID, Text: m.Text}
		result := syncWorkResult(m, d, item, Run{ID: m.RunID, Status: tc.status, Error: nativeError})
		if result["workStatus"] != tc.status || result["hasResult"] != tc.hasResult || result["hasError"] != tc.hasError {
			t.Fatalf("unexpected legacy result for %s: %+v", tc.status, result)
		}
		if tc.hasError && result["bodyEnd"] != syncStringUnits(strings.TrimSuffix(m.Text, nativeError)) {
			t.Fatalf("the technical detail boundary does not match the stored text: %+v", result)
		}
		m.Text += "\nA different message."
		if result := syncWorkResult(m, d, item, Run{ID: m.RunID, Status: tc.status}); result != nil {
			t.Fatalf("unlinked chat text received result metadata: %+v", result)
		}
	}
}

func TestSyncTimelinePreservesLocalOrderAndStablePositions(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	first := chat.Message{ID: "z-first", ConversationID: "chat", Created: "2025-02-01T10:00:01Z"}
	second := chat.Message{ID: "b-second", ConversationID: "chat", Created: first.Created}
	third := chat.Message{ID: "a-third", ConversationID: "chat", Created: "2025-02-01T10:00:00Z"}
	if err := store.Update("test.legacy", "chat", "", func(st *State) error {
		st.Bots = []bots.Bot{{ID: "bot"}}
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}}
		st.Messages = []chat.Message{first, second, third}
		st.Sync.Enabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	read := func() []SyncObject {
		t.Helper()
		var history []SyncObject
		if err := store.ReadSync(func(r SyncReader) error {
			var err error
			history, err = r.Objects("chat", "message", "", 10)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		slices.Reverse(history)
		return history
	}
	assertOrder := func(rows []SyncObject, want []string) {
		t.Helper()
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		if !slices.Equal(ids, want) {
			t.Fatalf("timeline order = %v, want %v", ids, want)
		}
	}
	before := read()
	assertOrder(before, []string{first.ID, second.ID, third.ID})
	inserted := chat.Message{ID: "reply", ConversationID: "chat", Created: first.Created}
	if err := store.Update("test.reply", "chat", "", func(st *State) error {
		st.Messages = slices.Insert(st.Messages, 1, inserted)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	after := read()
	assertOrder(after, []string{first.ID, inserted.ID, second.ID, third.ID})
	for i, index := range []int{0, 2, 3} {
		if after[index].Position != before[i].Position || after[index].Revision != before[i].Revision {
			t.Fatalf("inserting a reply changed the stable position or revision of %s", before[i].ID)
		}
	}
}

func TestReferenceTimelinePagesWithinNanosecondBounds(t *testing.T) {
	store, err := openTestStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lower := "2025-02-01T10:00:01.000000002Z"
	upper := "2025-02-01T10:00:01.000000006Z"
	if err := store.Update("test.reference", "chat", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Bots = []bots.Bot{{ID: "bot"}}
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}}
		st.Messages = []chat.Message{
			{ID: "upper", ConversationID: "chat", Created: upper},
			{ID: "inside-first", ConversationID: "chat", Created: "2025-02-01T10:00:01.000000005Z"},
			{ID: "outside", ConversationID: "chat", Created: "2025-02-01T10:00:01.000000001Z"},
			{ID: "inside-last", ConversationID: "chat", Created: lower},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(r SyncReader) error {
		before := ""
		for _, want := range []string{"inside-last", "inside-first", ""} {
			rows, err := r.ReferenceMessages(SyncReference{Conversation: "chat", From: lower, Before: upper}, before, 1)
			if err != nil {
				return err
			}
			if want == "" && len(rows) == 0 {
				continue
			}
			if len(rows) != 1 || rows[0].ID != want {
				t.Fatalf("reference after %q = %+v, want %q", before, rows, want)
			}
			before = rows[0].Position
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncSearchRanksAcrossConversations(t *testing.T) {
	store, err := openTestStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("test.search", "", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Bots = []bots.Bot{{ID: "bot"}, {ID: "other"}, {ID: "private"}}
		st.Conversations = []chat.Conversation{{ID: "older", BotID: "bot"}, {ID: "newer", BotID: "other"}, {ID: "private", BotID: "private"}}
		for i := range 41 {
			st.Messages = append(st.Messages, chat.Message{ID: fmt.Sprintf("older-%02d", i), ConversationID: "older", Text: "match", Created: "2025-02-01T10:00:01.000000001Z"})
		}
		st.Messages = append(st.Messages,
			chat.Message{ID: "newest", ConversationID: "newer", Text: "match", Created: "2025-02-01T09:00:01.000000002-01:00"},
			chat.Message{ID: "private", ConversationID: "private", Text: "match", Created: "2025-02-01T10:00:02Z"},
		)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(reader SyncReader) error {
		rows, err := reader.Search([]string{"bot", "other"}, "match")
		if err != nil {
			return err
		}
		if len(rows) != 40 || rows[0].ID != "newest" || rows[1].ID != "older-40" {
			t.Fatalf("unexpected search order, first two = %+v, total = %d", rows[:min(2, len(rows))], len(rows))
		}
		timeline, err := reader.Objects("newer", "message", "", 1)
		if err != nil {
			return err
		}
		if len(timeline) != 1 || timeline[0].Position != rows[0].Position {
			t.Fatal("search lost the message's position in its conversation")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncProjectionUpgradesExistingSearchAndReferenceScopes(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Update("test.prior_projection", "chat", "", func(st *State) error {
		st.Sync.Enabled = true
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}}
		st.Messages = []chat.Message{{ID: "historical", ConversationID: "chat", Created: "2025-02-15T00:00:00Z", Text: "existing history"}}
		st.Sync.References = map[string]SyncReference{
			"legacy-bounded": {Before: "2025-03-01T00:00:00Z"},
			"legacy-live":    {},
			"bounded-live":   {Before: "2025-03-01T00:00:00Z", IncludeNew: true},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`ALTER TABLE sync_objects DROP COLUMN created_time;
		ALTER TABLE sync_objects DROP COLUMN first_revision;`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	st, sequence := store.Snapshot()
	if _, ok := st.Sync.References["legacy-bounded"]; ok || len(st.Sync.References) != 2 {
		t.Fatalf("unexpected migrated grants: %+v", st.Sync.References)
	}
	if err := store.Update("test.after_projection_upgrade", "chat", "", func(st *State) error {
		st.Messages = append(st.Messages, chat.Message{ID: "new", ConversationID: "chat", Created: "2025-02-16T00:00:00Z", Text: "new history"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ReadSync(func(reader SyncReader) error {
		search, err := reader.Search([]string{"bot"}, "history")
		if err != nil {
			return err
		}
		if len(search) != 2 || search[0].ID != "new" || search[1].ID != "historical" {
			t.Fatalf("search after migration = %+v", search)
		}
		rows, err := reader.ReferenceMessages(SyncReference{Conversation: "chat", From: "2025-02-01T00:00:00Z", ThroughSequence: sequence}, "", 10)
		if err != nil {
			return err
		}
		if len(rows) != 1 || rows[0].ID != "historical" {
			t.Fatalf("fixed reference after migration = %+v", rows)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncProjectionRefreshesExistingRoutineScheduleOnStartup(t *testing.T) {
	dir := t.TempDir()
	store, err := openTestStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	routine := routines.Routine{
		ID: "routine", BotID: "bot", ConversationID: "chat", Enabled: true, StateVersion: 3,
		Schedule: routines.RoutineSchedule{Kind: "calendar", TimeZone: "Asia/Shanghai", Weekdays: []int{5}, Time: "09:30"},
		NextAt:   "2026-12-04T01:30:00Z",
	}
	if err := store.Update("test.routines", "chat", "", func(st *State) error {
		st.Sync.PeerEnabled = true
		st.Conversations = []chat.Conversation{{ID: "chat", BotID: "bot"}}
		st.Routines = []routines.Routine{routine}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, cursor := store.Snapshot()
	// Reproduce the summary persisted by a host version before schedule fields were shared.
	if _, err := store.db.Exec(`UPDATE sync_objects SET value=CAST(json_remove(value,'$.schedule') AS BLOB) WHERE kind='routine'`); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	assertSchedule := func(row SyncObject) {
		t.Helper()
		var got routines.Routine
		if err := json.Unmarshal(row.Value, &got); err != nil {
			t.Fatal(err)
		}
		if got.Schedule.Time != routine.Schedule.Time || got.Schedule.TimeZone != routine.Schedule.TimeZone ||
			!slices.Equal(got.Schedule.Weekdays, routine.Schedule.Weekdays) || got.NextAt != routine.NextAt || !got.Enabled || got.StateVersion != routine.StateVersion {
			t.Fatalf("unexpected routine summary: %s", row.Value)
		}
	}
	for _, wantChanges := range []int{1, 0} {
		store, err := openTestStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ReadSync(func(reader SyncReader) error {
			rows, err := reader.Objects("chat", "routine", "", 10)
			if err != nil {
				return err
			}
			if len(rows) != 1 {
				t.Fatalf("routine summaries = %d, want 1", len(rows))
			}
			assertSchedule(rows[0])
			changes, err := readOrdinaryChanges(reader, "chat", cursor)
			if err != nil {
				return err
			}
			if len(changes) != wantChanges {
				t.Fatalf("startup changes = %d, want %d", len(changes), wantChanges)
			}
			for _, change := range changes {
				assertSchedule(change)
			}
			cursor = reader.Sequence
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

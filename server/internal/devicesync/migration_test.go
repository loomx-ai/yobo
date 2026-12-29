package devicesync

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"yobo/server/internal/app/execution"
	"yobo/server/internal/app/migration"
	"yobo/server/internal/bots"
	"yobo/server/internal/chat"
	"yobo/server/internal/routines"
	"yobo/server/internal/state"
	"yobo/server/internal/work"
	"yobo/server/internal/workspace"
)

func TestConversationMigrationRoundTripAndLostPublishReceipt(t *testing.T) {
	a, b := newFixture(t), newFixture(t)
	var interruption atomic.Value
	interruption.Store("")
	var lost, legacyGroups atomic.Bool
	handles := []http.Handler{a.remote, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := strings.TrimPrefix(r.URL.Path, "/sync/v1/migration-transfer/")
		if action == "preflight" && legacyGroups.Load() {
			out := httptest.NewRecorder()
			b.remote.ServeHTTP(out, r)
			reply := parseResponse[migrationReply](t, out)
			reply.BotGroup = false
			writeJSON(w, out.Code, reply)
			return
		}
		failure := interruption.Load().(string)
		if action != failure && !(failure == "prepared reply" && action == "prepare") || failure == "" {
			b.remote.ServeHTTP(w, r)
			return
		}
		switch failure {
		case "chunk":
			recorder := httptest.NewRecorder()
			b.remote.ServeHTTP(recorder, r)
			if recorder.Code != 200 {
				t.Errorf("chunk was rejected: %s", recorder.Body.String())
			}
			http.Error(w, "chunk reply lost", http.StatusBadGateway)
		case "prepare":
			http.Error(w, "disconnected", http.StatusBadGateway)
		case "prepared reply":
			recorder := httptest.NewRecorder()
			b.remote.ServeHTTP(recorder, r)
			if recorder.Code != 200 {
				t.Errorf("preparation was rejected: %s", recorder.Body.String())
			}
			http.Error(w, "prepared reply lost", http.StatusBadGateway)
		case "publish":
			recorder := httptest.NewRecorder()
			b.remote.ServeHTTP(recorder, r)
			lost.Store(recorder.Code == 200)
			http.Error(w, "reply lost", http.StatusBadGateway)
		}
	})}
	var routes []string
	for i, f := range []fixture{a, b} {
		server := httptest.NewTLSServer(handles[i])
		t.Cleanup(server.Close)
		f.host.SetLANURL(server.URL)
		routes = append(routes, server.URL)
		wantStatus(t, groupLocal(t, f, "POST", "", map[string]bool{"enabled": true}), 200)
	}
	pair := parseResponse[struct{ Code string }](t, groupLocal(t, a, "POST", "/pairing", nil))
	if err := b.host.requestGroupPair(t.Context(), routes[0], pair.Code); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, groupLocal(t, a, "POST", "/decision", map[string]any{
		"id": a.host.group.window.pending, "approve": true,
	}), 200)
	b.host.pollGroupPair(t.Context())
	a.host.syncGroupPeers(t.Context())
	b.host.syncGroupPeers(t.Context())

	at := time.Now().Add(time.Second).UTC().Truncate(time.Second)
	previous := at.Add(-time.Hour).Format(time.RFC3339)
	workdir := filepath.Join(a.dir, "workspace")
	if err := os.Mkdir(workdir, 0700); err != nil {
		t.Fatal(err)
	}
	workspaceAlias := filepath.Join(a.dir, "workspace-alias")
	if err := os.Symlink(workdir, workspaceAlias); err != nil {
		t.Fatal(err)
	}
	f, path, err := workspace.WriteAttachment(filepath.Join(a.dir, "files"), state.ID(), "test.txt", strings.NewReader("migration contents"))
	if err != nil {
		t.Fatal(err)
	}
	f.ConversationID = "talk"
	group := bots.BotGroup{ID: state.ID(), Name: "Weekly routines"}
	start := func(source fixture, id, bot, target string, preflight bool) *httptest.ResponseRecorder {
		return call(source.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+id,
			jsonRequest(t, migrationRequest{Bot: bot, Target: target, Preflight: preflight})))
	}
	updateMigrationTest(t, a, func(st *state.State) {
		st.BotGroups = []bots.BotGroup{group}
		st.Bot("bot").GroupID = group.ID
		st.Bot("private").GroupID = group.ID
		st.MainConversation("bot").Workdir = workspaceAlias
		st.Files = append(st.Files, state.StoredFile{File: f, LocalPath: path})
		st.Sync.Handoffs = map[string]state.SyncHandoff{"legacy": {
			ID: "legacy", BotID: "bot", SourceEnvironment: a.environment, SourceConversation: "old", Context: "Earlier imported history", Files: []string{f.ID},
		}}
		st.Messages = append(st.Messages, chat.Message{ID: "quote", ConversationID: "talk", Role: "user", Text: "quote test",
			Quote: &chat.MessageQuote{MessageID: "first", Text: "hello"}, Files: []string{f.ID}, Created: state.Now()})
		st.Routines = append(st.Routines,
			routines.Routine{ID: "routine", BotID: "bot", ConversationID: "talk", Enabled: true, Name: "Runs once", Workdir: workspaceAlias,
				Instructions: "verify migrated input", InputRefs: []string{f.ID}, IncludeLastResult: true,
				Schedule: routines.RoutineSchedule{Kind: "once", TimeZone: "Asia/Shanghai", OnceAt: at.Format(time.RFC3339)},
				NextAt:   at.Format(time.RFC3339), ConsumedThrough: previous, ScheduleRevision: 3, Revision: 2},
			routines.Routine{ID: "paused", BotID: "bot", ConversationID: "talk", Name: "Paused", Workdir: a.dir},
			routines.Routine{ID: "held", BotID: "bot", ConversationID: "talk", Enabled: true, Name: "Needs local directory", Workdir: a.dir,
				Schedule: routines.RoutineSchedule{Kind: "once", TimeZone: "Asia/Shanghai", OnceAt: at.Format(time.RFC3339)}, NextAt: at.Format(time.RFC3339)})
		st.WorkItems = append(st.WorkItems, work.WorkItem{ID: "old-work", BotID: "bot", ConversationID: "talk", RoutineID: "routine", Status: "completed", Result: "last result"})
		st.Occurrences = append(st.Occurrences, routines.RoutineOccurrence{ID: "old-occurrence", RoutineID: "routine", ScheduleRevision: 3,
			ScheduledFor: previous, Source: "schedule", WorkItemID: "old-work", OccurrenceKey: routines.ScheduleOccurrenceKey("routine", 3, previous)})
	})
	id := state.ID()
	legacyGroups.Store(true)
	unsupported := start(a, id, "bot", b.environment, false)
	wantStatus(t, unsupported, 409)
	if !strings.Contains(unsupported.Body.String(), "migration_needs_update") {
		t.Fatalf("a destination without group support returned %s", unsupported.Body.String())
	}
	legacyGroups.Store(false)
	wantStatus(t, start(a, id, "bot", b.environment, true), 200)
	updateMigrationTest(t, a, func(st *state.State) {
		st.Runs = append(st.Runs, state.Run{ID: "external-run", BotID: "private", ConversationID: "secret", TargetBotID: "bot", Status: "cancelling"})
	})
	rejected := start(a, id, "bot", b.environment, false)
	wantStatus(t, rejected, 409)
	if !strings.Contains(rejected.Body.String(), "migration_busy") {
		t.Fatal(rejected.Body.String())
	}
	updateMigrationTest(t, a, func(st *state.State) { st.Run("external-run").Status = "completed" })
	accepted := start(a, id, "bot", b.environment, false)
	wantStatus(t, accepted, 200)
	result := parseResponse[migrationResult](t, accepted)
	if result.Phase != "transferring" || result.Routines != 3 {
		t.Fatalf("%+v", result)
	}
	if err := a.store.Update("test.write", "talk", "", func(st *state.State) error {
		st.MainConversation("bot").Workdir = "changed"
		return nil
	}); err != state.ErrMigrationLocked {
		t.Fatalf("freeze allowed a local write: %v", err)
	}
	a.host.exec.(*execution.Service).TickRoutines(at.Add(time.Second))
	interruption.Store("chunk")
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "transferring")
	assertMigrationPhase(t, b, id, "receiving")
	interruption.Store("prepare")
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "transferring")
	assertMigrationPhase(t, b, id, "receiving")
	interruption.Store("prepared reply")
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "transferring")
	assertMigrationPhase(t, b, id, "prepared")
	interruption.Store("publish")
	a.host.MigrationCoordinator().Advance(t.Context())
	if !lost.Load() {
		t.Fatal("target publication did not commit before response loss")
	}
	assertMigrationPhase(t, a, id, "decided")
	assertMigrationPhase(t, b, id, "published")
	old, _ := a.store.ReadOnly()
	active, _ := b.store.ReadOnly()
	if !old.MigrationLocked("bot") || active.MigrationLocked(result.Target.Bot) || active.Bot("bot") == nil {
		t.Fatal("the Bot did not retain exactly one write owner")
	}
	if len(active.BotGroups) != 1 || active.BotGroups[0] != group || active.Bot(result.Target.Bot).GroupID != group.ID ||
		len(old.BotGroups) != 1 || old.Bot("private").GroupID != group.ID {
		t.Fatal("the destination lost the group or the source lost its other group member")
	}
	wantStatus(t, start(a, id, "bot", b.environment, false), 200)
	interruption.Store("")
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, id, "published")

	cid := result.Target.Conversation
	if active.Conversation(cid).NeedsWorkdir {
		t.Fatal("an alias of the default workspace must use the target default")
	}
	copy := active.Message(migration.MappedID(id, "message", "quote"))
	if copy == nil || !copy.Historical || copy.Quote.MessageID != migration.MappedID(id, "message", "first") || len(copy.Files) != 1 {
		t.Fatalf("migrated message: %+v", copy)
	}
	alias := active.Sync.MigrationAliases[cid][a.environment+"/talk/quote"]
	if alias != copy.ID {
		t.Fatalf("missing address alias: %s", alias)
	}
	legacy := active.Sync.Handoffs[migration.MappedID(id, "handoff", "legacy")]
	if legacy.Context != "Earlier imported history" || legacy.Started == nil || len(legacy.Files) != 1 || legacy.Reference != nil {
		t.Fatalf("legacy history was not retained as a read-only record: %+v", legacy)
	}
	wantStatus(t, call(b.local, httptest.NewRequest("GET", "/v1/device-sync/client/conversations/"+cid+"/handoffs/"+legacy.ID, nil)), 200)
	fileIndex := slices.IndexFunc(active.Files, func(file state.StoredFile) bool { return file.ID == copy.Files[0] })
	if fileIndex < 0 {
		t.Fatal("the destination has no file for the migrated message")
	}
	bytes, err := os.ReadFile(active.Files[fileIndex].LocalPath)
	if err != nil || string(bytes) != "migration contents" {
		t.Fatalf("migrated file: %q %v", bytes, err)
	}
	routineID := migration.MappedID(id, "routine", "routine")
	if active.Routines[0].ID != routineID || active.Routines[0].ConsumedThrough != previous ||
		active.Routines[0].Schedule.TimeZone != "Asia/Shanghai" || active.Routines[1].Enabled ||
		active.Routines[2].MigrationDependency == "" || active.Occurrences[0].WorkItemID == "" {
		t.Fatalf("migration lost schedule state or the work result: %+v", active.Routines)
	}
	for range 2 {
		b.host.exec.(*execution.Service).TickRoutines(at.Add(time.Second))
	}
	active, _ = b.store.ReadOnly()
	count := 0
	for _, o := range active.Occurrences {
		if o.RoutineID == routineID && o.ScheduledFor == at.Format(time.RFC3339) && o.Disposition == "dispatched" {
			count++
		}
	}
	if count != 1 || active.Routines[2].ConsumedThrough != "" || active.Routines[2].NextAt == "" {
		t.Fatalf("scheduled occurrence count = %d; held routine %+v", count, active.Routines[2])
	}
	held := active.Routines[2]
	if err := b.host.exec.(*execution.Service).ConfigureMigratedRoutineDirectory(held.ID,
		routines.MigratedRoutineDirectoryInput{Workdir: b.dir, ExpectedVersion: held.StateVersion}); err != nil {
		t.Fatal(err)
	}
	active, _ = b.store.ReadOnly()
	if r := active.Routines[2]; r.MigrationDependency != "" || r.NextAt != held.NextAt || r.ConsumedThrough != held.ConsumedThrough || r.ScheduleRevision != held.ScheduleRevision {
		t.Fatalf("configuring a directory changed the schedule: %+v", r)
	}
	updateMigrationTest(t, b, func(st *state.State) {
		for i := range st.Runs {
			if !st.Runs[i].Historical && st.Runs[i].BotID == result.Target.Bot {
				st.Runs[i].Status = "completed"
			}
		}
		for i := range st.WorkItems {
			if !st.WorkItems[i].Historical && st.WorkItems[i].BotID == result.Target.Bot {
				st.WorkItems[i].Status = "completed"
			}
		}
	})
	back := state.ID()
	reply := start(b, back, result.Target.Bot, a.environment, false)
	wantStatus(t, reply, 200)
	returned := parseResponse[migrationResult](t, reply)
	b.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, back, "published")
	assertMigrationPhase(t, a, back, "published")
	old, _ = a.store.ReadOnly()
	active, _ = b.store.ReadOnly()
	owner := old.MigrationOwner(returned.Target.Bot, returned.Target.Conversation)
	if owner.Identity != a.environment+"/talk" || owner.Version != 2 || owner.Phase != "active" ||
		!old.MigrationLocked("bot") || !active.MigrationLocked(result.Target.Bot) ||
		old.Sync.MigrationAliases[returned.Target.Conversation][a.environment+"/talk/quote"] == "" {
		t.Fatalf("returned owner %+v", owner)
	}
	if len(old.BotGroups) != 1 || old.Bot(returned.Target.Bot).GroupID != group.ID {
		t.Fatal("the returning Bot did not reuse its original group")
	}

	cancelled := state.ID()
	interruption.Store("prepare")
	wantStatus(t, start(a, cancelled, returned.Target.Bot, b.environment, false), 200)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, cancelled, "receiving")
	wantStatus(t, call(a.local, httptest.NewRequest("POST", "/v1/device-sync/migration-requests/"+cancelled,
		jsonRequest(t, migrationRequest{Cancel: true}))), 200)
	assertMigrationPhase(t, a, cancelled, "cancelled")
	interruption.Store("")
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, b, cancelled, "aborted")
	updateMigrationTest(t, a, func(st *state.State) { st.Bot(returned.Target.Bot).Name = "Writable after cancellation" })

	v := state.StoredFile{File: workspace.File{ID: state.ID(), ConversationID: returned.Target.Conversation, Name: "deleted.txt",
		Kind: "attachment", Size: 1}, LocalPath: filepath.Join(a.dir, "gone")}
	updateMigrationTest(t, a, func(st *state.State) {
		st.Files = append(st.Files, v)
		st.Messages = append(st.Messages, chat.Message{ID: state.ID(), ConversationID: returned.Target.Conversation,
			Role: "user", Text: "Missing attachment", Files: []string{v.ID}})
	})
	missing := state.ID()
	wantStatus(t, start(a, missing, returned.Target.Bot, b.environment, false), 200)
	a.host.MigrationCoordinator().Advance(t.Context())
	assertMigrationPhase(t, a, missing, "cancelled")
	old, _ = a.store.ReadOnly()
	if old.MigrationLocked(returned.Target.Bot) || !strings.Contains(old.Sync.Migrations[missing].Error, "deleted.txt") {
		t.Fatalf("missing attachment did not safely cancel with its name: %+v", old.Sync.Migrations[missing])
	}
}

func updateMigrationTest(t *testing.T, f fixture, change func(*state.State)) {
	t.Helper()
	if err := f.store.Update("test.migration", "", "", func(st *state.State) error {
		change(st)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertMigrationPhase(t *testing.T, f fixture, id, phase string) {
	t.Helper()
	st, _ := f.store.ReadOnly()
	if m := st.Sync.Migrations[id]; m.Phase != phase {
		t.Fatalf("migration %s: phase %q, want %q, error %s", id, m.Phase, phase, m.Error)
	}
}

package execution

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func testSQLite(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "yobo.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestStoreUpdatesLegacyBotReplyDefault(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy := testChinese["legacy default bot instructions"]
	custom := testChinese["custom bot instructions"]
	st, _ := s.Snapshot()
	if st.Bots[0].Instructions != "Understand the request, arrange work when needed, and reply with actual results." {
		t.Fatalf("fresh Bot instructions = %q", st.Bots[0].Instructions)
	}
	if err := s.Update("bot.changed", "", "", func(st *State) error {
		st.Bots[0].Instructions = legacy
		st.Bots = append(st.Bots, Bot{ID: "custom", Instructions: custom})
		st.Runs = append(st.Runs, Run{ID: "previous", BotID: st.Bots[0].ID, Instructions: legacy, Status: "completed"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	st, _ = s.Snapshot()
	if st.Bots[0].Instructions != "Understand the request, arrange work when needed, and reply with actual results." || st.Run("previous").Instructions != "Understand the request, arrange work when needed, and reply with actual results." {
		t.Fatal("legacy defaults still force Chinese")
	}
	if got := st.Bot("custom").Instructions; got != custom {
		t.Fatalf("custom Bot instructions changed to %q", got)
	}
}

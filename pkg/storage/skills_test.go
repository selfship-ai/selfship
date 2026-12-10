package storage_test

import (
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func seedSkillChat(t *testing.T, store *storage.Store, session string, msgs []storage.Message) {
	t.Helper()
	row, err := store.UpsertSession(storage.Session{Tool: "cursor", SessionID: session, LastUpdatedAt: "2026-10-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	for i := range msgs {
		msgs[i].SessionRowID = row
		msgs[i].Tool = "cursor"
		msgs[i].SessionID = session
		msgs[i].Source = "t"
	}
	if _, err := store.CommitExtraction(row, msgs, storage.Watermark{Tool: "cursor", SessionID: session}); err != nil {
		t.Fatal(err)
	}
}

func pageSessions(page storage.SkillPage) []string {
	var out []string
	seen := map[string]bool{}
	for _, row := range page.Rows {
		if !seen[row.SessionID] {
			seen[row.SessionID] = true
			out = append(out, row.SessionID)
		}
	}
	return out
}

func TestSpokenForSkillsChangedOnlyReadsNewRange(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	seedSkillChat(t, store, "old", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "old ask"},
		{SourceMessageID: "a", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "old answer"},
	})
	seedSkillChat(t, store, "grows", []storage.Message{
		{SourceMessageID: "u1", Seq: 1, Role: "user", Kind: "user_text", Text: "first ask"},
	})
	seedSkillChat(t, store, "quiet", []storage.Message{
		{SourceMessageID: "u1", Seq: 1, Role: "user", Kind: "user_text", Text: "quiet ask"},
	})
	cursor, err := store.MessageSnapshot()
	if err != nil {
		t.Fatal(err)
	}

	// After the cursor: a spoken turn in "grows", a tool call only in "old",
	// blank text in "blank", and spoken turns in two new sessions.
	seedSkillChat(t, store, "grows", []storage.Message{
		{SourceMessageID: "a1", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "second answer"},
	})
	seedSkillChat(t, store, "old", []storage.Message{
		{SourceMessageID: "tool", Seq: 3, Role: "assistant", Kind: "tool_call", Text: "git status"},
	})
	seedSkillChat(t, store, "blank", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "   "},
	})
	seedSkillChat(t, store, "new-a", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "new a"},
	})
	seedSkillChat(t, store, "new-b", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "new b"},
	})
	snapshot, err := store.MessageSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	// After the snapshot: left for the next pass, which starts at this snapshot.
	seedSkillChat(t, store, "later", []storage.Message{
		{SourceMessageID: "u", Seq: 1, Role: "user", Kind: "user_text", Text: "too late"},
	})
	seedSkillChat(t, store, "quiet", []storage.Message{
		{SourceMessageID: "a1", Seq: 2, Role: "assistant", Kind: "assistant_text", Text: "answered late"},
	})

	q := storage.SkillQuery{SnapshotID: snapshot, ChangedOnly: true, AfterID: cursor, Limit: 2}
	page, err := store.SpokenForSkills(q)
	if err != nil {
		t.Fatal(err)
	}
	got := pageSessions(page)
	if len(got) != 2 || got[0] != "grows" || got[1] != "new-a" {
		t.Fatalf("first page = %v", got)
	}
	// A changed session brings all its spoken turns up to the snapshot.
	if len(page.Rows) != 3 || page.Rows[0].Text != "first ask" || page.Rows[1].Text != "second answer" {
		t.Fatalf("first page rows = %#v", page.Rows)
	}

	q.AfterTool, q.AfterSession = "cursor", "new-a"
	page, err = store.SpokenForSkills(q)
	if err != nil {
		t.Fatal(err)
	}
	if got := pageSessions(page); len(got) != 1 || got[0] != "new-b" || page.Sessions != 1 {
		t.Fatalf("second page = %v", got)
	}
	// "old" changed only by a tool call, so it stays in the digest.
	if len(page.Digest) != 1 || page.Digest[0].SessionID != "old" {
		t.Fatalf("digest = %#v", page.Digest)
	}

	full, err := store.SpokenForSkills(storage.SkillQuery{SnapshotID: snapshot, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if got := pageSessions(full); len(got) != 5 {
		t.Fatalf("full pass sessions = %v", got)
	}
}

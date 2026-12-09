package storage

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
)

// openAtVersion opens a fresh database with only the first n migrations applied.
func openAtVersion(t *testing.T, n int) *Store {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)", filepath.Join(t.TempDir(), "selfship.db"))
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	s := &Store{db: db, dataDir: t.TempDir()}
	migrateTo(t, s, n)
	return s
}

func migrateTo(t *testing.T, s *Store, n int) {
	t.Helper()
	all := migrations
	migrations = all[:n]
	defer func() { migrations = all }()
	if err := s.migrate(); err != nil {
		t.Fatal(err)
	}
}

func tableExists(t *testing.T, s *Store, name string) bool {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestLegacyMessageBackfillRunsOnce(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var recorded int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, legacyMessageBackfillVersion).Scan(&recorded); err != nil {
		t.Fatal(err)
	}
	if recorded != 1 {
		t.Fatalf("backfill recorded %d times", recorded)
	}

	rowid, err := store.UpsertSession(Session{Tool: "cursor", SessionID: "s1", Workspace: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`
		INSERT INTO messages (session_rowid, tool, session_id, source_message_id, seq, role, text, source)
		VALUES (?, 'cursor', 's1', '', 0, 'user', 'old', 'test')
	`, rowid); err != nil {
		t.Fatal(err)
	}
	if err := store.backfillLegacyMessages(); err != nil {
		t.Fatal(err)
	}
	var source string
	var seq int
	if err := store.db.QueryRow(`SELECT source_message_id, seq FROM messages`).Scan(&source, &seq); err != nil {
		t.Fatal(err)
	}
	if source != "" || seq != 0 {
		t.Fatalf("backfill ran again: source %q seq %d", source, seq)
	}

	if _, err := store.db.Exec(`DELETE FROM schema_migrations WHERE version = ?`, legacyMessageBackfillVersion); err != nil {
		t.Fatal(err)
	}
	if err := store.backfillLegacyMessages(); err != nil {
		t.Fatal(err)
	}
	var id int
	if err := store.db.QueryRow(`SELECT id, source_message_id, seq FROM messages`).Scan(&id, &source, &seq); err != nil {
		t.Fatal(err)
	}
	if source != fmt.Sprintf("legacy-%d", id) || seq != id {
		t.Fatalf("backfill = id %d source %q seq %d", id, source, seq)
	}
}

func TestMigrationDropsExternalEvidence(t *testing.T) {
	store := openAtVersion(t, 4)
	for _, name := range []string{"external_events", "external_source_cursors"} {
		if !tableExists(t, store, name) {
			t.Fatalf("%s missing before migration 5", name)
		}
	}
	if _, err := store.db.Exec(`
		INSERT INTO jobs (job_type, idempotency_key, status, available_at, created_at, updated_at)
			VALUES ('ingest_external_event', 'external:1', 'pending', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO jobs (job_type, idempotency_key, status, available_at, created_at, updated_at)
			VALUES ('episodize_session', 'keep', 'pending', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}
	migrateTo(t, store, 5)

	for _, name := range []string{"external_events", "external_source_cursors"} {
		if tableExists(t, store, name) {
			t.Fatalf("%s still present", name)
		}
	}
	var externalJobs, keptJobs int
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE job_type = 'ingest_external_event'`).Scan(&externalJobs); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE job_type = 'episodize_session'`).Scan(&keptJobs); err != nil {
		t.Fatal(err)
	}
	if externalJobs != 0 || keptJobs != 1 {
		t.Fatalf("jobs after migration 5: external=%d kept=%d", externalJobs, keptJobs)
	}
}

func TestMigrationDropsLearningPipeline(t *testing.T) {
	store := openAtVersion(t, 6)
	rowid, err := store.UpsertSession(Session{Tool: "cursor", SessionID: "s1", Workspace: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(rowid, []Message{{
		SessionRowID: rowid, Tool: "cursor", SessionID: "s1",
		SourceMessageID: "u1", Seq: 1, Role: "user", Kind: KindUserText, Text: "hello", Source: "t",
	}}, Watermark{Tool: "cursor", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.Exec(`
		INSERT INTO jobs (job_type, idempotency_key, status, available_at, created_at, updated_at)
			VALUES ('reflect_episode', 'r1', 'pending', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z');
		INSERT INTO retrievals (bullet_id, channel, created_at) VALUES (1, 'mcp', '2026-01-01T00:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}

	migrateTo(t, store, len(migrations))

	dropped := []string{
		"job_attempts", "jobs", "reflections", "signals", "episode_outcomes", "workflow_links",
		"retrievals", "retrieval_misses", "context_snapshots", "bullet_deltas", "bullets",
		"episodes", "evaluations", "learn_config",
	}
	for _, name := range dropped {
		if tableExists(t, store, name) {
			t.Fatalf("%s still present after migration 7", name)
		}
	}
	msgs, err := store.ListMessagesBySession(rowid)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Text != "hello" {
		t.Fatalf("capture lost in migration: %+v", msgs)
	}
}

func TestFreshDatabaseHasNoLearningTables(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, name := range []string{"jobs", "episodes", "bullets", "reflections", "signals", "retrievals"} {
		if tableExists(t, store, name) {
			t.Fatalf("fresh database has %s", name)
		}
	}
	for _, name := range []string{"sessions", "messages", "watermarks", "raw_events", "artifacts"} {
		if !tableExists(t, store, name) {
			t.Fatalf("fresh database is missing %s", name)
		}
	}
}

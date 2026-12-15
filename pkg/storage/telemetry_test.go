package storage

import (
	"testing"
	"time"
)

func openTelemetryStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func apiEvent(session, key string, cost int64) TelemetryEvent {
	return TelemetryEvent{
		Tool: "claude_code", SessionID: session, DedupeKey: key,
		At: "2026-12-15T07:26:20Z", AccountID: "user_a", Email: "a@example.com",
		CostMicros: cost, InputTokens: 10, APIRequests: 1,
	}
}

func TestTelemetryAfterSessionRow(t *testing.T) {
	st := openTelemetryStore(t)
	rowid, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "s1", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("s1", "k1", 100), apiEvent("s1", "k2", 50)}, time.Now())
	if err != nil || n != 1 {
		t.Fatalf("applied %d, %v", n, err)
	}
	tel, _ := st.GetSessionTelemetry(rowid)
	if tel.CostMicros != 150 || tel.APIRequests != 2 || tel.InputTokens != 20 || tel.Email != "a@example.com" {
		t.Fatalf("telemetry = %+v", tel)
	}
	if pending, _ := st.PendingTelemetrySessions(); len(pending) != 0 {
		t.Fatalf("pending = %v", pending)
	}
	sess, _ := st.GetSession("claude_code", "s1")
	if sess.HumanID != "user_a" {
		t.Fatalf("human_id = %q", sess.HumanID)
	}
}

func TestTelemetryBeforeSessionRowIsClaimed(t *testing.T) {
	st := openTelemetryStore(t)
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("s1", "k1", 100)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.SessionCount(); n != 0 {
		t.Fatal("telemetry created a session row")
	}
	if pending, _ := st.PendingTelemetrySessions(); len(pending) != 1 {
		t.Fatalf("pending = %v", pending)
	}
	// More telemetry while still pending adds up.
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("s1", "k2", 7)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	rowid, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "s1", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	tel, _ := st.GetSessionTelemetry(rowid)
	if tel.CostMicros != 107 || tel.APIRequests != 2 {
		t.Fatalf("telemetry = %+v", tel)
	}
	if pending, _ := st.PendingTelemetrySessions(); len(pending) != 0 {
		t.Fatalf("pending left = %v", pending)
	}
	// A later hook upsert neither repeats the claim nor resets telemetry.
	if _, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "s1", Status: "completed"}); err != nil {
		t.Fatal(err)
	}
	tel, _ = st.GetSessionTelemetry(rowid)
	if tel.CostMicros != 107 {
		t.Fatalf("cost after second upsert = %d", tel.CostMicros)
	}
}

func TestTelemetryRetryIsNotCountedTwice(t *testing.T) {
	st := openTelemetryStore(t)
	rowid, _ := st.UpsertSession(Session{Tool: "claude_code", SessionID: "s1"})
	batch := []TelemetryEvent{apiEvent("s1", "k1", 100)}
	for i := 0; i < 3; i++ {
		if _, err := st.ApplyTelemetry(batch, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	tel, _ := st.GetSessionTelemetry(rowid)
	if tel.CostMicros != 100 || tel.APIRequests != 1 {
		t.Fatalf("telemetry = %+v", tel)
	}
	// The same key in another session is a different event.
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("s2", "k1", 1)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if pending, _ := st.PendingTelemetrySessions(); len(pending) != 1 {
		t.Fatalf("pending = %v", pending)
	}
}

func TestTelemetryKeepsHookHumanID(t *testing.T) {
	st := openTelemetryStore(t)
	if _, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "s1", HumanID: "from-hook"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("s1", "k1", 1)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	sess, _ := st.GetSession("claude_code", "s1")
	if sess.HumanID != "from-hook" {
		t.Fatalf("human_id = %q", sess.HumanID)
	}
	// Identity without an account leaves stored identity alone.
	if _, err := st.ApplyTelemetry([]TelemetryEvent{{Tool: "claude_code", SessionID: "s1", TerminalType: "vscode"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	tel, _ := st.GetSessionTelemetry(sess.ID)
	if tel.Email != "a@example.com" || tel.TerminalType != "vscode" {
		t.Fatalf("telemetry = %+v", tel)
	}
}

func TestTelemetryPrunesOldKeysAndPending(t *testing.T) {
	st := openTelemetryStore(t)
	old := time.Now().Add(-TelemetryRetention - time.Hour)
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("gone", "k1", 1)}, old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyTelemetry([]TelemetryEvent{apiEvent("fresh", "k1", 1)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	pending, _ := st.PendingTelemetrySessions()
	if len(pending) != 1 || pending[0] != "claude_code fresh" {
		t.Fatalf("pending = %v", pending)
	}
	var keys int
	_ = st.DB().QueryRow(`SELECT COUNT(*) FROM telemetry_seen`).Scan(&keys)
	if keys != 1 {
		t.Fatalf("telemetry_seen rows = %d", keys)
	}
}

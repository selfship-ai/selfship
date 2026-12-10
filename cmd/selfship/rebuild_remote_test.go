package main

import (
	"path/filepath"
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// A cloud session posted to /api/v1/ingest names a transcript on another
// machine. Rebuild keeps its messages instead of counting it as failed.
func TestRebuildKeepsSessionWhoseTranscriptIsElsewhere(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	rowid, err := store.UpsertSession(storage.Session{
		Tool: "claude_code", SessionID: "cloud-1",
		TranscriptPath: filepath.Join(t.TempDir(), "gone", "sess.jsonl"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertMessages([]storage.Message{{
		SessionRowID: rowid, Tool: "claude_code", SessionID: "cloud-1",
		SourceMessageID: "u1", Seq: 1, Kind: storage.KindUserText, Text: "hi",
	}}); err != nil {
		t.Fatal(err)
	}
	if code := rebuildSessions(store, "claude_code"); code != 0 {
		t.Fatalf("rebuild exit = %d", code)
	}
	msgs, err := store.ListMessagesBySession(rowid)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages = %d, %v", len(msgs), err)
	}
}

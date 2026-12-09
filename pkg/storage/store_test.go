package storage_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestOpenMigrateAndMessageIdentity(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	rowid, err := store.UpsertSession(storage.Session{
		Tool: "claude_code", SessionID: "s1", Workspace: "/tmp/proj", Status: "completed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if rowid == 0 {
		t.Fatal("expected rowid")
	}

	msgs := []storage.Message{{
		SessionRowID: rowid, Tool: "claude_code", SessionID: "s1",
		SourceMessageID: "m1", Seq: 1, Role: "user", Text: "hello", Source: "jsonl",
	}, {
		SessionRowID: rowid, Tool: "claude_code", SessionID: "s1",
		SourceMessageID: "m2", Seq: 2, Role: "assistant", Text: "hi", Source: "jsonl",
	}}
	n, err := store.CommitExtraction(rowid, msgs, storage.Watermark{
		Tool: "claude_code", SessionID: "s1", TranscriptOffset: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("inserted %d, want 2", n)
	}

	// idempotent re-insert
	n, err = store.CommitExtraction(rowid, msgs, storage.Watermark{
		Tool: "claude_code", SessionID: "s1", TranscriptOffset: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("reinsert inserted %d, want 0", n)
	}

	got, err := store.ListMessagesBySession(rowid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SessionRowID != rowid {
		t.Fatalf("messages = %+v", got)
	}
	if got[0].Kind != storage.KindUserText || got[1].Kind != storage.KindAssistantText {
		t.Fatalf("kinds = %s %s", got[0].Kind, got[1].Kind)
	}
	if !json.Valid([]byte(got[0].Payload)) || !strings.Contains(got[0].Payload, `"kind":"user_text"`) {
		t.Fatalf("payload = %s", got[0].Payload)
	}
}

func TestUpsertSessionIDStableAcrossUpdate(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	first, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "chat-1", Workspace: "/repo", Status: "completed", ExtractionStatus: "ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "chat-1", Workspace: "/repo", Status: "completed", Model: "grok", ExtractionStatus: "ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	if second != first {
		t.Fatalf("repeat upsert id = %d, want %d", second, first)
	}

	n, err := store.CommitExtraction(second, []storage.Message{{
		SessionRowID: second, Tool: "cursor", SessionID: "chat-1",
		SourceMessageID: "m1", Seq: 1, Role: "user", Text: "hello", Source: "sqlite",
	}}, storage.Watermark{Tool: "cursor", SessionID: "chat-1"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("inserted %d, want 1", n)
	}

	// A repeat hook with the same block does not insert it again.
	n, err = store.CommitExtraction(second, []storage.Message{{
		SessionRowID: second, Tool: "cursor", SessionID: "chat-1",
		SourceMessageID: "m1", Seq: 1, Role: "user", Text: "hello", Source: "sqlite",
	}}, storage.Watermark{Tool: "cursor", SessionID: "chat-1"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("repeat insert = %d, want 0", n)
	}

	got, _ := store.GetSessionByID(first)
	if got.ExtractionStatus != "ok" {
		t.Fatalf("extraction_status = %q, hook update must not clobber it", got.ExtractionStatus)
	}
	if err := store.UpdateExtractionStatus(first, "failed"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "chat-1", ExtractionStatus: "ok", Status: "completed",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = store.GetSessionByID(first)
	if got.ExtractionStatus != "failed" {
		t.Fatalf("extraction_status = %q, want failed", got.ExtractionStatus)
	}
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "chat-1", Status: "completed",
	}); err != nil {
		t.Fatal(err)
	}
	got, _ = store.GetSessionByID(first)
	if got.Workspace != "/repo" || got.Model != "grok" {
		t.Fatalf("empty update cleared session fields: %+v", got)
	}
}

func TestRawEventDedup(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	payload := []byte(`{"session_id":"x"}`)
	id := storage.EventIDFromPayload("cursor", payload)
	ok, err := store.InsertRawEvent(storage.RawEvent{
		EventID: id, Tool: "cursor", Payload: string(payload), PayloadHash: storage.PayloadHash(payload),
	})
	if err != nil || !ok {
		t.Fatalf("insert: %v %v", err, ok)
	}
	ok, err = store.InsertRawEvent(storage.RawEvent{
		EventID: id, Tool: "cursor", Payload: string(payload), PayloadHash: storage.PayloadHash(payload),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("expected duplicate raw event ignored")
	}
}

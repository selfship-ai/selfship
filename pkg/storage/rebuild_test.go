package storage_test

import (
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestReplaceSessionCaptureDropsFlattenedRows(t *testing.T) {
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
	if _, err := store.CommitExtraction(rowid, []storage.Message{{
		SessionRowID: rowid, Tool: "claude_code", SessionID: "s1",
		SourceMessageID: "flat", Seq: 1, Role: "user", Text: "old flattened turn", Source: "jsonl",
	}}, storage.Watermark{Tool: "claude_code", SessionID: "s1", TranscriptOffset: 9}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertArtifact(storage.Artifact{
		SessionRowID: rowid, Kind: "file", Path: "old.txt", Content: "old",
	}); err != nil {
		t.Fatal(err)
	}

	n, err := store.ReplaceSessionCapture(rowid, "claude_code", "s1", []storage.Message{{
		SessionRowID: rowid, Tool: "claude_code", SessionID: "s1",
		SourceMessageID: "block-1", Seq: 1, Role: "user", Kind: "user_text", Text: "spoken", Source: "jsonl",
	}, {
		SessionRowID: rowid, Tool: "claude_code", SessionID: "s1",
		SourceMessageID: "block-2", Seq: 2, Role: "tool", Kind: "tool_call", ToolName: "read", Source: "jsonl",
	}}, storage.Watermark{
		Tool: "claude_code", SessionID: "s1", TranscriptOffset: 2,
	}, []storage.Artifact{{Kind: "file", Path: "new.txt", Content: "new"}})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("inserted %d", n)
	}

	msgs, err := store.ListMessagesBySession(rowid)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Kind != "user_text" || msgs[0].Text != "spoken" || msgs[1].Kind != "tool_call" {
		t.Fatalf("messages = %+v", msgs)
	}
	if _, err := store.ReplaceSessionCapture(rowid, "claude_code", "s1", nil, storage.Watermark{}, nil); err == nil {
		t.Fatal("empty rebuild should not wipe the session")
	}
	msgs, err = store.ListMessagesBySession(rowid)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("empty rebuild changed messages: %+v", msgs)
	}
}

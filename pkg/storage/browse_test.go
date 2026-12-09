package storage_test

import (
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestSessionModelCaptures(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	raw := `{"model":"grok-4.7-high-fast","model_id":"grok-4.7","model_params":[{"id":"context","value":"256k"},{"id":"fast","value":"true"}]}`
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "s", Model: "grok-4.7-high-fast", RawMetadata: raw,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "bad", Model: "unknown", RawMetadata: "not-json",
	}); err != nil {
		t.Fatal(err)
	}
	rows, err := store.SessionModelCaptures()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ModelID != "grok-4.7" || !strings.Contains(rows[0].Params, "256k") {
		t.Fatalf("captures = %+v", rows)
	}
}

func TestListSessionSummaries(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	oldID, err := store.UpsertSession(storage.Session{
		Tool: "cursor", SessionID: "old", Workspace: "/work/old",
		LastUpdatedAt: "2026-01-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(oldID, []storage.Message{{
		SessionRowID: oldID, Tool: "cursor", SessionID: "old",
		SourceMessageID: "u", Seq: 1, Role: "user", Text: "older prompt", Source: "t",
	}}, storage.Watermark{Tool: "cursor", SessionID: "old"}); err != nil {
		t.Fatal(err)
	}

	newID, err := store.UpsertSession(storage.Session{
		Tool: "claude_code", SessionID: "new", LastUpdatedAt: "2026-03-01T00:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitExtraction(newID, []storage.Message{{
		SessionRowID: newID, Tool: "claude_code", SessionID: "new",
		SourceMessageID: "u", Seq: 1, Role: "user", Text: "newer prompt", Source: "t",
	}}, storage.Watermark{Tool: "claude_code", SessionID: "new"}); err != nil {
		t.Fatal(err)
	}

	sums, err := store.ListSessionSummaries(10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != 2 || sums[0].SessionID != "new" || sums[0].Title != "newer prompt" || sums[1].Title != "older prompt" {
		t.Fatalf("summaries = %+v", sums)
	}
	n, err := store.CountSessions("")
	if err != nil || n != 2 {
		t.Fatalf("count = %d err=%v", n, err)
	}
	n, err = store.CountSessions("cursor")
	if err != nil || n != 1 {
		t.Fatalf("cursor count = %d err=%v", n, err)
	}
	tools, err := store.ListSessionTools()
	if err != nil || len(tools) != 2 || tools[0] != "claude_code" || tools[1] != "cursor" {
		t.Fatalf("tools = %v err=%v", tools, err)
	}
	page, err := store.ListSessionSummaries(1, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].SessionID != "old" {
		t.Fatalf("older page = %+v", page)
	}
	only, err := store.ListSessionSummaries(10, 0, "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if len(only) != 1 || only[0].SessionID != "old" {
		t.Fatalf("cursor page = %+v", only)
	}
}

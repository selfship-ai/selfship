package extract

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/sync/cursor"
	_ "modernc.org/sqlite"
)

func TestClaudeCodeBlocks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sess.jsonl")
	body := `{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"check the file"},{"type":"text","text":"I will read it"},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"main.go"}}]}}
{"type":"user","uuid":"u2","timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}}
{"type":"user","uuid":"u3","timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","content":"ship it"}}
{"type":"file-history-snapshot","uuid":"skip"}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := (&ClaudeCodeExtractor{}).Extract(&storage.Session{SessionID: "sess", TranscriptPath: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{storage.KindThinking, storage.KindAssistantText, storage.KindToolCall, storage.KindToolResult, storage.KindUserText}
	if len(res.Messages) != len(want) {
		t.Fatalf("messages = %d, want %d (%v)", len(res.Messages), len(want), kinds(res.Messages))
	}
	for i, k := range want {
		if res.Messages[i].Kind != k {
			t.Fatalf("msg %d kind = %s, want %s", i, res.Messages[i].Kind, k)
		}
	}
	if res.Messages[2].ToolName != "Read" || res.Messages[2].ToolCallID != "toolu_1" {
		t.Fatalf("tool call = %+v", res.Messages[2])
	}
	if res.Messages[3].ToolCallID != "toolu_1" || res.Messages[3].Text != "package main" {
		t.Fatalf("tool result = %+v", res.Messages[3])
	}
	if !jsonHas(res.Messages[2].Payload, `"tool_name":"Read"`) {
		t.Fatalf("payload = %s", res.Messages[2].Payload)
	}
}

func TestCodexBlocks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	body := `{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"s"}}
{"timestamp":"2026-01-01T00:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the bug"}]}}
{"timestamp":"2026-01-01T00:00:02Z","type":"response_item","payload":{"type":"reasoning","summary":[],"encrypted_content":"abc"}}
{"timestamp":"2026-01-01T00:00:03Z","type":"response_item","payload":{"type":"function_call","name":"shell","call_id":"call_1","arguments":"{\"cmd\":\"ls\"}"}}
{"timestamp":"2026-01-01T00:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_1","output":"main.go"}}
{"timestamp":"2026-01-01T00:00:05Z","type":"event_msg","payload":{"type":"token_count"}}
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := (&CodexExtractor{}).Extract(&storage.Session{SessionID: "s", TranscriptPath: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{storage.KindUserText, storage.KindThinking, storage.KindToolCall, storage.KindToolResult}
	if len(res.Messages) != len(want) {
		t.Fatalf("kinds = %v", kinds(res.Messages))
	}
	for i, k := range want {
		if res.Messages[i].Kind != k {
			t.Fatalf("msg %d kind = %s, want %s", i, res.Messages[i].Kind, k)
		}
	}
	if !jsonHas(res.Messages[1].Payload, `"encrypted":true`) {
		t.Fatalf("thinking payload = %s", res.Messages[1].Payload)
	}
	if res.Messages[2].ToolCallID != "call_1" || !jsonHas(res.Messages[2].Payload, `"cmd":"ls"`) {
		t.Fatalf("call payload = %s", res.Messages[2].Payload)
	}
	if res.Messages[3].Text != "main.go" || res.Messages[3].ToolCallID != "call_1" {
		t.Fatalf("result = %+v", res.Messages[3])
	}
}

func TestCursorBubbleAndTranscriptBlocks(t *testing.T) {
	raw := []byte(`{
		"type": 2,
		"text": "looking",
		"allThinkingBlocks": [{"text": "plan first"}],
		"toolFormerData": {
			"toolCallId": "tc_1",
			"status": "completed",
			"name": "Read",
			"rawArgs": "{\"path\":\"a.go\"}",
			"result": "package a"
		}
	}`)
	blocks := cursor.BlocksFromBubble(cursor.BubbleHeader{BubbleID: "b1", Type: 2}, raw)
	if len(blocks) != 4 {
		t.Fatalf("bubble blocks = %d (%v)", len(blocks), cursorKinds(blocks))
	}
	if blocks[0].Kind != "assistant_text" || blocks[1].Kind != "thinking" || blocks[2].Kind != "tool_call" || blocks[3].Kind != "tool_result" {
		t.Fatalf("kinds = %v", cursorKinds(blocks))
	}
	if blocks[2].ToolCallID != "tc_1" || blocks[3].Text != "package a" {
		t.Fatalf("tool blocks = %+v %+v", blocks[2], blocks[3])
	}
}

func TestGooseAndOpenHandsBlocks(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sessions.db")
	dbBody := `CREATE TABLE messages (
		id INTEGER PRIMARY KEY,
		session_id TEXT,
		role TEXT,
		content_json TEXT,
		created_timestamp INTEGER
	);
	INSERT INTO messages VALUES (
		1, 's1', 'assistant',
		'[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"done"},{"type":"toolRequest","id":"c1","toolCall":{"value":{"name":"shell","arguments":{"cmd":"ls"}}}},{"type":"toolResponse","id":"c1","toolResult":{"value":{"content":[{"type":"text","text":"a.go"}],"isError":false}}}]',
		100
	);`
	if err := os.WriteFile(dbPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(dbBody); err != nil {
		t.Fatal(err)
	}
	sqlDB.Close()
	t.Setenv("GOOSE_SESSIONS_DB", dbPath)
	gres, err := (&GooseExtractor{}).Extract(&storage.Session{SessionID: "s1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := kinds(gres.Messages); len(got) != 4 || got[0] != storage.KindThinking || got[2] != storage.KindToolCall || got[3] != storage.KindToolResult {
		t.Fatalf("goose kinds = %v", got)
	}
	if gres.Messages[3].Text != "a.go" || gres.Messages[2].ToolCallID != "c1" {
		t.Fatalf("goose tool = %+v %+v", gres.Messages[2], gres.Messages[3])
	}

	evDir := filepath.Join(dir, "events")
	if err := os.MkdirAll(evDir, 0o755); err != nil {
		t.Fatal(err)
	}
	action := `{"kind":"ActionEvent","timestamp":"2026-01-01T00:00:00Z","source":"agent","tool_name":"terminal","tool_call_id":"oh1","thought":[{"type":"text","text":"run it"}],"tool_call":{"name":"terminal","arguments":{"command":"ls"}}}`
	obs := `{"kind":"ObservationEvent","timestamp":"2026-01-01T00:00:01Z","source":"environment","tool_name":"terminal","tool_call_id":"oh1","observation":{"content":[{"type":"text","text":"ok"}]}}`
	user := `{"kind":"MessageEvent","timestamp":"2026-01-01T00:00:02Z","source":"user","llm_message":{"content":[{"type":"text","text":"thanks"}]}}`
	for name, body := range map[string]string{
		"event-00000-a.json": action,
		"event-00001-b.json": obs,
		"event-00002-c.json": user,
	} {
		if err := os.WriteFile(filepath.Join(evDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ores, err := (&OpenHandsExtractor{}).Extract(&storage.Session{SessionID: "c1", TranscriptPath: evDir}, nil)
	if err != nil {
		t.Fatal(err)
	}
	okinds := kinds(ores.Messages)
	if len(okinds) != 4 || okinds[0] != storage.KindAssistantText || okinds[1] != storage.KindToolCall || okinds[2] != storage.KindToolResult || okinds[3] != storage.KindUserText {
		t.Fatalf("openhands kinds = %v", okinds)
	}
	if ores.Messages[1].ToolCallID != "oh1" || ores.Messages[2].Text != "ok" {
		t.Fatalf("openhands = %+v", ores.Messages)
	}
}

func kinds(msgs []storage.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Kind
	}
	return out
}

func cursorKinds(msgs []cursor.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Kind
	}
	return out
}

func jsonHas(s, sub string) bool {
	return strings.Contains(s, sub)
}

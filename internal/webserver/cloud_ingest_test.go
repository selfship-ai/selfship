package webserver_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/cloudingest"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const testIngestKey = "sship_ingest_test"

func cloudHandler(t *testing.T, key string) (http.Handler, *storage.Store) {
	t.Helper()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetIngestKeySource(func() string { return key })
	return srv.Handler(), store
}

// postIngest sends body from a non-loopback address, as a tunnel would not.
// The UI checks loopback; this route must rely on the key alone.
func postIngest(t *testing.T, h http.Handler, body any, auth string) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	switch b := body.(type) {
	case string:
		raw = []byte(b)
	default:
		var err error
		if raw, err = json.Marshal(b); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/ingest", strings.NewReader(string(raw)))
	req.RemoteAddr = "203.0.113.7:5000"
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestCloudIngestIsOffWithoutKey(t *testing.T) {
	h, _ := cloudHandler(t, "")
	rec := postIngest(t, h, cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "s"}}, "Bearer anything")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
}

func TestCloudIngestRejectsWrongKey(t *testing.T) {
	h, store := cloudHandler(t, testIngestKey)
	body := cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "s"}}
	for _, auth := range []string{"", "Bearer wrong", testIngestKey, "Basic " + testIngestKey} {
		if rec := postIngest(t, h, body, auth); rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: status = %d", auth, rec.Code)
		}
	}
	if n, _ := store.SessionCount(); n != 0 {
		t.Fatalf("sessions = %d after rejected posts", n)
	}
}

func TestCloudIngestValidatesBody(t *testing.T) {
	h, _ := cloudHandler(t, testIngestKey)
	auth := "Bearer " + testIngestKey
	cases := map[string]any{
		"not json":       "nope",
		"no session":     cloudingest.Body{Tool: "claude_code"},
		"unparsed":       cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "unparsed"}},
		"bad tool":       cloudingest.Body{Tool: "../etc", Session: cloudingest.Session{SessionID: "s"}},
		"bad status":     cloudingest.Body{Tool: "claude_code", ExtractionStatus: "weird", Session: cloudingest.Session{SessionID: "s"}},
		"bad kind":       cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "s"}, Messages: []cloudingest.Message{{Kind: "shout"}}},
		"negative seq":   cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "s"}, Messages: []cloudingest.Message{{Seq: -1}}},
		"payload broken": `{"tool":"claude_code","session":{"session_id":"s"},"messages":[{"payload":"x"}]}`,
	}
	for name, body := range cases {
		rec := postIngest(t, h, body, auth)
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: status = %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// TestCloudIngestFromBridgeBody posts what selfship-bridge --cloud builds,
// with the transcript gone from this machine, twice as the session grows.
func TestCloudIngestFromBridgeBody(t *testing.T) {
	h, store := cloudHandler(t, testIngestKey)
	auth := "Bearer " + testIngestKey
	transcript := filepath.Join(t.TempDir(), "sess.jsonl")
	hook := `{"session_id":"cloud-1","cwd":"/workspace/app","transcript_path":"` + transcript + `","hook_event_name":"Stop"}`

	first := `{"type":"user","uuid":"u1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"fix the build"}}
{"type":"assistant","uuid":"a1","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"Reading it"},{"type":"tool_use","id":"toolu_1","name":"Read","input":{"file_path":"main.go"}}]}}
`
	body := bridgeBody(t, transcript, first, hook)
	if len(body.Messages) != 3 {
		t.Fatalf("bridge extracted %d messages", len(body.Messages))
	}
	rec := postIngest(t, h, body, auth)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"messages":3`) {
		t.Fatalf("first post = %d %s", rec.Code, rec.Body.String())
	}

	second := first + `{"type":"user","uuid":"u2","timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"package main"}]}}
{"type":"user","uuid":"u3","timestamp":"2026-01-01T00:00:03Z","message":{"role":"user","content":"ship it"}}
`
	rec = postIngest(t, h, bridgeBody(t, transcript, second, hook), auth)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"messages":2`) {
		t.Fatalf("second post = %d %s", rec.Code, rec.Body.String())
	}
	again := postIngest(t, h, bridgeBody(t, transcript, second, hook), auth)
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), `"messages":0`) {
		t.Fatalf("repeat post = %d %s", again.Code, again.Body.String())
	}

	sess, err := store.GetSession("claude_code", "cloud-1")
	if err != nil || sess == nil {
		t.Fatalf("session: %v %v", sess, err)
	}
	if sess.Workspace != "/workspace/app" || sess.ExtractionStatus != "ok" || sess.LastSyncedAt == "" {
		t.Fatalf("session = %+v", sess)
	}
	msgs, err := store.ListMessagesBySession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantKinds := []string{storage.KindUserText, storage.KindAssistantText, storage.KindToolCall, storage.KindToolResult, storage.KindUserText}
	if len(msgs) != len(wantKinds) {
		t.Fatalf("messages = %d, want %d", len(msgs), len(wantKinds))
	}
	for i, m := range msgs {
		if m.Kind != wantKinds[i] || m.Seq != i+1 {
			t.Fatalf("msg %d = kind %s seq %d, want %s seq %d", i, m.Kind, m.Seq, wantKinds[i], i+1)
		}
	}
	if msgs[2].ToolName != "Read" || msgs[3].ToolCallID != "toolu_1" || msgs[4].Text != "ship it" {
		t.Fatalf("messages = %+v", msgs)
	}
}

// bridgeBody writes the transcript, builds the bridge's body, and removes the
// file again so the daemon cannot have read it.
func bridgeBody(t *testing.T, path, transcript, hook string) cloudingest.Body {
	t.Helper()
	if err := os.WriteFile(path, []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	body := cloudingest.FromHook("claude_code", []byte(hook))
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if body.ExtractionStatus != "ok" {
		t.Fatalf("bridge extraction = %s", body.ExtractionStatus)
	}
	return body
}

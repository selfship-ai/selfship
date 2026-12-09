package webserver_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestWebhookContracts(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	open := webserver.New("127.0.0.1:0", store, nil, logger)
	h := open.Handler()

	health := httptest.NewRecorder()
	h.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/health", nil))
	if health.Code != http.StatusOK {
		t.Fatalf("health status = %d", health.Code)
	}
	for _, field := range []string{`"status":"ok"`, `"service":"webserver"`, `"ingested"`} {
		if !strings.Contains(health.Body.String(), field) {
			t.Errorf("health missing %s: %s", field, health.Body.String())
		}
	}

	body := `{"note":"no session"}`
	first := post(t, h, "/webhook/claude_code", body, "")
	if first.Code != http.StatusOK || strings.TrimSpace(first.Body.String()) != `{"accepted":true}` {
		t.Fatalf("webhook = %d %s", first.Code, first.Body.String())
	}
	again := post(t, h, "/webhook/claude_code", body, "")
	if again.Code != http.StatusOK || !strings.Contains(again.Body.String(), `"duplicate":true`) {
		t.Fatalf("duplicate = %d %s", again.Code, again.Body.String())
	}
	header := post(t, h, "/webhook", `{"hello":1}`, "")
	if header.Code != http.StatusOK || strings.TrimSpace(header.Body.String()) != `{"accepted":true}` {
		t.Fatalf("header webhook = %d %s", header.Code, header.Body.String())
	}

	bad := post(t, h, "/webhook/claude_code", `not-json`, "")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid json = %d", bad.Code)
	}
	empty := post(t, h, "/webhook/claude_code", ``, "")
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("empty body = %d", empty.Code)
	}

	locked := webserver.New("127.0.0.1:0", store, nil, logger)
	locked.SetAuthToken("secret")
	lh := locked.Handler()
	denied := post(t, lh, "/webhook/claude_code", `{"session_id":"x"}`, "")
	if denied.Code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d", denied.Code)
	}
	allowed := post(t, lh, "/webhook/codex", `{"hello":1}`, "secret")
	if allowed.Code != http.StatusOK || strings.TrimSpace(allowed.Body.String()) != `{"accepted":true}` {
		t.Fatalf("token webhook = %d %s", allowed.Code, allowed.Body.String())
	}
	ui := httptest.NewRequest(http.MethodGet, "/", nil)
	ui.RemoteAddr = "127.0.0.1:9"
	uiRec := httptest.NewRecorder()
	lh.ServeHTTP(uiRec, ui)
	if uiRec.Code != http.StatusOK {
		t.Fatalf("loopback ui with token set = %d", uiRec.Code)
	}
	v6 := httptest.NewRequest(http.MethodGet, "/", nil)
	v6.RemoteAddr = "[::1]:9"
	v6Rec := httptest.NewRecorder()
	lh.ServeHTTP(v6Rec, v6)
	if v6Rec.Code != http.StatusOK {
		t.Fatalf("ipv6 loopback ui = %d", v6Rec.Code)
	}

	badPage := httptest.NewRequest(http.MethodGet, "/?page=0", nil)
	badPage.RemoteAddr = "127.0.0.1:9"
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badPage)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad page = %d", badRec.Code)
	}

	waitSettled(t, store)
}

func TestWebhookMissingTranscriptIsNotRetried(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := webserver.New("127.0.0.1:0", store, nil, logger).Handler()
	body := `{"session_id":"gone","hook_event_name":"Stop","transcript_path":"` + t.TempDir() + `/gone.jsonl"}`
	if rec := post(t, h, "/webhook/claude_code", body, ""); rec.Code != http.StatusOK {
		t.Fatalf("webhook = %d %s", rec.Code, rec.Body.String())
	}
	waitSettled(t, store)
	var status, reason string
	if err := store.DB().QueryRow(`SELECT status, COALESCE(quarantine_reason,'') FROM raw_events`).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "quarantined" || reason != "transcript missing" {
		t.Fatalf("status = %q reason = %q", status, reason)
	}
}

func TestWebhookFailedExtractionSchedulesRetry(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := webserver.New("127.0.0.1:0", store, nil, logger).Handler()
	body := `{"session_id":"unreadable","hook_event_name":"Stop","transcript_path":"` + t.TempDir() + `"}`
	if rec := post(t, h, "/webhook/claude_code", body, ""); rec.Code != http.StatusOK {
		t.Fatalf("webhook = %d %s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var attempts int
		var status, next string
		err := store.DB().QueryRow(`SELECT attempts, status, COALESCE(next_attempt_at,'') FROM raw_events`).Scan(&attempts, &status, &next)
		if err == nil && attempts == 1 {
			if status != "accepted" || next == "" {
				t.Fatalf("status = %q next = %q", status, next)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("failed extraction did not schedule a retry")
}

func post(t *testing.T, h http.Handler, path, body, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:9"
	if path == "/webhook" {
		req.Header.Set("X-Event-Type", "cursor")
	}
	if token != "" {
		req.Header.Set("X-Aptsy-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func waitSettled(t *testing.T, store *storage.Store) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		err := store.DB().QueryRow(`SELECT COUNT(*) FROM raw_events WHERE status = 'accepted'`).Scan(&n)
		if err == nil && n == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("raw events still accepted")
}

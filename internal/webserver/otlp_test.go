package webserver_test

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const otlpSession = "11111111-1111-4111-8111-111111111111"

func otlpHandler(t *testing.T, key string) (http.Handler, *storage.Store, string) {
	t.Helper()
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := webserver.New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv.SetIngestKeySource(func() string { return key })
	statePath := filepath.Join(t.TempDir(), "cloud_setup.json")
	srv.SetCloudSetupPath(statePath)
	return srv.Handler(), store, statePath
}

func otlpFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../pkg/telemetry/providers/claudecode/testdata/logs.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// postOTLP sends from a non-loopback address, as a tunnel delivers it.
func postOTLP(t *testing.T, h http.Handler, path string, body []byte, contentType, encoding, auth string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.RemoteAddr = "203.0.113.7:5000"
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestOTLPLogsNeedTheIngestKey(t *testing.T) {
	h, _, _ := otlpHandler(t, "")
	body := otlpFixture(t)
	if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", body, "application/json", "", "Bearer x"); rec.Code != http.StatusForbidden {
		t.Fatalf("no key saved: status = %d", rec.Code)
	}
	h, store, _ := otlpHandler(t, testIngestKey)
	for _, auth := range []string{"", "Bearer wrong", testIngestKey} {
		if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", body, "application/json", "", auth); rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: status = %d", auth, rec.Code)
		}
	}
	if pending, _ := store.PendingTelemetrySessions(); len(pending) != 0 {
		t.Fatalf("unauthorized export stored: %v", pending)
	}
}

func TestOTLPLogsStoreTelemetry(t *testing.T) {
	h, store, statePath := otlpHandler(t, testIngestKey)
	body := otlpFixture(t)

	// gzip, as exporters usually send it.
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write(body)
	_ = zw.Close()
	rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", gz.Bytes(), "application/json", "gzip", "Bearer "+testIngestKey)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() != "{}" {
		t.Fatalf("status = %d type %q body %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
	// A retried export adds nothing.
	if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", body, "application/json", "", "Bearer "+testIngestKey); rec.Code != http.StatusOK {
		t.Fatalf("retry status = %d", rec.Code)
	}
	if n, _ := store.SessionCount(); n != 0 {
		t.Fatal("telemetry created a session before the hook did")
	}

	rowid, err := store.UpsertSession(storage.Session{Tool: "claude_code", SessionID: otlpSession, Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	sess, _ := store.GetSession("claude_code", otlpSession)
	tel, _ := store.GetSessionTelemetry(rowid)
	if sess.HumanID != "user_01TESTACCOUNT0000000000" || tel.Email != "dev@example.com" ||
		tel.CostMicros != 325758 || tel.APIRequests != 3 {
		t.Fatalf("human_id %q telemetry %+v", sess.HumanID, tel)
	}

	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"last_telemetry"`) || !strings.Contains(string(raw), otlpSession) {
		t.Fatalf("cloud state = %s", raw)
	}
}

func TestOTLPRejectsBadRequests(t *testing.T) {
	h, _, _ := otlpHandler(t, testIngestKey)
	auth := "Bearer " + testIngestKey
	if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", []byte("{}"), "text/plain", "", auth); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain: status = %d", rec.Code)
	}
	if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", []byte("{"), "application/json", "", auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad json: status = %d", rec.Code)
	}
	if rec := postOTLP(t, h, "/api/v1/otlp/v1/logs", []byte("x"), "application/json", "gzip", auth); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad gzip: status = %d", rec.Code)
	}
}

func TestOTLPMetricsAndTracesAreDropped(t *testing.T) {
	h, _, _ := otlpHandler(t, testIngestKey)
	for _, path := range []string{"/api/v1/otlp/v1/metrics", "/api/v1/otlp/v1/traces"} {
		rec := postOTLP(t, h, path, nil, "application/x-protobuf", "", "Bearer "+testIngestKey)
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/x-protobuf" || rec.Body.Len() != 0 {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		if rec := postOTLP(t, h, path, nil, "application/x-protobuf", "", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without key: status = %d", path, rec.Code)
		}
	}
}

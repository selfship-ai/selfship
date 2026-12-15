package webserver_test

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/cloudingest"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func getLocal(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestSessionsShowCloudAndTelemetry(t *testing.T) {
	h, store := cloudHandler(t, testIngestKey)
	body := cloudingest.Body{Tool: "claude_code", Session: cloudingest.Session{SessionID: "cloud-s"}}
	if rec := postIngest(t, h, body, "Bearer "+testIngestKey); rec.Code != http.StatusOK {
		t.Fatalf("ingest = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := store.UpsertSession(storage.Session{Tool: "claude_code", SessionID: "local-s"}); err != nil {
		t.Fatal(err)
	}
	ev := storage.TelemetryEvent{
		Tool: "claude_code", SessionID: "cloud-s", DedupeKey: "k1", At: "2026-12-15T19:01:20Z",
		RemoteSessionID: "cse_01ABC", AccountUUID: "acct-uuid-1", Email: "dev@example.com", OrgID: "org-1",
		CostMicros: 602093, InputTokens: 2, OutputTokens: 25, CacheReadTokens: 54766, CacheCreationTokens: 73829, APIRequests: 1,
	}
	if _, err := store.ApplyTelemetry([]storage.TelemetryEvent{ev}, time.Now()); err != nil {
		t.Fatal(err)
	}

	list := getLocal(t, h, "/")
	if strings.Count(list, `class="cloud-badge"`) != 1 {
		t.Fatalf("want one cloud badge:\n%s", list)
	}
	if !strings.Contains(list, "<th>User</th>") || !strings.Contains(list, "dev@example.com") {
		t.Fatalf("user column missing:\n%s", list)
	}

	sums, err := store.ListSessionSummaries(10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	for _, s := range sums {
		if s.SessionID == "cloud-s" {
			id = s.ID
		}
	}
	detail := getLocal(t, h, "/sessions/"+strconv.FormatInt(id, 10))
	for _, want := range []string{"cloud-badge", "Account", "acct-uuid-1", "org-1", "cse_01ABC", "Usage", "$0.60", "73,829", "54,766", "API requests"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail missing %q", want)
		}
	}
}

package cloudingest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFromHookKeepsRawWhenUnparsed(t *testing.T) {
	body := FromHook("cursor", []byte("not-json"))
	if body.ExtractionStatus != "failed" || body.Session.SessionID != "unparsed" {
		t.Fatalf("%+v", body)
	}
	if string(body.Raw) != "not-json" {
		t.Fatal("raw payload dropped")
	}
}

func TestPostSendsKeyAndBody(t *testing.T) {
	var gotAuth, gotTool string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		var body Body
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &body)
		gotTool = body.Tool
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"session_id":"s"}`))
	}))
	defer srv.Close()
	err := Post(context.Background(), srv.URL, "apk_testkeytestkeytestkey", Body{Tool: "cursor", Session: Session{SessionID: "s"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer apk_testkeytestkeytestkey" || gotTool != "cursor" {
		t.Fatalf("auth %q tool %q", gotAuth, gotTool)
	}
}

func TestPostRetriesThenSucceeds(t *testing.T) {
	previous := retryDelay
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = previous })
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n < 3 {
			http.Error(w, "busy", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if err := Post(context.Background(), srv.URL, "apk_testkeytestkeytestkey", Body{Tool: "cursor", Session: Session{SessionID: "s"}}); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("attempts = %d", n)
	}
}

func TestPostDoesNotRetryClientError(t *testing.T) {
	previous := retryDelay
	retryDelay = time.Millisecond
	t.Cleanup(func() { retryDelay = previous })
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.Error(w, "no", http.StatusUnauthorized)
	}))
	defer srv.Close()
	err := Post(context.Background(), srv.URL, "apk_testkeytestkeytestkey", Body{Tool: "cursor"})
	if err == nil || n != 1 {
		t.Fatalf("err=%v attempts=%d", err, n)
	}
}

func TestPostRejectsMissingKey(t *testing.T) {
	err := Post(context.Background(), "http://example", "", Body{})
	if err == nil || !strings.Contains(err.Error(), "APTSY_INGEST_KEY") {
		t.Fatalf("err = %v", err)
	}
}

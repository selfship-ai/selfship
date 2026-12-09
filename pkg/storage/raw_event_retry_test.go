package storage_test

import (
	"testing"
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestRawEventFailureBacksOffThenQuarantines(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ev := storage.RawEvent{EventID: "e1", Tool: "claude_code", Payload: "{}", PayloadHash: "h",
		ReceivedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
	if _, err := store.InsertRawEvent(ev); err != nil {
		t.Fatal(err)
	}

	const base = 30 * time.Second
	for want := 1; want <= 7; want++ {
		before := time.Now()
		n, quarantined, err := store.RecordRawEventFailure("e1", "boom", 7, base)
		if err != nil || quarantined || n != want {
			t.Fatalf("failure %d: n=%d quarantined=%v err=%v", want, n, quarantined, err)
		}
		var next string
		if err := store.DB().QueryRow(`SELECT next_attempt_at FROM raw_events WHERE event_id = 'e1'`).Scan(&next); err != nil {
			t.Fatal(err)
		}
		at, err := time.Parse(time.RFC3339, next)
		if err != nil {
			t.Fatal(err)
		}
		delay := at.Sub(before.Truncate(time.Second))
		wantDelay := base << (want - 1)
		if delay < wantDelay-time.Second || delay > wantDelay+2*time.Second {
			t.Fatalf("failure %d: delay %s, want %s", want, delay, wantDelay)
		}
		events, err := store.ListStaleAcceptedRawEvents(time.Now(), 10)
		if err != nil || len(events) != 0 {
			t.Fatalf("failure %d: event listed before its retry time: %v %v", want, events, err)
		}
	}

	n, quarantined, err := store.RecordRawEventFailure("e1", "boom", 7, base)
	if err != nil || !quarantined || n != 8 {
		t.Fatalf("final failure: n=%d quarantined=%v err=%v", n, quarantined, err)
	}
	var status, reason, lastErr string
	if err := store.DB().QueryRow(`SELECT status, quarantine_reason, last_error FROM raw_events WHERE event_id = 'e1'`).Scan(&status, &reason, &lastErr); err != nil {
		t.Fatal(err)
	}
	if status != "quarantined" || reason != "retry limit" || lastErr != "boom" {
		t.Fatalf("status=%q reason=%q last_error=%q", status, reason, lastErr)
	}
	if n, _, err := store.RecordRawEventFailure("e1", "boom", 7, base); err != nil || n != 0 {
		t.Fatalf("a quarantined event should not be counted again: n=%d err=%v", n, err)
	}
}

func TestRawEventDueRetryIsListed(t *testing.T) {
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ev := storage.RawEvent{EventID: "e2", Tool: "cursor", Payload: "{}", PayloadHash: "h",
		ReceivedAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)}
	if _, err := store.InsertRawEvent(ev); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.RecordRawEventFailure("e2", "boom", 7, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := store.DB().Exec(`UPDATE raw_events SET next_attempt_at = ? WHERE event_id = 'e2'`, past); err != nil {
		t.Fatal(err)
	}
	events, err := store.ListStaleAcceptedRawEvents(time.Now(), 10)
	if err != nil || len(events) != 1 || events[0].EventID != "e2" {
		t.Fatalf("events = %v err = %v", events, err)
	}
}

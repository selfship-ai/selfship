package storage

import (
	"testing"
	"time"
)

func TestSessionOrigin(t *testing.T) {
	st := openTelemetryStore(t)
	local, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "local"})
	if err != nil {
		t.Fatal(err)
	}
	bridged, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "bridged"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkSessionCloud(bridged); err != nil {
		t.Fatal(err)
	}
	// Telemetry with a remote session id marks a session cloud even before
	// the bridge has posted it through cloud ingest.
	remote, err := st.UpsertSession(Session{Tool: "claude_code", SessionID: "remote"})
	if err != nil {
		t.Fatal(err)
	}
	ev := apiEvent("remote", "k1", 10)
	ev.RemoteSessionID = "cse_01"
	if _, err := st.ApplyTelemetry([]TelemetryEvent{ev}, time.Now()); err != nil {
		t.Fatal(err)
	}

	for rowid, want := range map[int64]bool{local: false, bridged: true, remote: true} {
		got, err := st.IsSessionCloud(rowid)
		if err != nil || got != want {
			t.Fatalf("row %d cloud = %v (%v), want %v", rowid, got, err, want)
		}
	}
	sums, err := st.ListSessionSummaries(10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]SessionSummary{}
	for _, s := range sums {
		byID[s.SessionID] = s
	}
	if byID["local"].Cloud || !byID["bridged"].Cloud || !byID["remote"].Cloud {
		t.Fatalf("cloud flags = %+v", byID)
	}
	if byID["remote"].Email != "a@example.com" || byID["local"].Email != "" {
		t.Fatalf("emails = %q %q", byID["remote"].Email, byID["local"].Email)
	}
}

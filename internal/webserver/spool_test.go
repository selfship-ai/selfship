package webserver

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/pkg/storage"
)

func TestReplaySpoolQueuesHookPayloads(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := apphome.In(home, "spool", "claude_code")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "1.json")
	bad := filepath.Join(dir, "2.json")
	if err := os.WriteFile(good, []byte(`{"session_id":"s1","hook_event_name":"Stop"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.replaySpool()

	for _, path := range []string{good, bad} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s left in spool", filepath.Base(path))
		}
	}
	events, err := store.ListStaleAcceptedRawEvents(time.Now().Add(time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Tool != "claude_code" {
		t.Fatalf("accepted events = %+v", events)
	}
}

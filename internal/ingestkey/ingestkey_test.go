package ingestkey

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureKeepsKeyAndRotateReplacesIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", FileName)
	if got := LoadFrom(path); got != "" {
		t.Fatalf("missing file loaded %q", got)
	}
	first, err := EnsureAt(path, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(first, "sship_ingest_") || len(first) != len("sship_ingest_")+64 {
		t.Fatalf("key = %q", first)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}
	again, err := EnsureAt(path, false)
	if err != nil || again != first {
		t.Fatalf("ensure again = %q, %v; want %q", again, err, first)
	}
	rotated, err := EnsureAt(path, true)
	if err != nil || rotated == first {
		t.Fatalf("rotate = %q, %v", rotated, err)
	}
	if got := LoadFrom(path); got != rotated {
		t.Fatalf("load after rotate = %q, want %q", got, rotated)
	}
}

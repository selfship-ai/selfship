package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOpenAdoptsLegacyDatabase(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`CREATE TABLE carried (v TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().Exec(`INSERT INTO carried (v) VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		from := filepath.Join(dir, dbFile+suffix)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		if err := os.Rename(from, filepath.Join(dir, legacyDBFile+suffix)); err != nil {
			t.Fatal(err)
		}
	}

	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var v string
	if err := s.DB().QueryRow(`SELECT v FROM carried`).Scan(&v); err != nil {
		t.Fatalf("legacy rows not carried over: %v", err)
	}
	if v != "kept" {
		t.Fatalf("v = %q", v)
	}
	if _, err := os.Stat(filepath.Join(dir, legacyDBFile)); !os.IsNotExist(err) {
		t.Fatalf("%s still present: %v", legacyDBFile, err)
	}
}

func TestOpenKeepsCurrentDatabaseOverLegacy(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	legacy := filepath.Join(dir, legacyDBFile)
	if err := os.WriteFile(legacy, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy file should be left alone when selfship.db exists: %v", err)
	}
}

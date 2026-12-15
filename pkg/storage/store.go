package storage

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Store wraps the Selfship ingestion SQLite database.
type Store struct {
	db      *sql.DB
	dataDir string
	// telemetryReady is true once migration 20 has made the telemetry tables.
	telemetryReady bool
}

// Open opens (or creates) the Selfship database at the given path.
func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("storage: mkdir: %w", err)
	}
	dbPath := filepath.Join(dataDir, dbFile)
	if err := adoptLegacyDB(dataDir); err != nil {
		return nil, err
	}
	// busy_timeout covers a restart that overlaps the previous process releasing
	// the database. A lock held longer than this fails Open, and start reports it.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(30000)&_pragma=foreign_keys(1)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: open: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: ping: %w", err)
	}
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: enable foreign_keys: %w", err)
	}
	s := &Store{db: db, dataDir: dataDir}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database connection.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying sql.DB for packages that need transactions.
func (s *Store) DB() *sql.DB {
	return s.db
}

// DataDir returns the directory that holds selfship.db.
func (s *Store) DataDir() string {
	return s.dataDir
}

// dbFile is the database file name inside the data directory.
const dbFile = "selfship.db"

// legacyDBFile is the name the database had before the Aptsy rename.
const legacyDBFile = "aptsy.db"

// adoptLegacyDB renames aptsy.db, with its WAL and shared-memory files, to
// selfship.db when only the old database exists. The side files move first, so
// an interrupted rename leaves the main file under the old name and the next
// Open finishes the job without losing writes that were still in the WAL.
func adoptLegacyDB(dataDir string) error {
	current := filepath.Join(dataDir, dbFile)
	legacy := filepath.Join(dataDir, legacyDBFile)
	if _, err := os.Stat(current); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("storage: stat %s: %w", current, err)
	}
	if _, err := os.Stat(legacy); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("storage: stat %s: %w", legacy, err)
	}
	for _, suffix := range []string{"-wal", "-shm", ""} {
		from, to := legacy+suffix, current+suffix
		if err := os.Rename(from, to); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("storage: rename %s to %s: %w", from, to, err)
		}
	}
	return nil
}

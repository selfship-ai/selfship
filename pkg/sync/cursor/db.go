package cursor

import (
	"database/sql"
	"fmt"
	"os"

	_ "modernc.org/sqlite"
)

// DB wraps read-only access to a Cursor state.vscdb SQLite database.
type DB struct {
	path string
	db   *sql.DB
}

// OpenDB opens a Cursor state.vscdb in read-only mode.
func OpenDB(path string) (*DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("cursor db: %w", err)
	}

	dsn := fmt.Sprintf("file:%s?mode=ro", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("cursor db: open: %w", err)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("cursor db: ping: %w", err)
	}

	return &DB{path: path, db: db}, nil
}

// Close releases the database connection.
func (d *DB) Close() error {
	if d.db == nil {
		return nil
	}
	return d.db.Close()
}

// Path returns the filesystem path of the database.
func (d *DB) Path() string {
	return d.path
}

// HasTable reports whether the database has a table with this name.
func (d *DB) HasTable(name string) (bool, error) {
	var n int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// GetKV fetches a value from cursorDiskKV by exact key.
func (d *DB) GetKV(key string) ([]byte, error) {
	var value []byte
	err := d.db.QueryRow(`SELECT value FROM cursorDiskKV WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cursor db: get kv %q: %w", key, err)
	}
	return value, nil
}

// GetItem fetches a value from ItemTable by exact key.
func (d *DB) GetItem(key string) ([]byte, error) {
	var value []byte
	err := d.db.QueryRow(`SELECT value FROM ItemTable WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cursor db: get item %q: %w", key, err)
	}
	return value, nil
}

// ListKVKeys returns keys matching a LIKE pattern.
func (d *DB) ListKVKeys(pattern string) ([]string, error) {
	rows, err := d.db.Query(`SELECT key FROM cursorDiskKV WHERE key LIKE ?`, pattern)
	if err != nil {
		return nil, fmt.Errorf("cursor db: list kv keys: %w", err)
	}
	defer rows.Close()

	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

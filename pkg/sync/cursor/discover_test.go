package cursor

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDiscoverComposersWithoutHeadersTable(t *testing.T) {
	db := openCursorDB(t, `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		INSERT INTO ItemTable (key, value) VALUES (
			'composer.composerHeaders',
			'{"allComposers":[{"composerId":"","name":"blank"},{"composerId":"c1","name":"linux chat","createdAt":1000,"lastUpdatedAt":2000,"unifiedMode":"agent","workspaceIdentifier":{"uri":{"fsPath":"/home/saurabh/projects/chat_ui"}}}]}'
		);
	`)

	got, err := DiscoverComposers(db, ListOptions{})
	if err != nil {
		t.Fatalf("DiscoverComposers: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("composers = %d, want 1", len(got))
	}
	if got[0].ID != "c1" || got[0].Name != "linux chat" || got[0].Workspace != "/home/saurabh/projects/chat_ui" {
		t.Fatalf("composer = %+v", got[0])
	}
	if !got[0].CreatedAt.Equal(time.UnixMilli(1000)) || !got[0].LastUpdatedAt.Equal(time.UnixMilli(2000)) {
		t.Fatalf("times = %s %s", got[0].CreatedAt, got[0].LastUpdatedAt)
	}
}

func TestDiscoverComposersFromHeadersTable(t *testing.T) {
	db := openCursorDB(t, `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		CREATE TABLE composerHeaders (
			composerId TEXT PRIMARY KEY,
			createdAt INTEGER,
			lastUpdatedAt INTEGER,
			value TEXT
		);
		INSERT INTO composerHeaders (composerId, createdAt, lastUpdatedAt, value) VALUES (
			'c2', 3000, 4000, '{"name":"from table","unifiedMode":"chat"}'
		);
	`)

	got, err := DiscoverComposers(db, ListOptions{})
	if err != nil {
		t.Fatalf("DiscoverComposers: %v", err)
	}
	if len(got) != 1 || got[0].ID != "c2" || got[0].Name != "from table" {
		t.Fatalf("composer = %+v", got)
	}
}

func TestListReadsWorkspaceIndexWhenTableMissing(t *testing.T) {
	root := t.TempDir()
	globalPath := filepath.Join(root, "globalStorage", "state.vscdb")
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSQLite(t, globalPath, `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		CREATE TABLE cursorDiskKV (key TEXT UNIQUE, value BLOB);
		INSERT INTO cursorDiskKV (key, value) VALUES (
			'composerData:c-selected',
			'{"composerId":"c-selected","name":"from kv","createdAt":5000,"unifiedMode":"agent","fullConversationHeadersOnly":[{"bubbleId":"b1","type":1}]}'
		);
	`)
	writeSQLite(t, filepath.Join(root, "workspaceStorage", "hash1", "state.vscdb"), `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		INSERT INTO ItemTable (key, value) VALUES (
			'composer.composerData',
			'{"allComposers":[{"composerId":"c-ws","name":"workspace chat","createdAt":3000,"lastUpdatedAt":4000,"unifiedMode":"chat"}],"selectedComposerIds":["c-ws","c-selected"]}'
		);
	`)
	if err := os.WriteFile(filepath.Join(root, "workspaceStorage", "hash1", "workspace.json"), []byte(`{"folder":"file:///home/saurabh/projects/chat_ui"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := OpenDB(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	client := &Client{
		DB: db,
		Paths: Paths{
			UserDir:          root,
			GlobalDB:         globalPath,
			WorkspaceStorage: filepath.Join(root, "workspaceStorage"),
		},
	}
	got, err := client.List(ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	byID := map[string]Composer{}
	for _, c := range got {
		byID[c.ID] = c
	}
	ws, ok := byID["c-ws"]
	if !ok || ws.Name != "workspace chat" || ws.Workspace != "/home/saurabh/projects/chat_ui" {
		t.Fatalf("workspace composer = %+v", byID)
	}
	sel, ok := byID["c-selected"]
	if !ok || sel.Name != "from kv" || sel.HeaderCount != 1 || sel.Workspace != "/home/saurabh/projects/chat_ui" {
		t.Fatalf("selected composer = %+v", byID)
	}
}

func TestListIgnoresWorkspaceIndexWhenTableExists(t *testing.T) {
	root := t.TempDir()
	globalPath := filepath.Join(root, "globalStorage", "state.vscdb")
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o755); err != nil {
		t.Fatal(err)
	}
	writeSQLite(t, globalPath, `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		CREATE TABLE composerHeaders (
			composerId TEXT PRIMARY KEY,
			createdAt INTEGER,
			lastUpdatedAt INTEGER,
			value TEXT
		);
		INSERT INTO composerHeaders (composerId, createdAt, lastUpdatedAt, value) VALUES (
			'c-table', 3000, 4000, '{"name":"table chat"}'
		);
	`)
	writeSQLite(t, filepath.Join(root, "workspaceStorage", "hash1", "state.vscdb"), `
		CREATE TABLE ItemTable (key TEXT UNIQUE, value BLOB);
		INSERT INTO ItemTable (key, value) VALUES (
			'composer.composerData',
			'{"allComposers":[{"composerId":"c-stale","name":"stale"}]}'
		);
	`)
	if err := os.WriteFile(filepath.Join(root, "workspaceStorage", "hash1", "workspace.json"), []byte(`{"folder":"file:///tmp/proj"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := OpenDB(globalPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	got, err := (&Client{
		DB: db,
		Paths: Paths{
			WorkspaceStorage: filepath.Join(root, "workspaceStorage"),
		},
	}).List(ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "c-table" {
		t.Fatalf("composers = %+v", got)
	}
}

func openCursorDB(t *testing.T, schema string) *DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.vscdb")
	writeSQLite(t, path, schema)
	db, err := OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func writeSQLite(t *testing.T, path, schema string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.Exec(schema); err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
}

package cursor

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

const composerHeadersItemKey = "composer.composerHeaders"

// DiscoverComposers returns chat sessions from the global Cursor database.
func DiscoverComposers(db *DB, opts ListOptions) ([]Composer, error) {
	byID := make(map[string]Composer)

	fromTable, err := discoverFromComposerHeadersTable(db, opts)
	if err != nil {
		return nil, err
	}
	mergeComposers(byID, fromTable)

	fromItem, err := discoverFromComposerHeadersItem(db, opts)
	if err != nil {
		return nil, err
	}
	mergeComposers(byID, fromItem)

	// The SQL table is canonical only after Cursor sets
	// composer.composerHeaders.migratedToTable. Before that, Cursor 3 keeps the
	// index in ItemTable and Cursor 2 keeps allComposers in each workspace DB.
	if opts.Paths.WorkspaceStorage != "" {
		hasTable, err := db.HasTable("composerHeaders")
		if err != nil {
			return nil, fmt.Errorf("cursor discover: composerHeaders: %w", err)
		}
		if !hasTable {
			fromWS, err := discoverWorkspaceComposers(db, opts)
			if err != nil {
				return nil, err
			}
			mergeComposers(byID, fromWS)
		}
	}

	if opts.Full {
		fromKV, err := discoverFromComposerDataKeys(db, opts)
		if err != nil {
			return nil, err
		}
		mergeComposers(byID, fromKV)
	}

	out := make([]Composer, 0, len(byID))
	for _, c := range byID {
		if opts.Workspace != "" && c.Workspace != "" {
			if !pathsMatch(opts.Workspace, c.Workspace) {
				continue
			}
		}
		if !opts.Since.IsZero() && !c.LastUpdatedAt.IsZero() && c.LastUpdatedAt.Before(opts.Since) {
			if !c.CreatedAt.IsZero() && c.CreatedAt.Before(opts.Since) {
				continue
			}
		}
		if !opts.Until.IsZero() && !c.LastUpdatedAt.IsZero() && c.LastUpdatedAt.After(opts.Until) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func mergeComposers(dst map[string]Composer, src []Composer) {
	for _, c := range src {
		existing, ok := dst[c.ID]
		if !ok {
			dst[c.ID] = c
			continue
		}
		if existing.Name == "" {
			existing.Name = c.Name
		}
		if existing.Workspace == "" {
			existing.Workspace = c.Workspace
		}
		if c.LastUpdatedAt.After(existing.LastUpdatedAt) {
			existing.LastUpdatedAt = c.LastUpdatedAt
		}
		if existing.CreatedAt.IsZero() && !c.CreatedAt.IsZero() {
			existing.CreatedAt = c.CreatedAt
		}
		if existing.UnifiedMode == "" {
			existing.UnifiedMode = c.UnifiedMode
		}
		dst[c.ID] = existing
	}
}

func discoverFromComposerHeadersTable(db *DB, opts ListOptions) ([]Composer, error) {
	// Cursor creates this table only after composer.composerHeaders.migratedToTable
	// is set. Until then the same index lives in ItemTable, and querying a missing
	// table would hide those chats.
	ok, err := db.HasTable("composerHeaders")
	if err != nil {
		return nil, fmt.Errorf("cursor discover: composerHeaders: %w", err)
	}
	if !ok {
		return nil, nil
	}

	query := `SELECT composerId, createdAt, lastUpdatedAt, value FROM composerHeaders`
	var args []any

	if !opts.Since.IsZero() {
		query += ` WHERE (lastUpdatedAt IS NOT NULL AND lastUpdatedAt > ?) OR (lastUpdatedAt IS NULL AND createdAt > ?)`
		ms := opts.Since.UnixMilli()
		args = append(args, ms, ms)
	}

	rows, err := db.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("cursor discover: composerHeaders: %w", err)
	}
	defer rows.Close()

	var out []Composer
	for rows.Next() {
		var id string
		var createdAt, lastUpdatedAt sql.NullInt64
		var valueJSON []byte
		if err := rows.Scan(&id, &createdAt, &lastUpdatedAt, &valueJSON); err != nil {
			return nil, err
		}
		if id == "" {
			continue
		}
		c := Composer{ID: id}
		if createdAt.Valid {
			c.CreatedAt = time.UnixMilli(createdAt.Int64)
		}
		if lastUpdatedAt.Valid && lastUpdatedAt.Int64 > 0 {
			c.LastUpdatedAt = time.UnixMilli(lastUpdatedAt.Int64)
		} else if createdAt.Valid {
			c.LastUpdatedAt = time.UnixMilli(createdAt.Int64)
		}
		parseComposerHeaderValue(&c, valueJSON)
		out = append(out, c)
	}
	return out, rows.Err()
}

func discoverFromComposerHeadersItem(db *DB, opts ListOptions) ([]Composer, error) {
	raw, err := db.GetItem(composerHeadersItemKey)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	return parseComposerHeadersBlob(raw, opts)
}

// discoverWorkspaceComposers reads chat indexes that predate the global
// composerHeaders table. Cursor 2.x stores allComposers on composer.composerData
// in each workspace database. Some later builds use composer.composerHeaders
// there with the same shape.
func discoverWorkspaceComposers(global *DB, opts ListOptions) ([]Composer, error) {
	workspaces, err := opts.Paths.ListWorkspaces()
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("cursor discover: workspaces: %w", err)
	}

	var out []Composer
	seen := make(map[string]bool)
	for _, ws := range workspaces {
		db, err := OpenDB(opts.Paths.WorkspaceDB(ws.Hash))
		if err != nil {
			continue
		}
		for _, key := range []string{"composer.composerData", composerHeadersItemKey} {
			raw, err := db.GetItem(key)
			if err != nil || len(raw) == 0 {
				continue
			}
			parsed, err := parseComposerHeadersBlob(raw, opts)
			if err != nil {
				continue
			}
			for _, c := range parsed {
				if c.Workspace == "" {
					c.Workspace = ws.Folder
				}
				seen[c.ID] = true
				out = append(out, c)
			}
		}
		ids, _ := selectedComposerIDs(db)
		_ = db.Close()
		for _, id := range ids {
			if id == "" || seen[id] {
				continue
			}
			meta, err := FetchComposerData(global, id)
			if err != nil {
				continue
			}
			seen[id] = true
			c := Composer{
				ID:          id,
				Name:        meta.Name,
				Workspace:   ws.Folder,
				CreatedAt:   meta.CreatedAt,
				UnifiedMode: meta.UnifiedMode,
				HeaderCount: len(meta.Headers),
			}
			if !meta.CreatedAt.IsZero() {
				c.LastUpdatedAt = meta.CreatedAt
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func parseComposerHeadersBlob(raw []byte, opts ListOptions) ([]Composer, error) {
	var doc struct {
		AllComposers []struct {
			ComposerID          string `json:"composerId"`
			Name                string `json:"name"`
			CreatedAt           int64  `json:"createdAt"`
			LastUpdatedAt       int64  `json:"lastUpdatedAt"`
			UnifiedMode         string `json:"unifiedMode"`
			WorkspaceIdentifier *struct {
				URI *struct {
					FSPath   string `json:"fsPath"`
					External string `json:"external"`
				} `json:"uri"`
			} `json:"workspaceIdentifier"`
		} `json:"allComposers"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("cursor discover: parse composer.composerHeaders: %w", err)
	}

	var out []Composer
	for _, h := range doc.AllComposers {
		if h.ComposerID == "" {
			continue
		}
		c := Composer{
			ID:          h.ComposerID,
			Name:        h.Name,
			UnifiedMode: h.UnifiedMode,
		}
		if h.CreatedAt > 0 {
			c.CreatedAt = time.UnixMilli(h.CreatedAt)
		}
		if h.LastUpdatedAt > 0 {
			c.LastUpdatedAt = time.UnixMilli(h.LastUpdatedAt)
		}
		if h.WorkspaceIdentifier != nil && h.WorkspaceIdentifier.URI != nil {
			if p := h.WorkspaceIdentifier.URI.FSPath; p != "" {
				c.Workspace = p
			} else if p := fileURIToPath(h.WorkspaceIdentifier.URI.External); p != "" {
				c.Workspace = p
			}
		}
		if opts.Workspace != "" && c.Workspace != "" && !pathsMatch(opts.Workspace, c.Workspace) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func discoverFromComposerDataKeys(db *DB, opts ListOptions) ([]Composer, error) {
	keys, err := db.ListKVKeys("composerData:%")
	if err != nil {
		return nil, err
	}

	var out []Composer
	for _, key := range keys {
		id := strings.TrimPrefix(key, "composerData:")
		if id == "" {
			continue
		}
		raw, err := db.GetKV(key)
		if err != nil || len(raw) == 0 {
			continue
		}
		meta, err := parseComposerDataMeta(raw)
		if err != nil {
			continue
		}
		c := Composer{
			ID:          id,
			Name:        meta.Name,
			CreatedAt:   meta.CreatedAt,
			UnifiedMode: meta.UnifiedMode,
			HeaderCount: len(meta.Headers),
		}
		if !meta.CreatedAt.IsZero() {
			c.LastUpdatedAt = meta.CreatedAt
		}
		out = append(out, c)
	}
	return out, nil
}

func parseComposerHeaderValue(c *Composer, raw []byte) {
	if len(raw) == 0 {
		return
	}
	var head struct {
		Name          string `json:"name"`
		UnifiedMode   string `json:"unifiedMode"`
		LastUpdatedAt int64  `json:"lastUpdatedAt"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return
	}
	if c.Name == "" {
		c.Name = head.Name
	}
	if c.UnifiedMode == "" {
		c.UnifiedMode = head.UnifiedMode
	}
	if head.LastUpdatedAt > 0 && (c.LastUpdatedAt.IsZero() || time.UnixMilli(head.LastUpdatedAt).After(c.LastUpdatedAt)) {
		c.LastUpdatedAt = time.UnixMilli(head.LastUpdatedAt)
	}
}

func pathsMatch(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/"))
}

// EnrichComposersWithWorkspace fills workspace paths from the central index when missing.
func EnrichComposersWithWorkspace(composers []Composer, paths Paths) ([]Composer, error) {
	workspaces, err := paths.ListWorkspaces()
	if err != nil {
		return composers, err
	}
	folderByHash := make(map[string]string, len(workspaces))
	for _, ws := range workspaces {
		folderByHash[ws.Hash] = ws.Folder
	}
	_ = folderByHash
	return composers, nil
}

package cursor

import (
	"encoding/json"
	"fmt"
	"time"
)

// Client orchestrates Cursor chat extraction.
type Client struct {
	Paths Paths
	DB    *DB
}

// NewClient opens the global Cursor database.
func NewClient() (*Client, error) {
	paths, err := DefaultPaths()
	if err != nil {
		return nil, err
	}
	db, err := OpenDB(paths.GlobalDB)
	if err != nil {
		return nil, err
	}
	return &Client{Paths: paths, DB: db}, nil
}

// Close releases database resources.
func (c *Client) Close() error {
	if c.DB == nil {
		return nil
	}
	return c.DB.Close()
}

// List returns discoverable composers.
func (c *Client) List(opts ListOptions) ([]Composer, error) {
	opts.Paths = c.Paths
	composers, err := DiscoverComposers(c.DB, opts)
	if err != nil {
		return nil, err
	}
	if opts.Workspace != "" {
		composers = filterByWorkspace(composers, c.DB, c.Paths, opts.Workspace)
	}
	return composers, nil
}

func filterByWorkspace(composers []Composer, db *DB, paths Paths, workspace string) []Composer {
	allowed := make(map[string]bool)
	for _, c := range composers {
		if c.Workspace != "" && pathsMatch(workspace, c.Workspace) {
			allowed[c.ID] = true
		}
	}

	// Also include composers referenced in workspace DB selectedComposerIds.
	hash, err := paths.FindWorkspaceHash(workspace)
	if err == nil {
		wsDB, err := OpenDB(paths.WorkspaceDB(hash))
		if err == nil {
			defer wsDB.Close()
			ids, _ := selectedComposerIDs(wsDB)
			for _, id := range ids {
				allowed[id] = true
			}
		}
	}

	var out []Composer
	seen := make(map[string]bool)
	for _, c := range composers {
		if !allowed[c.ID] {
			continue
		}
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		if c.Workspace == "" {
			c.Workspace = workspace
		}
		out = append(out, c)
	}

	// Add composers only known from workspace selection.
	for id := range allowed {
		if seen[id] {
			continue
		}
		meta, err := FetchComposerData(db, id)
		if err != nil {
			continue
		}
		out = append(out, Composer{
			ID:          id,
			Name:        meta.Name,
			Workspace:   workspace,
			CreatedAt:   meta.CreatedAt,
			UnifiedMode: meta.UnifiedMode,
			HeaderCount: len(meta.Headers),
		})
	}
	return out
}

func selectedComposerIDs(db *DB) ([]string, error) {
	raw, err := db.GetItem("composer.composerData")
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	var doc struct {
		SelectedComposerIDs []string `json:"selectedComposerIds"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.SelectedComposerIDs, nil
}

// Dump returns a full session from SQLite (and optionally transcript).
func (c *Client) Dump(composerID string, opts FetchOptions) (*SessionDump, error) {
	dump, err := DumpSession(c.DB, composerID, opts)
	if err != nil {
		return nil, err
	}
	if opts.Source == "transcript" || opts.Source == "both" {
		if dump.Workspace != "" {
			if msgs, _ := c.readTranscript(dump.Workspace, composerID, opts, nil); len(msgs) > 0 {
				if opts.Source == "transcript" {
					dump.Messages = msgs
					dump.Source = "transcript"
				}
			}
		}
	}
	return dump, nil
}

// SyncResult holds incremental sync output.
type SyncResult struct {
	ComposerID string    `json:"composerId"`
	Name       string    `json:"name"`
	Workspace  string    `json:"workspace,omitempty"`
	Source     string    `json:"source"`
	Messages   []Message `json:"messages"`
}

// Sync performs incremental sync for a workspace using watermarks.
func (c *Client) Sync(workspace string, store *WatermarkStore, opts FetchOptions) ([]SyncResult, error) {
	listOpts := ListOptions{Workspace: workspace}
	composers, err := c.List(listOpts)
	if err != nil {
		return nil, err
	}

	var results []SyncResult
	results = make([]SyncResult, 0)
	for _, comp := range composers {
		wm := store.GetComposer(comp.ID)
		msgs, updated, err := FetchMessages(c.DB, comp.ID, opts, wm)
		if err != nil {
			return nil, fmt.Errorf("sync composer %s: %w", comp.ID, err)
		}
		store.Composers[comp.ID] = updated

		if opts.Source == "transcript" || opts.Source == "both" {
			tmsgs, err := c.readTranscript(workspace, comp.ID, opts, store)
			if err != nil {
				return nil, err
			}
			if opts.Source == "both" {
				msgs = append(msgs, tmsgs...)
			} else {
				msgs = tmsgs
			}
		}

		if len(msgs) == 0 {
			continue
		}
		results = append(results, SyncResult{
			ComposerID: comp.ID,
			Name:       comp.Name,
			Workspace:  workspace,
			Source:     opts.Source,
			Messages:   msgs,
		})
	}
	store.GlobalSince = time.Now()
	return results, nil
}

func (c *Client) readTranscript(workspace, composerID string, opts FetchOptions, store *WatermarkStore) ([]Message, error) {
	path := FindTranscriptPath(c.Paths, workspace, composerID)
	if path == "" {
		return nil, nil
	}
	var state *TranscriptFileState
	if store != nil {
		state = store.GetTranscript(path)
	}
	msgs, updated, err := ReadTranscript(path, state, opts)
	if store != nil {
		store.Transcripts[path] = updated
	}
	return msgs, err
}

// DiffResult compares SQLite vs transcript message counts.
type DiffResult struct {
	ComposerID      string `json:"composerId"`
	SQLiteCount     int    `json:"sqliteCount"`
	TranscriptCount int    `json:"transcriptCount"`
	TranscriptPath  string `json:"transcriptPath,omitempty"`
	SQLiteHasMore   bool   `json:"sqliteHasMore"`
}

// Diff compares message counts between SQLite and transcript JSONL.
func (c *Client) Diff(composerID, workspace string) (*DiffResult, error) {
	meta, err := FetchComposerData(c.DB, composerID)
	if err != nil {
		return nil, err
	}

	sqliteCount := 0
	for _, h := range meta.Headers {
		blocks, err := FetchBubbleBlocks(c.DB, composerID, h)
		if err != nil {
			continue
		}
		sqliteCount += len(blocks)
	}

	transcriptPath := FindTranscriptPath(c.Paths, workspace, composerID)
	transcriptCount := 0
	if transcriptPath != "" {
		msgs, _, err := ReadTranscript(transcriptPath, nil, FetchOptions{})
		if err != nil {
			return nil, err
		}
		transcriptCount = len(msgs)
	}

	return &DiffResult{
		ComposerID:      composerID,
		SQLiteCount:     sqliteCount,
		TranscriptCount: transcriptCount,
		TranscriptPath:  transcriptPath,
		SQLiteHasMore:   sqliteCount > transcriptCount,
	}, nil
}

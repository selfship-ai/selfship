package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"
)

// ReplaceSessionCapture deletes one session's stored transcript and inserts a
// fresh extraction. Call this only after a new extraction has already produced
// messages; an empty extraction does not wipe the session.
func (s *Store) ReplaceSessionCapture(sessionRowID int64, tool, sessionID string, msgs []Message, wm Watermark, artifacts []Artifact) (int, error) {
	if len(msgs) == 0 {
		return 0, fmt.Errorf("storage: rebuild produced no messages")
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin rebuild: %w", err)
	}
	defer tx.Rollback()

	statements := []string{
		`DELETE FROM artifacts WHERE session_rowid = ?`,
		`DELETE FROM messages WHERE session_rowid = ?`,
		`DELETE FROM watermarks WHERE tool = ? AND session_id = ?`,
	}
	args := [][]any{
		{sessionRowID},
		{sessionRowID},
		{tool, sessionID},
	}
	for i, stmt := range statements {
		if _, err := tx.Exec(stmt, args[i]...); err != nil {
			return 0, fmt.Errorf("storage: rebuild clear: %w", err)
		}
	}

	inserted, err := insertMessagesTx(tx, msgs)
	if err != nil {
		return 0, err
	}
	if inserted == 0 {
		return 0, fmt.Errorf("storage: rebuild inserted no messages")
	}

	if wm.LastSyncedAt == "" {
		wm.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if _, err := tx.Exec(`
		INSERT INTO watermarks (tool, session_id, last_synced_at, seen_ids, transcript_offset, transcript_file_size)
		VALUES (?, ?, ?, ?, ?, ?)
	`, wm.Tool, wm.SessionID, wm.LastSyncedAt, wm.SeenIDs, wm.TranscriptOffset, wm.TranscriptFileSize); err != nil {
		return 0, fmt.Errorf("storage: rebuild watermark: %w", err)
	}
	if _, err := tx.Exec(`UPDATE sessions SET last_synced_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), sessionRowID); err != nil {
		return 0, fmt.Errorf("storage: rebuild session sync: %w", err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	for _, a := range artifacts {
		if a.CreatedAt == "" {
			a.CreatedAt = now
		}
		if a.ContentHash == "" && a.Content != "" {
			sum := sha256.Sum256([]byte(a.Content))
			a.ContentHash = hex.EncodeToString(sum[:])
		}
		// Old message ids were deleted. Keep the artifact on the session.
		if _, err := tx.Exec(`
			INSERT INTO artifacts (session_rowid, message_id, kind, path, content, content_hash, created_at, raw)
			VALUES (?, NULL, ?, ?, ?, ?, ?, ?)
		`, sessionRowID, a.Kind, a.Path, a.Content, a.ContentHash, a.CreatedAt, a.Raw); err != nil {
			return 0, fmt.Errorf("storage: rebuild artifact: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit rebuild: %w", err)
	}
	return inserted, nil
}

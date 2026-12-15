package storage

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Session is a normalized chat session from any tool.
type Session struct {
	ID               int64
	Tool             string
	SessionID        string
	Workspace        string
	TranscriptPath   string
	Model            string
	Status           string
	ExtractionStatus string
	HumanID          string
	HookEvent        string
	GenerationID     string
	CommitSHA        string
	PRNumber         string
	Branch           string
	PhaseHint        string
	CreatedAt        string
	LastUpdatedAt    string
	IngestedAt       string
	LastSyncedAt     string
	RawMetadata      string
}

// Message is a normalized chat message from any tool.
type Message struct {
	ID              int64
	SessionRowID    int64
	Tool            string
	SessionID       string
	SourceMessageID string
	Seq             int
	Role            string
	Kind            string // user_text | assistant_text | thinking | tool_call | tool_result | system
	Text            string
	CreatedAt       string
	Source          string
	ToolName        string
	ToolCallID      string
	IsError         bool
	Raw             string
	Payload         string // canonical BlockPayload JSON; stored as SQLite JSONB
}

// Artifact is a typed artifact linked to a session/message.
type Artifact struct {
	ID           int64
	SessionRowID int64
	MessageID    int64
	Kind         string
	Path         string
	Content      string
	ContentHash  string
	CreatedAt    string
	Raw          string
}

// Watermark tracks incremental sync state per tool + session.
type Watermark struct {
	Tool               string
	SessionID          string
	LastSyncedAt       string
	SeenIDs            string
	TranscriptOffset   int
	TranscriptFileSize int64
}

// RawEvent is an append-only durable hook payload.
type RawEvent struct {
	ID               int64
	EventID          string
	Tool             string
	SessionID        string
	Payload          string
	PayloadHash      string
	Status           string
	QuarantineReason string
	ReceivedAt       string
	ProcessedAt      string
}

// UpsertSession inserts or updates a session row. Returns the row ID.
func (s *Store) UpsertSession(sess Session) (int64, error) {
	if sess.IngestedAt == "" {
		sess.IngestedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if sess.ExtractionStatus == "" {
		sess.ExtractionStatus = "ok"
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin upsert session: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(`
		INSERT INTO sessions (
			tool, session_id, workspace, transcript_path, model, status, extraction_status,
			human_id, hook_event, generation_id, commit_sha, pr_number, branch, phase_hint,
			created_at, last_updated_at, ingested_at, raw_metadata
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tool, session_id) DO UPDATE SET
			workspace = COALESCE(NULLIF(excluded.workspace, ''), sessions.workspace),
			transcript_path = COALESCE(NULLIF(excluded.transcript_path, ''), sessions.transcript_path),
			model = COALESCE(NULLIF(excluded.model, ''), sessions.model),
			status = excluded.status,
			human_id = COALESCE(NULLIF(excluded.human_id, ''), sessions.human_id),
			hook_event = COALESCE(NULLIF(excluded.hook_event, ''), sessions.hook_event),
			generation_id = COALESCE(NULLIF(excluded.generation_id, ''), sessions.generation_id),
			commit_sha = COALESCE(NULLIF(excluded.commit_sha, ''), sessions.commit_sha),
			pr_number = COALESCE(NULLIF(excluded.pr_number, ''), sessions.pr_number),
			branch = COALESCE(NULLIF(excluded.branch, ''), sessions.branch),
			phase_hint = COALESCE(NULLIF(excluded.phase_hint, ''), sessions.phase_hint),
			created_at = COALESCE(NULLIF(excluded.created_at, ''), sessions.created_at),
			last_updated_at = COALESCE(NULLIF(excluded.last_updated_at, ''), sessions.last_updated_at),
			raw_metadata = COALESCE(NULLIF(excluded.raw_metadata, ''), sessions.raw_metadata)
	`,
		sess.Tool, sess.SessionID, sess.Workspace, sess.TranscriptPath,
		sess.Model, sess.Status, sess.ExtractionStatus,
		sess.HumanID, sess.HookEvent, sess.GenerationID, sess.CommitSHA, sess.PRNumber, sess.Branch, sess.PhaseHint,
		sess.CreatedAt, sess.LastUpdatedAt, sess.IngestedAt, sess.RawMetadata,
	)
	if err != nil {
		return 0, fmt.Errorf("storage: upsert session: %w", err)
	}

	// AUTOINCREMENT burns an id on conflict, and LastInsertId returns that unused
	// value. Resolve the row that actually exists.
	var rowid int64
	err = tx.QueryRow(`SELECT id FROM sessions WHERE tool = ? AND session_id = ?`, sess.Tool, sess.SessionID).Scan(&rowid)
	if err != nil {
		return 0, fmt.Errorf("storage: get session rowid: %w", err)
	}
	// Telemetry can arrive before the hook or bridge stores the session.
	if s.telemetryReady {
		if err := claimPendingTelemetry(tx, sess.Tool, sess.SessionID); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit upsert session: %w", err)
	}
	return rowid, nil
}

// GetSession retrieves a session by tool + session_id.
func (s *Store) GetSession(tool, sessionID string) (*Session, error) {
	var sess Session
	err := s.db.QueryRow(`
		SELECT id, tool, session_id, COALESCE(workspace,''), COALESCE(transcript_path,''), COALESCE(model,''),
			COALESCE(status,''), COALESCE(extraction_status,'ok'), COALESCE(human_id,''), COALESCE(hook_event,''),
			COALESCE(generation_id,''), COALESCE(commit_sha,''), COALESCE(pr_number,''), COALESCE(branch,''),
			COALESCE(phase_hint,''), COALESCE(created_at,''), COALESCE(last_updated_at,''), ingested_at,
			COALESCE(last_synced_at,''), COALESCE(raw_metadata,'')
		FROM sessions WHERE tool = ? AND session_id = ?
	`, tool, sessionID).Scan(
		&sess.ID, &sess.Tool, &sess.SessionID, &sess.Workspace, &sess.TranscriptPath,
		&sess.Model, &sess.Status, &sess.ExtractionStatus, &sess.HumanID, &sess.HookEvent,
		&sess.GenerationID, &sess.CommitSHA, &sess.PRNumber, &sess.Branch, &sess.PhaseHint,
		&sess.CreatedAt, &sess.LastUpdatedAt, &sess.IngestedAt, &sess.LastSyncedAt, &sess.RawMetadata,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get session: %w", err)
	}
	return &sess, nil
}

// GetSessionByID retrieves a session by row id.
func (s *Store) GetSessionByID(id int64) (*Session, error) {
	var sess Session
	err := s.db.QueryRow(`
		SELECT id, tool, session_id, COALESCE(workspace,''), COALESCE(transcript_path,''), COALESCE(model,''),
			COALESCE(status,''), COALESCE(extraction_status,'ok'), COALESCE(human_id,''), COALESCE(hook_event,''),
			COALESCE(generation_id,''), COALESCE(commit_sha,''), COALESCE(pr_number,''), COALESCE(branch,''),
			COALESCE(phase_hint,''), COALESCE(created_at,''), COALESCE(last_updated_at,''), ingested_at,
			COALESCE(last_synced_at,''), COALESCE(raw_metadata,'')
		FROM sessions WHERE id = ?
	`, id).Scan(
		&sess.ID, &sess.Tool, &sess.SessionID, &sess.Workspace, &sess.TranscriptPath,
		&sess.Model, &sess.Status, &sess.ExtractionStatus, &sess.HumanID, &sess.HookEvent,
		&sess.GenerationID, &sess.CommitSHA, &sess.PRNumber, &sess.Branch, &sess.PhaseHint,
		&sess.CreatedAt, &sess.LastUpdatedAt, &sess.IngestedAt, &sess.LastSyncedAt, &sess.RawMetadata,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get session by id: %w", err)
	}
	return &sess, nil
}

// ListSessions returns sessions ordered by last activity.
func (s *Store) ListSessions(limit int) ([]Session, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.Query(`
		SELECT id, tool, session_id, COALESCE(workspace,''), COALESCE(transcript_path,''), COALESCE(model,''),
			COALESCE(status,''), COALESCE(extraction_status,'ok'), COALESCE(human_id,''), COALESCE(hook_event,''),
			COALESCE(generation_id,''), COALESCE(commit_sha,''), COALESCE(pr_number,''), COALESCE(branch,''),
			COALESCE(phase_hint,''), COALESCE(created_at,''), COALESCE(last_updated_at,''), ingested_at,
			COALESCE(last_synced_at,''), COALESCE(raw_metadata,'')
		FROM sessions
		ORDER BY COALESCE(last_updated_at, ingested_at) DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list sessions: %w", err)
	}
	defer rows.Close()

	var out []Session
	for rows.Next() {
		var sess Session
		if err := rows.Scan(
			&sess.ID, &sess.Tool, &sess.SessionID, &sess.Workspace, &sess.TranscriptPath,
			&sess.Model, &sess.Status, &sess.ExtractionStatus, &sess.HumanID, &sess.HookEvent,
			&sess.GenerationID, &sess.CommitSHA, &sess.PRNumber, &sess.Branch, &sess.PhaseHint,
			&sess.CreatedAt, &sess.LastUpdatedAt, &sess.IngestedAt, &sess.LastSyncedAt, &sess.RawMetadata,
		); err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// NextMessageSeq returns the next sequence number for a session.
func (s *Store) NextMessageSeq(sessionRowID int64) (int, error) {
	var max sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(seq) FROM messages WHERE session_rowid = ?`, sessionRowID).Scan(&max)
	if err != nil {
		return 0, err
	}
	if !max.Valid {
		return 1, nil
	}
	return int(max.Int64) + 1, nil
}

// InsertMessages inserts messages, ignoring duplicates. Returns rows actually inserted.
func (s *Store) InsertMessages(msgs []Message) (int, error) {
	if len(msgs) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin: %w", err)
	}
	defer tx.Rollback()

	count, err := insertMessagesTx(tx, msgs)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit: %w", err)
	}
	return count, nil
}

func insertMessagesTx(tx *sql.Tx, msgs []Message) (int, error) {
	count := 0
	for _, m := range msgs {
		if m.SourceMessageID == "" {
			m.SourceMessageID = FallbackSourceMessageID(m)
		}
		m.ensureCanonical()
		isErr := 0
		if m.IsError {
			isErr = 1
		}
		res, err := tx.Exec(`
			INSERT OR IGNORE INTO messages (
				session_rowid, tool, session_id, source_message_id, seq, role, kind, text,
				created_at, source, tool_name, tool_call_id, is_error, raw, payload
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, jsonb(?))
		`, m.SessionRowID, m.Tool, m.SessionID, m.SourceMessageID, m.Seq, m.Role, m.Kind, m.Text, m.CreatedAt, m.Source, m.ToolName, m.ToolCallID, isErr, m.Raw, m.Payload)
		if err != nil {
			return count, fmt.Errorf("storage: insert message: %w", err)
		}
		n, _ := res.RowsAffected()
		count += int(n)
	}
	return count, nil
}

// CommitExtraction atomically persists messages, watermark, and session sync timestamp.
func (s *Store) CommitExtraction(sessionRowID int64, msgs []Message, wm Watermark) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin extraction: %w", err)
	}
	defer tx.Rollback()

	inserted, err := insertMessagesTx(tx, msgs)
	if err != nil {
		return 0, err
	}

	if wm.LastSyncedAt == "" {
		wm.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if _, err := tx.Exec(`
		INSERT INTO watermarks (tool, session_id, last_synced_at, seen_ids, transcript_offset, transcript_file_size)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tool, session_id) DO UPDATE SET
			last_synced_at = excluded.last_synced_at,
			seen_ids = excluded.seen_ids,
			transcript_offset = excluded.transcript_offset,
			transcript_file_size = excluded.transcript_file_size
	`, wm.Tool, wm.SessionID, wm.LastSyncedAt, wm.SeenIDs, wm.TranscriptOffset, wm.TranscriptFileSize); err != nil {
		return 0, fmt.Errorf("storage: upsert watermark: %w", err)
	}

	if _, err := tx.Exec(`UPDATE sessions SET last_synced_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), sessionRowID); err != nil {
		return 0, fmt.Errorf("storage: update session sync: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit extraction: %w", err)
	}
	return inserted, nil
}

// ListMessagesBySession returns messages ordered by seq then created_at.
func (s *Store) ListMessagesBySession(sessionRowID int64) ([]Message, error) {
	rows, err := s.db.Query(`
		SELECT id, session_rowid, tool, session_id, source_message_id, seq, role, COALESCE(kind,''),
			COALESCE(text,''), COALESCE(created_at,''), source, COALESCE(tool_name,''),
			COALESCE(tool_call_id,''), COALESCE(is_error,0), COALESCE(raw,''),
			COALESCE(json(payload), '')
		FROM messages WHERE session_rowid = ?
		ORDER BY seq ASC, id ASC
	`, sessionRowID)
	if err != nil {
		return nil, fmt.Errorf("storage: list messages: %w", err)
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		var isErr int
		if err := rows.Scan(&m.ID, &m.SessionRowID, &m.Tool, &m.SessionID, &m.SourceMessageID, &m.Seq,
			&m.Role, &m.Kind, &m.Text, &m.CreatedAt, &m.Source, &m.ToolName, &m.ToolCallID, &isErr, &m.Raw, &m.Payload); err != nil {
			return nil, err
		}
		m.IsError = isErr != 0
		out = append(out, m)
	}
	return out, rows.Err()
}

// MessageWindow returns messages around a center message id.
func (s *Store) MessageWindow(sessionRowID, centerMsgID int64, before, after int) ([]Message, error) {
	msgs, err := s.ListMessagesBySession(sessionRowID)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, m := range msgs {
		if m.ID == centerMsgID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil
	}
	start := idx - before
	if start < 0 {
		start = 0
	}
	end := idx + after + 1
	if end > len(msgs) {
		end = len(msgs)
	}
	return msgs[start:end], nil
}

// InsertArtifact stores a typed artifact.
func (s *Store) InsertArtifact(a Artifact) (int64, error) {
	if a.CreatedAt == "" {
		a.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if a.ContentHash == "" && a.Content != "" {
		sum := sha256.Sum256([]byte(a.Content))
		a.ContentHash = hex.EncodeToString(sum[:])
	}
	res, err := s.db.Exec(`
		INSERT INTO artifacts (session_rowid, message_id, kind, path, content, content_hash, created_at, raw)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, a.SessionRowID, nullInt64(a.MessageID), a.Kind, a.Path, a.Content, a.ContentHash, a.CreatedAt, a.Raw)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertRawEvent stores a durable raw hook event. Returns false if duplicate event_id.
func (s *Store) InsertRawEvent(ev RawEvent) (bool, error) {
	if ev.ReceivedAt == "" {
		ev.ReceivedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if ev.Status == "" {
		ev.Status = "accepted"
	}
	res, err := s.db.Exec(`
		INSERT OR IGNORE INTO raw_events (event_id, tool, session_id, payload, payload_hash, status, quarantine_reason, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, ev.EventID, ev.Tool, ev.SessionID, ev.Payload, ev.PayloadHash, ev.Status, ev.QuarantineReason, ev.ReceivedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ListStaleAcceptedRawEvents returns hook payloads still waiting to be ingested
// whose next retry, if one was scheduled, is due.
func (s *Store) ListStaleAcceptedRawEvents(olderThan time.Time, limit int) ([]RawEvent, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`
		SELECT event_id, tool, COALESCE(session_id,''), payload
		FROM raw_events
		WHERE status = 'accepted' AND received_at <= ?
		  AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
		ORDER BY id ASC
		LIMIT ?
	`, olderThan.UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339), limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list accepted events: %w", err)
	}
	defer rows.Close()
	var out []RawEvent
	for rows.Next() {
		var ev RawEvent
		if err := rows.Scan(&ev.EventID, &ev.Tool, &ev.SessionID, &ev.Payload); err != nil {
			return nil, err
		}
		ev.Status = "accepted"
		out = append(out, ev)
	}
	return out, rows.Err()
}

// MarkRawEventProcessed marks a raw event as processed.
func (s *Store) MarkRawEventProcessed(eventID string) error {
	_, err := s.db.Exec(`UPDATE raw_events SET status = 'processed', processed_at = ? WHERE event_id = ?`,
		time.Now().UTC().Format(time.RFC3339), eventID)
	return err
}

// RecordRawEventFailure counts a failed ingest of an accepted event. The next
// attempt waits base * 2^(failures-1). After maxRetries retries have also
// failed, the event is quarantined. It reports the failure count and whether
// the event was quarantined.
func (s *Store) RecordRawEventFailure(eventID, lastErr string, maxRetries int, base time.Duration) (int, bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var attempts int
	err = tx.QueryRow(`SELECT attempts FROM raw_events WHERE event_id = ? AND status = 'accepted'`, eventID).Scan(&attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("storage: read raw event attempts: %w", err)
	}
	attempts++
	if attempts > maxRetries {
		_, err = tx.Exec(`UPDATE raw_events SET attempts = ?, last_error = ?, next_attempt_at = NULL,
			status = 'quarantined', quarantine_reason = 'retry limit' WHERE event_id = ?`,
			attempts, lastErr, eventID)
	} else {
		next := time.Now().Add(base << (attempts - 1)).UTC().Format(time.RFC3339)
		_, err = tx.Exec(`UPDATE raw_events SET attempts = ?, last_error = ?, next_attempt_at = ? WHERE event_id = ?`,
			attempts, lastErr, next, eventID)
	}
	if err != nil {
		return 0, false, fmt.Errorf("storage: record raw event failure: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return attempts, attempts > maxRetries, nil
}

// QuarantineRawEvent marks a raw event as quarantined.
func (s *Store) QuarantineRawEvent(eventID, reason string) error {
	_, err := s.db.Exec(`UPDATE raw_events SET status = 'quarantined', quarantine_reason = ? WHERE event_id = ?`,
		reason, eventID)
	return err
}

// GetWatermark retrieves the watermark for a tool + session. Returns nil if none.
func (s *Store) GetWatermark(tool, sessionID string) (*Watermark, error) {
	var wm Watermark
	err := s.db.QueryRow(`
		SELECT tool, session_id, last_synced_at, COALESCE(seen_ids,''), transcript_offset, transcript_file_size
		FROM watermarks WHERE tool = ? AND session_id = ?
	`, tool, sessionID).Scan(&wm.Tool, &wm.SessionID, &wm.LastSyncedAt, &wm.SeenIDs, &wm.TranscriptOffset, &wm.TranscriptFileSize)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get watermark: %w", err)
	}
	return &wm, nil
}

// UpsertWatermark inserts or updates a watermark.
func (s *Store) UpsertWatermark(wm Watermark) error {
	if wm.LastSyncedAt == "" {
		wm.LastSyncedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.Exec(`
		INSERT INTO watermarks (tool, session_id, last_synced_at, seen_ids, transcript_offset, transcript_file_size)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tool, session_id) DO UPDATE SET
			last_synced_at = excluded.last_synced_at,
			seen_ids = excluded.seen_ids,
			transcript_offset = excluded.transcript_offset,
			transcript_file_size = excluded.transcript_file_size
	`, wm.Tool, wm.SessionID, wm.LastSyncedAt, wm.SeenIDs, wm.TranscriptOffset, wm.TranscriptFileSize)
	if err != nil {
		return fmt.Errorf("storage: upsert watermark: %w", err)
	}
	return nil
}

// UpdateSessionSync updates the last_synced_at timestamp for a session.
func (s *Store) UpdateSessionSync(rowid int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET last_synced_at = ? WHERE id = ?`,
		time.Now().UTC().Format(time.RFC3339), rowid)
	return err
}

// SessionOriginCloud marks a session posted from another machine.
const SessionOriginCloud = "cloud"

// MarkSessionCloud records that a session came in through cloud ingest.
func (s *Store) MarkSessionCloud(rowid int64) error {
	_, err := s.db.Exec(`UPDATE sessions SET origin = ? WHERE id = ?`, SessionOriginCloud, rowid)
	if err != nil {
		return fmt.Errorf("storage: mark session cloud: %w", err)
	}
	return nil
}

// IsSessionCloud reports whether a session was posted from another machine.
func (s *Store) IsSessionCloud(rowid int64) (bool, error) {
	var cloud bool
	err := s.db.QueryRow(`SELECT origin = ? OR remote_session_id <> '' FROM sessions WHERE id = ?`,
		SessionOriginCloud, rowid).Scan(&cloud)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("storage: session origin: %w", err)
	}
	return cloud, nil
}

// UpdateExtractionStatus sets sessions.extraction_status.
func (s *Store) UpdateExtractionStatus(rowid int64, status string) error {
	_, err := s.db.Exec(`UPDATE sessions SET extraction_status = ? WHERE id = ?`, status, rowid)
	return err
}

// SessionCount returns the total number of ingested sessions.
func (s *Store) SessionCount() (int, error) {
	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&count)
	return count, err
}

// FallbackSourceMessageID builds a deterministic ID when the source lacks a native message id.
func FallbackSourceMessageID(m Message) string {
	h := sha256.Sum256([]byte(strings.Join([]string{
		m.Tool, m.SessionID, m.Role, m.CreatedAt, m.Text, fmt.Sprintf("%d", m.Seq),
	}, "\x00")))
	return "hash:" + hex.EncodeToString(h[:16])
}

// EventIDFromPayload builds a stable event id from tool + payload bytes.
func EventIDFromPayload(tool string, payload []byte) string {
	h := sha256.Sum256(append([]byte(tool+"\x00"), payload...))
	return hex.EncodeToString(h[:])
}

// PayloadHash returns a sha256 hex digest of payload.
func PayloadHash(payload []byte) string {
	h := sha256.Sum256(payload)
	return hex.EncodeToString(h[:])
}

// SeenIDs is a helper to decode the seen_ids JSON array.
func SeenIDs(raw string) []string {
	if raw == "" {
		return nil
	}
	var ids []string
	_ = json.Unmarshal([]byte(raw), &ids)
	return ids
}

// EncodeSeenIDs is a helper to encode a slice to JSON.
func EncodeSeenIDs(ids []string) string {
	b, _ := json.Marshal(ids)
	return string(b)
}

func nullInt64(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

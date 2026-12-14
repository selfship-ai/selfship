package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// SkillProposal is a skill a person can edit, accept, or ignore.
type SkillProposal struct {
	Key      string
	Title    string
	Body     string
	Evidence string
	Status   string
	Edited   bool
	// Succeeded and Corrected count the steps of the cited sessions that the
	// person approved or corrected, as of the last pass that wrote the row.
	Succeeded int
	Corrected int
	// Verdict is keep or edit when the proposal was checked against its
	// sessions; VerdictReason says why. Both are empty for older rows.
	Verdict       string
	VerdictReason string
	// Sessions are the "<tool> <session_id>" refs the proposal cites, as
	// of the last pass that wrote the row. Empty for rows written before
	// they were stored.
	Sessions  []string
	CreatedAt string
	UpdatedAt string
}

// SkillRun is the single scheduler row.
type SkillRun struct {
	Requested     bool
	Cursor        int64
	Status        string
	Error         string
	LastSuccess   time.Time
	NextAttempt   time.Time
	Armed         time.Time
	ResumeTool    string
	ResumeSession string
	SnapshotID    int64
	Mode          string
	// RequestSeq increases every time discovery is requested. A pass records
	// the value it started with and leaves the flag set when a newer request arrives.
	RequestSeq int64
	// StartedAt is when the last pass began calling the model. FinishedAt is
	// when a pass last wrote Status. A pass is running while StartedAt is later.
	StartedAt  time.Time
	FinishedAt time.Time
}

// SpokenRow is one message the skill pass may read. The tool fields are set
// only by ActivityForSkills, on tool_call and tool_result rows.
type SpokenRow struct {
	ID        int64
	Tool      string
	SessionID string
	Kind      string
	Text      string
	Seq       int
	CreatedAt string

	ToolName   string
	ToolCallID string
	IsError    bool
	// Input is a tool call's payload input as JSON, cut to activityInputBytes.
	Input string
	// ExitCode is a tool result's exit code field (exitCode, exit_code, or
	// metadata.exit_code in its output), or empty.
	ExitCode string
}

const (
	// activityInputBytes caps a tool call's input. Commands and paths come
	// first in every agent's input; file contents after them are not needed.
	activityInputBytes = 4096
	// activityResultBytes caps a tool result's text. Only the head is read,
	// for an "Exit code N" line.
	activityResultBytes = 400
)

// SkillQuery selects spoken turns for one pass.
type SkillQuery struct {
	SnapshotID   int64
	AfterTool    string
	AfterSession string
	ChangedOnly  bool
	AfterID      int64
	Limit        int
}

// SkillPage is a page of spoken turns plus a digest of older sessions.
type SkillPage struct {
	Rows     []SpokenRow
	Digest   []SpokenRow
	Sessions int
	Snapshot int64
}

func (s *Store) SkillRun() (SkillRun, error) {
	var run SkillRun
	var requested int
	var lastSuccess, nextAttempt, armed, started, finished string
	err := s.db.QueryRow(`
		SELECT requested, cursor_message_id, status, error, last_success_at, next_attempt_at,
		       armed_at, resume_tool, resume_session, snapshot_id, mode, request_seq,
		       started_at, finished_at
		FROM skill_runs WHERE id = 1
	`).Scan(&requested, &run.Cursor, &run.Status, &run.Error, &lastSuccess, &nextAttempt,
		&armed, &run.ResumeTool, &run.ResumeSession, &run.SnapshotID, &run.Mode, &run.RequestSeq,
		&started, &finished)
	if err != nil {
		return SkillRun{}, fmt.Errorf("storage: skill run: %w", err)
	}
	run.Requested = requested != 0
	run.LastSuccess = parseSkillTime(lastSuccess)
	run.NextAttempt = parseSkillTime(nextAttempt)
	run.Armed = parseSkillTime(armed)
	run.StartedAt = parseSkillTime(started)
	run.FinishedAt = parseSkillTime(finished)
	return run, nil
}

// MarkSkillRunStarted records that a pass is calling the model. It leaves
// status and error alone, so the page can still show the previous result.
func (s *Store) MarkSkillRunStarted(at time.Time) error {
	if _, err := s.db.Exec(`UPDATE skill_runs SET started_at = ? WHERE id = 1`, formatSkillTime(at)); err != nil {
		return fmt.Errorf("storage: mark skill run started: %w", err)
	}
	return nil
}

// SkillsJudgedVersion is the discovery prompt version that last reviewed the
// open proposals. Empty means they have never been reviewed.
func (s *Store) SkillsJudgedVersion() (string, error) {
	var v string
	if err := s.db.QueryRow(`SELECT judged_version FROM skill_runs WHERE id = 1`).Scan(&v); err != nil {
		return "", fmt.Errorf("storage: skill judged version: %w", err)
	}
	return v, nil
}

// SetSkillsJudgedVersion records that the open proposals were reviewed by version.
func (s *Store) SetSkillsJudgedVersion(version string) error {
	if _, err := s.db.Exec(`UPDATE skill_runs SET judged_version = ? WHERE id = 1`, version); err != nil {
		return fmt.Errorf("storage: set skill judged version: %w", err)
	}
	return nil
}

// DeleteOpenSkills removes proposals the person has not accepted, ignored, or
// edited. Keys that are decided or edited are left alone.
func (s *Store) DeleteOpenSkills(keys []string) (int, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin skill delete: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	n := 0
	for _, key := range keys {
		res, err := tx.Exec(`DELETE FROM skill_proposals WHERE key = ? AND status = 'proposed' AND edited = 0`, key)
		if err != nil {
			return 0, fmt.Errorf("storage: delete skill %s: %w", key, err)
		}
		c, _ := res.RowsAffected()
		n += int(c)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit skill delete: %w", err)
	}
	return n, nil
}

// RequestSkillDiscovery asks the daemon to look at chats on its next pass.
func (s *Store) RequestSkillDiscovery() error {
	_, err := s.db.Exec(`
		UPDATE skill_runs
		SET requested = 1, request_seq = request_seq + 1, next_attempt_at = ''
		WHERE id = 1
	`)
	if err != nil {
		return fmt.Errorf("storage: request skill discovery: %w", err)
	}
	return nil
}

// SaveSkillRun writes the scheduler row. seenSeq is the request_seq this pass
// loaded. A request that arrived during the pass has a newer seq, stays set,
// and is not held for this pass's retry delay.
func (s *Store) SaveSkillRun(run SkillRun, seenSeq int64) error {
	requested := 0
	if run.Requested {
		requested = 1
	}
	_, err := s.db.Exec(`
		UPDATE skill_runs SET
			requested = CASE WHEN request_seq = ? THEN ? ELSE 1 END,
			cursor_message_id = ?, status = ?, error = ?,
			last_success_at = ?,
			next_attempt_at = CASE WHEN request_seq = ? THEN ? ELSE '' END,
			armed_at = ?,
			resume_tool = ?, resume_session = ?, snapshot_id = ?, mode = ?,
			finished_at = ?
		WHERE id = 1
	`, seenSeq, requested, run.Cursor, run.Status, run.Error,
		formatSkillTime(run.LastSuccess), seenSeq, formatSkillTime(run.NextAttempt), formatSkillTime(run.Armed),
		run.ResumeTool, run.ResumeSession, run.SnapshotID, run.Mode, formatSkillTime(run.FinishedAt))
	if err != nil {
		return fmt.Errorf("storage: save skill run: %w", err)
	}
	return nil
}

func (s *Store) ListSkillProposals() ([]SkillProposal, error) {
	rows, err := s.db.Query(`
		SELECT key, title, body, evidence, status, edited, succeeded_steps, corrected_steps, verdict, verdict_reason, sessions, created_at, updated_at
		FROM skill_proposals
		ORDER BY CASE status WHEN 'proposed' THEN 0 WHEN 'accepted' THEN 1 ELSE 2 END, updated_at DESC, key
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list skill proposals: %w", err)
	}
	defer rows.Close()
	var out []SkillProposal
	for rows.Next() {
		var p SkillProposal
		var edited int
		var sessions string
		if err := rows.Scan(&p.Key, &p.Title, &p.Body, &p.Evidence, &p.Status, &edited, &p.Succeeded, &p.Corrected, &p.Verdict, &p.VerdictReason, &sessions, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan skill proposal: %w", err)
		}
		p.Sessions = decodeSessions(sessions)
		p.Edited = edited != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) SkillProposal(key string) (SkillProposal, bool, error) {
	var p SkillProposal
	var edited int
	var sessions string
	err := s.db.QueryRow(`
		SELECT key, title, body, evidence, status, edited, succeeded_steps, corrected_steps, verdict, verdict_reason, sessions, created_at, updated_at
		FROM skill_proposals WHERE key = ?
	`, key).Scan(&p.Key, &p.Title, &p.Body, &p.Evidence, &p.Status, &edited, &p.Succeeded, &p.Corrected, &p.Verdict, &p.VerdictReason, &sessions, &p.CreatedAt, &p.UpdatedAt)
	if err == sql.ErrNoRows {
		return SkillProposal{}, false, nil
	}
	if err != nil {
		return SkillProposal{}, false, fmt.Errorf("storage: skill proposal: %w", err)
	}
	p.Edited = edited != 0
	p.Sessions = decodeSessions(sessions)
	return p, true, nil
}

// UpsertProposedSkills writes model output. A row the person has accepted,
// ignored, or edited is left as it is. An empty Verdict keeps the stored
// verdict and reason, and empty Sessions keep the stored sessions.
func (s *Store) UpsertProposedSkills(items []SkillProposal) error {
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("storage: begin skill upsert: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, item := range items {
		refs := encodeSessions(item.Sessions)
		res, err := tx.Exec(`
			UPDATE skill_proposals
			SET title = ?, body = ?, evidence = ?, succeeded_steps = ?, corrected_steps = ?,
			    verdict = CASE WHEN ? != '' THEN ? ELSE verdict END,
			    verdict_reason = CASE WHEN ? != '' THEN ? ELSE verdict_reason END,
			    sessions = CASE WHEN ? != '[]' THEN ? ELSE sessions END,
			    updated_at = ?
			WHERE key = ? AND status = 'proposed' AND edited = 0
		`, item.Title, item.Body, item.Evidence, item.Succeeded, item.Corrected,
			item.Verdict, item.Verdict, item.Verdict, item.VerdictReason, refs, refs, now, item.Key)
		if err != nil {
			return fmt.Errorf("storage: update skill %s: %w", item.Key, err)
		}
		n, _ := res.RowsAffected()
		if n > 0 {
			continue
		}
		var exists int
		if err := tx.QueryRow(`SELECT COUNT(1) FROM skill_proposals WHERE key = ?`, item.Key).Scan(&exists); err != nil {
			return fmt.Errorf("storage: check skill %s: %w", item.Key, err)
		}
		if exists > 0 {
			continue
		}
		if _, err := tx.Exec(`
			INSERT INTO skill_proposals (key, title, body, evidence, status, edited, succeeded_steps, corrected_steps,
			                             verdict, verdict_reason, sessions, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'proposed', 0, ?, ?, ?, ?, ?, ?, ?)
		`, item.Key, item.Title, item.Body, item.Evidence, item.Succeeded, item.Corrected,
			item.Verdict, item.VerdictReason, refs, now, now); err != nil {
			return fmt.Errorf("storage: insert skill %s: %w", item.Key, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit skill upsert: %w", err)
	}
	return nil
}

func (s *Store) UpdateSkillProposal(item SkillProposal) error {
	edited := 0
	if item.Edited {
		edited = 1
	}
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec(`
		UPDATE skill_proposals
		SET title = ?, body = ?, status = ?, edited = ?, updated_at = ?
		WHERE key = ?
	`, item.Title, item.Body, item.Status, edited, now, item.Key)
	if err != nil {
		return fmt.Errorf("storage: update skill proposal: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("storage: skill %s not found", item.Key)
	}
	return nil
}

// MessageSnapshot is the highest message id currently stored.
func (s *Store) MessageSnapshot() (int64, error) {
	var id sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(id) FROM messages`).Scan(&id); err != nil {
		return 0, fmt.Errorf("storage: message snapshot: %w", err)
	}
	if !id.Valid {
		return 0, nil
	}
	return id.Int64, nil
}

// SpokenForSkills loads one page of spoken turns.
// ChangedOnly keeps sessions that have a spoken message newer than AfterID.
// Otherwise every spoken message at or below SnapshotID is eligible, after the resume key.
func (s *Store) SpokenForSkills(q SkillQuery) (SkillPage, error) {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	if q.SnapshotID <= 0 {
		snap, err := s.MessageSnapshot()
		if err != nil {
			return SkillPage{}, err
		}
		q.SnapshotID = snap
	}
	page := SkillPage{Snapshot: q.SnapshotID}
	sessions, err := s.skillSessions(q)
	if err != nil {
		return SkillPage{}, err
	}
	page.Sessions = len(sessions)
	if len(sessions) == 0 {
		return page, nil
	}
	rows, err := s.skillTurns(q.SnapshotID, sessions)
	if err != nil {
		return SkillPage{}, err
	}
	page.Rows = rows
	return s.finishSkillPage(q, page)
}

// ActivityForSkills loads the same page as SpokenForSkills, with the same
// snapshot, cursor, and resume rules, and adds each session's tool_call and
// tool_result rows in seq order. Sessions are still chosen by their spoken
// messages; a session with only tool rows in range is not included.
func (s *Store) ActivityForSkills(q SkillQuery) (SkillPage, error) {
	if q.Limit <= 0 {
		q.Limit = 200
	}
	if q.SnapshotID <= 0 {
		snap, err := s.MessageSnapshot()
		if err != nil {
			return SkillPage{}, err
		}
		q.SnapshotID = snap
	}
	page := SkillPage{Snapshot: q.SnapshotID}
	sessions, err := s.skillSessions(q)
	if err != nil {
		return SkillPage{}, err
	}
	page.Sessions = len(sessions)
	if len(sessions) == 0 {
		return page, nil
	}
	rows, err := s.skillActivity(q.SnapshotID, sessions)
	if err != nil {
		return SkillPage{}, err
	}
	page.Rows = rows
	return s.finishSkillPage(q, page)
}

func (s *Store) finishSkillPage(q SkillQuery, page SkillPage) (SkillPage, error) {
	var err error
	if q.ChangedOnly {
		page.Digest, err = s.skillDigest(q)
		if err != nil {
			return SkillPage{}, err
		}
	}
	return page, nil
}

func (s *Store) skillSessions(q SkillQuery) ([]SpokenRow, error) {
	// A changed session has a spoken message in (AfterID, SnapshotID]. That is
	// a primary-key range, so the incremental pass reads only new rows instead
	// of walking the whole table. A spoken message newer than the snapshot is
	// left for the next pass, which starts its range at this snapshot.
	lower := int64(0)
	if q.ChangedOnly {
		lower = q.AfterID
	}
	rows, err := s.db.Query(`
		SELECT tool, session_id FROM (
			SELECT DISTINCT m.tool, m.session_id
			FROM messages m
			WHERE m.id > ? AND m.id <= ?
			  AND m.kind IN ('user_text', 'assistant_text') AND TRIM(m.text) != ''
			  AND (m.tool > ? OR (m.tool = ? AND m.session_id > ?))
		)
		ORDER BY tool, session_id
		LIMIT ?
	`, lower, q.SnapshotID, q.AfterTool, q.AfterTool, q.AfterSession, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("storage: skill sessions: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var row SpokenRow
		if err := rows.Scan(&row.Tool, &row.SessionID); err != nil {
			return nil, fmt.Errorf("storage: scan skill session: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) skillTurns(snapshot int64, sessions []SpokenRow) ([]SpokenRow, error) {
	var b strings.Builder
	args := []any{snapshot}
	b.WriteString(`
		SELECT id, tool, session_id, kind, text, seq
		FROM messages
		WHERE id <= ? AND kind IN ('user_text', 'assistant_text') AND TRIM(text) != ''
		  AND (`)
	for i, sess := range sessions {
		if i > 0 {
			b.WriteString(" OR ")
		}
		b.WriteString("(tool = ? AND session_id = ?)")
		args = append(args, sess.Tool, sess.SessionID)
	}
	b.WriteString(`) ORDER BY tool, session_id, seq, id`)
	rows, err := s.db.Query(b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: skill turns: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var row SpokenRow
		if err := rows.Scan(&row.ID, &row.Tool, &row.SessionID, &row.Kind, &row.Text, &row.Seq); err != nil {
			return nil, fmt.Errorf("storage: scan skill turn: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) skillActivity(snapshot int64, sessions []SpokenRow) ([]SpokenRow, error) {
	var b strings.Builder
	args := []any{activityResultBytes, activityInputBytes, snapshot}
	b.WriteString(`
		SELECT id, tool, session_id, kind,
		       CASE WHEN kind = 'tool_result' THEN substr(COALESCE(text, ''), 1, ?) ELSE COALESCE(text, '') END,
		       seq, COALESCE(tool_name, ''), COALESCE(tool_call_id, ''), COALESCE(is_error, 0),
		       CASE WHEN kind = 'tool_call' THEN COALESCE(substr(payload -> '$.input', 1, ?), '') ELSE '' END,
		       CASE WHEN kind = 'tool_result' THEN COALESCE(
		           payload ->> '$.output.exitCode',
		           payload ->> '$.output.exit_code',
		           payload ->> '$.output.metadata.exit_code', '') ELSE '' END
		FROM messages
		WHERE id <= ?
		  AND ((kind IN ('user_text', 'assistant_text') AND TRIM(text) != '')
		       OR kind IN ('tool_call', 'tool_result'))
		  AND (`)
	for i, sess := range sessions {
		if i > 0 {
			b.WriteString(" OR ")
		}
		b.WriteString("(tool = ? AND session_id = ?)")
		args = append(args, sess.Tool, sess.SessionID)
	}
	b.WriteString(`) ORDER BY tool, session_id, seq, id`)
	rows, err := s.db.Query(b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("storage: skill activity: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var row SpokenRow
		var isErr int
		if err := rows.Scan(&row.ID, &row.Tool, &row.SessionID, &row.Kind, &row.Text, &row.Seq,
			&row.ToolName, &row.ToolCallID, &isErr, &row.Input, &row.ExitCode); err != nil {
			return nil, fmt.Errorf("storage: scan skill activity: %w", err)
		}
		row.IsError = isErr != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) skillDigest(q SkillQuery) ([]SpokenRow, error) {
	rows, err := s.db.Query(`
		SELECT m.id, m.tool, m.session_id, m.kind, m.text, m.seq
		FROM messages m
		WHERE m.kind = 'user_text' AND TRIM(m.text) != '' AND m.id <= ?
		  AND m.id = (
			SELECT m2.id FROM messages m2
			WHERE m2.tool = m.tool AND m2.session_id = m.session_id
			  AND m2.kind = 'user_text' AND TRIM(m2.text) != ''
			ORDER BY m2.seq, m2.id LIMIT 1
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM messages n
			WHERE n.tool = m.tool AND n.session_id = m.session_id AND n.id > ?
			  AND n.kind IN ('user_text', 'assistant_text') AND TRIM(n.text) != ''
		  )
		ORDER BY m.id DESC
		LIMIT 200
	`, q.SnapshotID, q.AfterID)
	if err != nil {
		return nil, fmt.Errorf("storage: skill digest: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var row SpokenRow
		if err := rows.Scan(&row.ID, &row.Tool, &row.SessionID, &row.Kind, &row.Text, &row.Seq); err != nil {
			return nil, fmt.Errorf("storage: scan skill digest: %w", err)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func encodeSessions(refs []string) string {
	if len(refs) == 0 {
		return "[]"
	}
	b, err := json.Marshal(refs)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeSessions(raw string) []string {
	var refs []string
	if err := json.Unmarshal([]byte(raw), &refs); err != nil {
		return nil
	}
	return refs
}

func parseSkillTime(value string) time.Time {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

func formatSkillTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

package storage

import (
	"fmt"
)

// SessionSummary is a session plus the first spoken user line.
type SessionSummary struct {
	Session
	Title string
	// Email is who ran the session, from OpenTelemetry.
	Email string
	// Cloud is true for a session posted from another machine.
	Cloud bool
}

// ListSessionSummaries returns sessions newest-first, with the first spoken
// user line. tool limits the list to one agent; an empty tool returns every
// agent. offset skips that many leading rows.
func (s *Store) ListSessionSummaries(limit, offset int, tool string) ([]SessionSummary, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.db.Query(`
		SELECT id, tool, session_id, COALESCE(workspace,''), COALESCE(transcript_path,''), COALESCE(model,''),
			COALESCE(status,''), COALESCE(extraction_status,'ok'), COALESCE(human_id,''), COALESCE(hook_event,''),
			COALESCE(generation_id,''), COALESCE(commit_sha,''), COALESCE(pr_number,''), COALESCE(branch,''),
			COALESCE(phase_hint,''), COALESCE(created_at,''), COALESCE(last_updated_at,''), ingested_at,
			COALESCE(last_synced_at,''), COALESCE(raw_metadata,''),
			COALESCE((
				SELECT m.text FROM messages m
				WHERE m.session_rowid = sessions.id AND m.kind = ? AND TRIM(m.text) != ''
				ORDER BY m.seq ASC, m.id ASC LIMIT 1
			), ''),
			user_email, (origin = 'cloud' OR remote_session_id <> '')
		FROM sessions
		WHERE (? = '' OR tool = ?)
		ORDER BY COALESCE(NULLIF(last_updated_at, ''), ingested_at) DESC, id DESC
		LIMIT ? OFFSET ?
	`, KindUserText, tool, tool, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("storage: list session summaries: %w", err)
	}
	defer rows.Close()

	var out []SessionSummary
	for rows.Next() {
		var sum SessionSummary
		if err := rows.Scan(
			&sum.ID, &sum.Tool, &sum.SessionID, &sum.Workspace, &sum.TranscriptPath,
			&sum.Model, &sum.Status, &sum.ExtractionStatus, &sum.HumanID, &sum.HookEvent,
			&sum.GenerationID, &sum.CommitSHA, &sum.PRNumber, &sum.Branch, &sum.PhaseHint,
			&sum.CreatedAt, &sum.LastUpdatedAt, &sum.IngestedAt, &sum.LastSyncedAt, &sum.RawMetadata,
			&sum.Title, &sum.Email, &sum.Cloud,
		); err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, rows.Err()
}

// CountSessions counts sessions, optionally limited to one agent tool.
func (s *Store) CountSessions(tool string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE (? = '' OR tool = ?)`, tool, tool).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count sessions: %w", err)
	}
	return n, nil
}

// SessionModelCapture is one distinct model seen on stored sessions.
// ModelID and Params come from the hook body when the agent sent them.
type SessionModelCapture struct {
	Tool    string
	Model   string
	ModelID string
	Params  string
}

// SessionModelCaptures returns stored session models, most used first.
func (s *Store) SessionModelCaptures() ([]SessionModelCapture, error) {
	rows, err := s.db.Query(`
		SELECT tool,
			COALESCE(model, ''),
			COALESCE(CAST(json_extract(CASE WHEN json_valid(raw_metadata) THEN raw_metadata END, '$.model_id') AS TEXT), ''),
			COALESCE(CAST(json_extract(CASE WHEN json_valid(raw_metadata) THEN raw_metadata END, '$.model_params') AS TEXT), ''),
			COUNT(*)
		FROM sessions
		WHERE TRIM(tool) != ''
			AND (
				TRIM(COALESCE(model, '')) != ''
				OR TRIM(COALESCE(CAST(json_extract(CASE WHEN json_valid(raw_metadata) THEN raw_metadata END, '$.model_id') AS TEXT), '')) != ''
			)
		GROUP BY tool, model,
			CAST(json_extract(CASE WHEN json_valid(raw_metadata) THEN raw_metadata END, '$.model_id') AS TEXT),
			CAST(json_extract(CASE WHEN json_valid(raw_metadata) THEN raw_metadata END, '$.model_params') AS TEXT)
		ORDER BY tool, COUNT(*) DESC, model`)
	if err != nil {
		return nil, fmt.Errorf("storage: session model captures: %w", err)
	}
	defer rows.Close()
	var out []SessionModelCapture
	for rows.Next() {
		var row SessionModelCapture
		var n int
		if err := rows.Scan(&row.Tool, &row.Model, &row.ModelID, &row.Params, &n); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// DistinctSessionModels returns models seen on stored sessions, keyed by tool.
func (s *Store) DistinctSessionModels() (map[string][]string, error) {
	rows, err := s.db.Query(`
		SELECT tool, model FROM sessions
		WHERE TRIM(tool) != '' AND TRIM(COALESCE(model, '')) != ''
		GROUP BY tool, model
		ORDER BY tool, COUNT(*) DESC, model`)
	if err != nil {
		return nil, fmt.Errorf("storage: session models: %w", err)
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var tool, model string
		if err := rows.Scan(&tool, &model); err != nil {
			return nil, err
		}
		out[tool] = append(out[tool], model)
	}
	return out, rows.Err()
}

// ListSessionTools returns agent tools that have at least one session.
func (s *Store) ListSessionTools() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT tool FROM sessions WHERE TRIM(tool) != '' ORDER BY tool`)
	if err != nil {
		return nil, fmt.Errorf("storage: list session tools: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var tool string
		if err := rows.Scan(&tool); err != nil {
			return nil, err
		}
		out = append(out, tool)
	}
	return out, rows.Err()
}

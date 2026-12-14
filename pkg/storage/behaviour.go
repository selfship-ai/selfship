package storage

import (
	"fmt"
	"time"
)

// BehaviourRun is the singleton scheduler and snapshot row for behaviour analysis.
type BehaviourRun struct {
	Requested        bool
	RequestSeq       int64
	Status           string
	Error            string
	StartedAt        time.Time
	FinishedAt       time.Time
	LastSuccess      time.Time
	SessionsAnalysed int
	TurnsAnalysed    int
	SummaryJSON      string
}

// BehaviourTurn is one stored post-agent human decision turn.
type BehaviourTurn struct {
	Tool       string
	SessionID  string
	Idx        int
	StartedAt  string
	PrevIntent string
	Intent     string
	PrevFailed int
	Phase      string
	DType      string
	Why        string
}

// BehaviourRunState reads the singleton behaviour_runs row.
func (s *Store) BehaviourRunState() (BehaviourRun, error) {
	var r BehaviourRun
	var req int
	var started, finished, lastOK string
	err := s.db.QueryRow(`
		SELECT requested, request_seq, status, error, started_at, finished_at, last_success_at,
		       sessions_analysed, turns_analysed, summary_json
		FROM behaviour_runs WHERE id = 1`).Scan(
		&req, &r.RequestSeq, &r.Status, &r.Error, &started, &finished, &lastOK,
		&r.SessionsAnalysed, &r.TurnsAnalysed, &r.SummaryJSON,
	)
	if err != nil {
		return BehaviourRun{}, fmt.Errorf("storage: read behaviour_runs: %w", err)
	}
	r.Requested = req != 0
	r.StartedAt, _ = time.Parse(time.RFC3339, started)
	r.FinishedAt, _ = time.Parse(time.RFC3339, finished)
	r.LastSuccess, _ = time.Parse(time.RFC3339, lastOK)
	return r, nil
}

// RequestBehaviourAnalysis marks a behaviour pass as requested.
func (s *Store) RequestBehaviourAnalysis() error {
	_, err := s.db.Exec(`UPDATE behaviour_runs SET requested = 1, request_seq = request_seq + 1 WHERE id = 1`)
	if err != nil {
		return fmt.Errorf("storage: request behaviour analysis: %w", err)
	}
	return nil
}

// StartBehaviourRun marks the pass as currently running.
func (s *Store) StartBehaviourRun(now time.Time) error {
	_, err := s.db.Exec(`UPDATE behaviour_runs SET started_at = ? WHERE id = 1`, now.UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("storage: start behaviour run: %w", err)
	}
	return nil
}

// FinishBehaviourRun writes the pass outcome and optional precomputed summary JSON.
// When status == "ok", it also closes any previous AutoAlign cycle and starts a
// fresh active cycle anchored at now so AutoAlign tracks only post-rebuild chats.
func (s *Store) FinishBehaviourRun(now time.Time, reqSeq int64, status, errMsg string, sessions, turns int, summaryJSON string) error {
	ts := now.UTC().Format(time.RFC3339)
	if status == "ok" {
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("storage: begin finish behaviour run: %w", err)
		}
		defer tx.Rollback()

		if _, err := tx.Exec(`
			UPDATE behaviour_runs
			SET requested = CASE WHEN request_seq > ? THEN requested ELSE 0 END,
			    status = ?, error = '', finished_at = ?, last_success_at = ?,
			    sessions_analysed = ?, turns_analysed = ?, summary_json = ?
			WHERE id = 1`,
			reqSeq, status, ts, ts, sessions, turns, summaryJSON,
		); err != nil {
			return fmt.Errorf("storage: finish behaviour run: %w", err)
		}
		if _, err := tx.Exec(`UPDATE autoalign_cycles SET ended_at = ? WHERE ended_at = ''`, ts); err != nil {
			return fmt.Errorf("storage: close autoalign cycle: %w", err)
		}
		if _, err := tx.Exec(
			`INSERT INTO autoalign_cycles (started_at, ended_at, sessions_analysed, turns_analysed) VALUES (?, '', ?, ?)`,
			ts, sessions, turns,
		); err != nil {
			return fmt.Errorf("storage: open autoalign cycle: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit finish behaviour run: %w", err)
		}
		return nil
	}
	_, err := s.db.Exec(`
		UPDATE behaviour_runs
		SET requested = CASE WHEN request_seq > ? THEN requested ELSE 0 END,
		    status = ?, error = ?, finished_at = ?
		WHERE id = 1`,
		reqSeq, status, errMsg, ts,
	)
	if err != nil {
		return fmt.Errorf("storage: finish behaviour run: %w", err)
	}
	return nil
}

// GetBehaviourLabel returns a cached choice label if present.
func (s *Store) GetBehaviourLabel(question, key string) (string, float64, bool) {
	var choice string
	var conf float64
	err := s.db.QueryRow(`SELECT choice, confidence FROM behaviour_labels WHERE question = ? AND key = ?`, question, key).Scan(&choice, &conf)
	if err != nil {
		return "", 0, false
	}
	return choice, conf, true
}

// PutBehaviourLabel stores a cached choice label.
func (s *Store) PutBehaviourLabel(question, key, choice string, confidence float64) error {
	_, err := s.db.Exec(`INSERT OR REPLACE INTO behaviour_labels(question, key, choice, confidence) VALUES (?,?,?,?)`,
		question, key, choice, confidence)
	if err != nil {
		return fmt.Errorf("storage: put behaviour label: %w", err)
	}
	return nil
}

// ReplaceBehaviourTurns atomically replaces stored behaviour_turns rows.
func (s *Store) ReplaceBehaviourTurns(turns []BehaviourTurn) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("storage: begin behaviour turns: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM behaviour_turns`); err != nil {
		return fmt.Errorf("storage: clear behaviour turns: %w", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO behaviour_turns(
		tool, session_id, idx, started_at, prev_intent, intent, prev_failed, phase, dtype, why)
		VALUES (?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return fmt.Errorf("storage: prepare behaviour turns: %w", err)
	}
	defer stmt.Close()
	for _, t := range turns {
		if _, err := stmt.Exec(t.Tool, t.SessionID, t.Idx, t.StartedAt, t.PrevIntent, t.Intent, t.PrevFailed, t.Phase, t.DType, t.Why); err != nil {
			return fmt.Errorf("storage: insert behaviour turn: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit behaviour turns: %w", err)
	}
	return nil
}

// SessionStartTimes returns a map of "tool\x00session_id" -> best available timestamp.
func (s *Store) SessionStartTimes() (map[string]string, error) {
	rows, err := s.db.Query(`
		SELECT tool, session_id,
		       COALESCE(NULLIF(created_at, ''), NULLIF(last_updated_at, ''), NULLIF(ingested_at, ''), '')
		FROM sessions`)
	if err != nil {
		return nil, fmt.Errorf("storage: session start times: %w", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var tool, sid, at string
		if err := rows.Scan(&tool, &sid, &at); err != nil {
			return nil, err
		}
		out[tool+"\x00"+sid] = at
	}
	return out, rows.Err()
}

// AllActivityForBehaviour returns all spoken + tool messages ordered by session and seq.
func (s *Store) AllActivityForBehaviour() ([]SpokenRow, error) {
	rows, err := s.db.Query(`
		SELECT id, tool, session_id, kind,
		       CASE WHEN kind = 'tool_result' THEN substr(COALESCE(text, ''), 1, ?) ELSE COALESCE(text, '') END,
		       seq, COALESCE(tool_name, ''), COALESCE(tool_call_id, ''), COALESCE(is_error, 0),
		       CASE WHEN kind = 'tool_call' THEN COALESCE(substr(payload -> '$.input', 1, ?), '') ELSE '' END,
		       CASE WHEN kind = 'tool_result' THEN COALESCE(
		           payload ->> '$.output.exitCode', payload ->> '$.output.exit_code',
		           payload ->> '$.output.metadata.exit_code', '') ELSE '' END
		FROM messages
		WHERE (kind IN ('user_text', 'assistant_text') AND TRIM(text) != '')
		   OR kind IN ('tool_call', 'tool_result')
		ORDER BY tool, session_id, seq, id`,
		activityResultBytes, activityInputBytes,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: activity for behaviour: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var r SpokenRow
		var isErr int
		if err := rows.Scan(&r.ID, &r.Tool, &r.SessionID, &r.Kind, &r.Text, &r.Seq,
			&r.ToolName, &r.ToolCallID, &isErr, &r.Input, &r.ExitCode); err != nil {
			return nil, err
		}
		r.IsError = isErr != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListBehaviourTurns returns all stored post-agent human decision turns ordered
// chronologically by session start time and turn index.
func (s *Store) ListBehaviourTurns() ([]BehaviourTurn, error) {
	rows, err := s.db.Query(`
		SELECT tool, session_id, idx, started_at, prev_intent, intent, prev_failed, phase, dtype, why
		FROM behaviour_turns
		ORDER BY started_at, tool, session_id, idx`)
	if err != nil {
		return nil, fmt.Errorf("storage: list behaviour turns: %w", err)
	}
	defer rows.Close()
	var out []BehaviourTurn
	for rows.Next() {
		var t BehaviourTurn
		if err := rows.Scan(
			&t.Tool, &t.SessionID, &t.Idx, &t.StartedAt,
			&t.PrevIntent, &t.Intent, &t.PrevFailed, &t.Phase, &t.DType, &t.Why,
		); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SessionActivityForBehaviour returns the sessions.id row ID and all spoken + tool
// messages for one (tool, session_id) pair, ordered by seq and id.
func (s *Store) SessionActivityForBehaviour(tool, sessionID string) (int64, []SpokenRow, error) {
	var rowID int64
	_ = s.db.QueryRow(`SELECT id FROM sessions WHERE tool = ? AND session_id = ?`, tool, sessionID).Scan(&rowID)
	rows, err := s.db.Query(`
		SELECT id, tool, session_id, kind,
		       CASE WHEN kind = 'tool_result' THEN substr(COALESCE(text, ''), 1, ?) ELSE COALESCE(text, '') END,
		       seq, COALESCE(created_at, ''), COALESCE(tool_name, ''), COALESCE(tool_call_id, ''), COALESCE(is_error, 0),
		       CASE WHEN kind = 'tool_call' THEN COALESCE(substr(payload -> '$.input', 1, ?), '') ELSE '' END,
		       CASE WHEN kind = 'tool_result' THEN COALESCE(
		           payload ->> '$.output.exitCode', payload ->> '$.output.exit_code',
		           payload ->> '$.output.metadata.exit_code', '') ELSE '' END
		FROM messages
		WHERE tool = ? AND session_id = ?
		  AND ((kind IN ('user_text', 'assistant_text') AND TRIM(text) != '')
		    OR kind IN ('tool_call', 'tool_result'))
		ORDER BY seq, id`,
		activityResultBytes, activityInputBytes, tool, sessionID,
	)
	if err != nil {
		return rowID, nil, fmt.Errorf("storage: session activity for behaviour: %w", err)
	}
	defer rows.Close()
	var out []SpokenRow
	for rows.Next() {
		var r SpokenRow
		var isErr int
		if err := rows.Scan(&r.ID, &r.Tool, &r.SessionID, &r.Kind, &r.Text, &r.Seq, &r.CreatedAt,
			&r.ToolName, &r.ToolCallID, &isErr, &r.Input, &r.ExitCode); err != nil {
			return rowID, nil, err
		}
		r.IsError = isErr != 0
		out = append(out, r)
	}
	return rowID, out, rows.Err()
}

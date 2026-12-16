package storage

import (
	"database/sql"
	"fmt"
	"time"
)

const (
	AutoAlignStatusPending   = "pending"
	AutoAlignStatusEvaluated = "evaluated"
)

// AutoAlignCycle represents one behaviour-analysis cycle [StartedAt, EndedAt).
// When EndedAt is empty, the cycle is the current active cycle.
type AutoAlignCycle struct {
	ID               int64
	StartedAt        string
	EndedAt          string
	SessionsAnalysed int
	TurnsAnalysed    int
	AuditedSessions  int
	EvaluatedTurns   int
	PendingTurns     int
	IsActive         bool
}

// AutoAlignTurn stores one shadow-mode prediction and (once the human replies)
// the actual human outcome and hit/miss comparison for auditing within a cycle.
type AutoAlignTurn struct {
	ID                 int64
	CycleID            int64
	CycleStartedAt     string
	SessionRowID       int64
	Tool               string
	SessionID          string
	TurnIdx            int
	AgentMessageID     int64
	HumanMessageID     int64
	Status             string
	Mode               string
	Model              string
	WorkType           string
	PrevFailed         int
	Phase              string
	PrevWhy            string
	PrevUserExcerpt    string
	AgentExcerpt       string
	SteeringJSON       string
	WhyJSON            string
	AttributionsJSON   string
	EvidenceJSON       string
	MatchedTurns       int
	TotalTurns         int
	ActualReplyExcerpt string
	ActualDType        string
	ActualWhy          string
	ActualSource       string
	HitDTypeTop1       bool
	HitDTypeTop3       bool
	HitWhyTop1         bool
	HitWhyTop3         bool
	PredictedAt        string
	EvaluatedAt        string
	UpdatedAt          string
	// Person is the pkg/people key of the session's person.
	Person string
}

// AutoAlignStats summarizes aggregate AutoAlign trust and accuracy metrics for a cycle.
type AutoAlignStats struct {
	CycleID        int64
	TotalSessions  int
	EvaluatedTurns int
	PendingTurns   int
	DTypeEvaluated int
	DTypeTop1Hits  int
	DTypeTop3Hits  int
	DTypeTop1Pct   float64
	DTypeTop3Pct   float64
	WhyEvaluated   int
	WhyTop1Hits    int
	WhyTop3Hits    int
	WhyTop1Pct     float64
	WhyTop3Pct     float64
}

// AutoAlignSessionSummary aggregates AutoAlign records for one session within a cycle.
type AutoAlignSessionSummary struct {
	CycleID        int64
	SessionRowID   int64
	Tool           string
	SessionID      string
	Title          string
	Workspace      string
	EvaluatedTurns int
	PendingTurns   int
	DTypeEvaluated int
	DTypeTop1Hits  int
	DTypeTop3Hits  int
	WhyEvaluated   int
	WhyTop1Hits    int
	WhyTop3Hits    int
	LastUpdatedAt  string
}

// SessionKey identifies a session by (tool, session_id).
type SessionKey struct {
	RowID     int64
	Tool      string
	SessionID string
	UpdatedAt string
}

const autoAlignTurnColumns = `id, cycle_id, cycle_started_at, session_rowid, tool, session_id, turn_idx,
	agent_message_id, human_message_id, status, mode, model, work_type, prev_failed, phase, prev_why,
	prev_user_excerpt, agent_excerpt, steering_json, why_json, attributions_json, evidence_json,
	matched_turns, total_turns, actual_reply_excerpt, actual_dtype, actual_why, actual_source,
	hit_dtype_top1, hit_dtype_top3, hit_why_top1, hit_why_top3,
	predicted_at, evaluated_at, updated_at, person`

// ActiveAutoAlignCycle returns the currently active AutoAlign cycle (opened by the
// latest successful FinishBehaviourRun), or nil if no behaviour run has succeeded yet.
func (s *Store) ActiveAutoAlignCycle() (*AutoAlignCycle, error) {
	row := s.db.QueryRow(`
		SELECT
			c.id, c.started_at, c.ended_at, c.sessions_analysed, c.turns_analysed,
			COUNT(DISTINCT CASE WHEN a.id IS NOT NULL THEN a.tool || char(0) || a.session_id END),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'pending' THEN 1 ELSE 0 END), 0)
		FROM autoalign_cycles c
		LEFT JOIN autoalign_turns a ON a.cycle_id = c.id
		WHERE c.ended_at = ''
		GROUP BY c.id
		ORDER BY c.id DESC
		LIMIT 1`,
	)
	var c AutoAlignCycle
	err := row.Scan(
		&c.ID, &c.StartedAt, &c.EndedAt, &c.SessionsAnalysed, &c.TurnsAnalysed,
		&c.AuditedSessions, &c.EvaluatedTurns, &c.PendingTurns,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: active autoalign cycle: %w", err)
	}
	c.IsActive = c.EndedAt == ""
	return &c, nil
}

// GetAutoAlignCycle returns one AutoAlign cycle by ID, or nil if not found.
func (s *Store) GetAutoAlignCycle(cycleID int64) (*AutoAlignCycle, error) {
	if cycleID <= 0 {
		return nil, nil
	}
	row := s.db.QueryRow(`
		SELECT
			c.id, c.started_at, c.ended_at, c.sessions_analysed, c.turns_analysed,
			COUNT(DISTINCT CASE WHEN a.id IS NOT NULL THEN a.tool || char(0) || a.session_id END),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'pending' THEN 1 ELSE 0 END), 0)
		FROM autoalign_cycles c
		LEFT JOIN autoalign_turns a ON a.cycle_id = c.id
		WHERE c.id = ?
		GROUP BY c.id`,
		cycleID,
	)
	var c AutoAlignCycle
	err := row.Scan(
		&c.ID, &c.StartedAt, &c.EndedAt, &c.SessionsAnalysed, &c.TurnsAnalysed,
		&c.AuditedSessions, &c.EvaluatedTurns, &c.PendingTurns,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get autoalign cycle: %w", err)
	}
	c.IsActive = c.EndedAt == ""
	return &c, nil
}

// ListAutoAlignCycles returns recent AutoAlign cycles newest-first with turn counts.
func (s *Store) ListAutoAlignCycles(limit int) ([]AutoAlignCycle, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.db.Query(`
		SELECT
			c.id, c.started_at, c.ended_at, c.sessions_analysed, c.turns_analysed,
			COUNT(DISTINCT CASE WHEN a.id IS NOT NULL THEN a.tool || char(0) || a.session_id END),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'pending' THEN 1 ELSE 0 END), 0)
		FROM autoalign_cycles c
		LEFT JOIN autoalign_turns a ON a.cycle_id = c.id
		GROUP BY c.id
		ORDER BY c.id DESC
		LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list autoalign cycles: %w", err)
	}
	defer rows.Close()

	var out []AutoAlignCycle
	for rows.Next() {
		var c AutoAlignCycle
		if err := rows.Scan(
			&c.ID, &c.StartedAt, &c.EndedAt, &c.SessionsAnalysed, &c.TurnsAnalysed,
			&c.AuditedSessions, &c.EvaluatedTurns, &c.PendingTurns,
		); err != nil {
			return nil, err
		}
		c.IsActive = c.EndedAt == ""
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetAutoAlignTurn fetches one AutoAlign row by (cycle_id, tool, session_id, turn_idx).
func (s *Store) GetAutoAlignTurn(cycleID int64, tool, sessionID string, turnIdx int) (*AutoAlignTurn, error) {
	row := s.db.QueryRow(
		`SELECT `+autoAlignTurnColumns+`
		FROM autoalign_turns
		WHERE cycle_id = ? AND tool = ? AND session_id = ? AND turn_idx = ?`,
		cycleID, tool, sessionID, turnIdx,
	)
	t, err := scanAutoAlignTurn(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get autoalign turn: %w", err)
	}
	return &t, nil
}

// UpsertAutoAlignPending logs a pending shadow prediction for a turn awaiting a human reply.
// If the turn is already evaluated in this cycle, the existing audit record is left untouched.
func (s *Store) UpsertAutoAlignPending(t AutoAlignTurn) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if t.PredictedAt == "" {
		t.PredictedAt = now
	}
	if t.UpdatedAt == "" {
		t.UpdatedAt = now
	}
	if t.Mode == "" {
		t.Mode = "empirical"
	}
	if t.SteeringJSON == "" {
		t.SteeringJSON = "[]"
	}
	if t.WhyJSON == "" {
		t.WhyJSON = "[]"
	}
	if t.AttributionsJSON == "" {
		t.AttributionsJSON = "[]"
	}
	if t.EvidenceJSON == "" {
		t.EvidenceJSON = "[]"
	}

	_, err := s.db.Exec(`
		INSERT INTO autoalign_turns (
			cycle_id, cycle_started_at, session_rowid, tool, session_id, turn_idx,
			agent_message_id, human_message_id,
			status, mode, model, work_type, prev_failed, phase, prev_why,
			prev_user_excerpt, agent_excerpt, steering_json, why_json, attributions_json, evidence_json,
			matched_turns, total_turns, predicted_at, updated_at, person
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cycle_id, tool, session_id, turn_idx) DO UPDATE SET
			session_rowid = CASE WHEN excluded.session_rowid > 0 THEN excluded.session_rowid ELSE autoalign_turns.session_rowid END,
			cycle_started_at = CASE WHEN excluded.cycle_started_at != '' THEN excluded.cycle_started_at ELSE autoalign_turns.cycle_started_at END,
			agent_message_id = excluded.agent_message_id,
			mode = excluded.mode,
			model = excluded.model,
			work_type = excluded.work_type,
			prev_failed = excluded.prev_failed,
			phase = excluded.phase,
			prev_why = excluded.prev_why,
			prev_user_excerpt = excluded.prev_user_excerpt,
			agent_excerpt = excluded.agent_excerpt,
			steering_json = excluded.steering_json,
			why_json = excluded.why_json,
			attributions_json = excluded.attributions_json,
			evidence_json = excluded.evidence_json,
			matched_turns = excluded.matched_turns,
			total_turns = excluded.total_turns,
			predicted_at = excluded.predicted_at,
			updated_at = excluded.updated_at,
			person = excluded.person
		WHERE autoalign_turns.status = 'pending'`,
		t.CycleID, t.CycleStartedAt, t.SessionRowID, t.Tool, t.SessionID, t.TurnIdx, t.AgentMessageID,
		AutoAlignStatusPending, t.Mode, t.Model, t.WorkType, t.PrevFailed, t.Phase, t.PrevWhy,
		t.PrevUserExcerpt, t.AgentExcerpt, t.SteeringJSON, t.WhyJSON, t.AttributionsJSON, t.EvidenceJSON,
		t.MatchedTurns, t.TotalTurns, t.PredictedAt, t.UpdatedAt, t.Person,
	)
	if err != nil {
		return fmt.Errorf("storage: upsert autoalign pending: %w", err)
	}
	return nil
}

// UpsertAutoAlignEvaluated inserts or updates an evaluated AutoAlign record in a cycle.
// When a row already exists (e.g. a prior pending shadow prediction), the stored
// prediction JSON and predicted_at timestamp are preserved so audit integrity holds.
func (s *Store) UpsertAutoAlignEvaluated(t AutoAlignTurn) error {
	now := time.Now().UTC().Format(time.RFC3339)
	if t.PredictedAt == "" {
		t.PredictedAt = now
	}
	if t.EvaluatedAt == "" {
		t.EvaluatedAt = now
	}
	if t.UpdatedAt == "" {
		t.UpdatedAt = now
	}
	if t.Mode == "" {
		t.Mode = "empirical"
	}
	if t.SteeringJSON == "" {
		t.SteeringJSON = "[]"
	}
	if t.WhyJSON == "" {
		t.WhyJSON = "[]"
	}
	if t.AttributionsJSON == "" {
		t.AttributionsJSON = "[]"
	}
	if t.EvidenceJSON == "" {
		t.EvidenceJSON = "[]"
	}

	_, err := s.db.Exec(`
		INSERT INTO autoalign_turns (
			cycle_id, cycle_started_at, session_rowid, tool, session_id, turn_idx,
			agent_message_id, human_message_id,
			status, mode, model, work_type, prev_failed, phase, prev_why,
			prev_user_excerpt, agent_excerpt, steering_json, why_json, attributions_json, evidence_json,
			matched_turns, total_turns, actual_reply_excerpt, actual_dtype, actual_why, actual_source,
			hit_dtype_top1, hit_dtype_top3, hit_why_top1, hit_why_top3,
			predicted_at, evaluated_at, updated_at, person
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(cycle_id, tool, session_id, turn_idx) DO UPDATE SET
			session_rowid = CASE WHEN excluded.session_rowid > 0 THEN excluded.session_rowid ELSE autoalign_turns.session_rowid END,
			cycle_started_at = CASE WHEN excluded.cycle_started_at != '' THEN excluded.cycle_started_at ELSE autoalign_turns.cycle_started_at END,
			human_message_id = CASE WHEN excluded.human_message_id > 0 THEN excluded.human_message_id ELSE autoalign_turns.human_message_id END,
			status = excluded.status,
			prev_user_excerpt = CASE WHEN autoalign_turns.prev_user_excerpt != '' THEN autoalign_turns.prev_user_excerpt ELSE excluded.prev_user_excerpt END,
			agent_excerpt = CASE WHEN autoalign_turns.agent_excerpt != '' THEN autoalign_turns.agent_excerpt ELSE excluded.agent_excerpt END,
			actual_reply_excerpt = CASE WHEN excluded.actual_reply_excerpt != '' THEN excluded.actual_reply_excerpt ELSE autoalign_turns.actual_reply_excerpt END,
			actual_dtype = excluded.actual_dtype,
			actual_why = excluded.actual_why,
			actual_source = excluded.actual_source,
			hit_dtype_top1 = excluded.hit_dtype_top1,
			hit_dtype_top3 = excluded.hit_dtype_top3,
			hit_why_top1 = excluded.hit_why_top1,
			hit_why_top3 = excluded.hit_why_top3,
			evaluated_at = excluded.evaluated_at,
			updated_at = excluded.updated_at,
			person = CASE WHEN excluded.person != '' THEN excluded.person ELSE autoalign_turns.person END`,
		t.CycleID, t.CycleStartedAt, t.SessionRowID, t.Tool, t.SessionID, t.TurnIdx, t.AgentMessageID, t.HumanMessageID,
		AutoAlignStatusEvaluated, t.Mode, t.Model, t.WorkType, t.PrevFailed, t.Phase, t.PrevWhy,
		t.PrevUserExcerpt, t.AgentExcerpt, t.SteeringJSON, t.WhyJSON, t.AttributionsJSON, t.EvidenceJSON,
		t.MatchedTurns, t.TotalTurns, t.ActualReplyExcerpt, t.ActualDType, t.ActualWhy, t.ActualSource,
		boolInt(t.HitDTypeTop1), boolInt(t.HitDTypeTop3), boolInt(t.HitWhyTop1), boolInt(t.HitWhyTop3),
		t.PredictedAt, t.EvaluatedAt, t.UpdatedAt, t.Person,
	)
	if err != nil {
		return fmt.Errorf("storage: upsert autoalign evaluated: %w", err)
	}
	return nil
}

// GetAutoAlignStats returns aggregate trust and accuracy metrics for one cycle.
func (s *Store) GetAutoAlignStats(cycleID int64) (AutoAlignStats, error) {
	return s.GetAutoAlignStatsFor(cycleID, "")
}

// GetAutoAlignStatsFor is GetAutoAlignStats for one person's sessions; an
// empty person counts everyone.
func (s *Store) GetAutoAlignStatsFor(cycleID int64, person string) (AutoAlignStats, error) {
	if cycleID <= 0 {
		return AutoAlignStats{}, nil
	}
	st := AutoAlignStats{CycleID: cycleID}
	err := s.db.QueryRow(`
		SELECT
			COUNT(DISTINCT tool || char(0) || session_id),
			COALESCE(SUM(CASE WHEN status = 'evaluated' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_dtype != '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_dtype != '' AND hit_dtype_top1 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_dtype != '' AND hit_dtype_top3 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_why != '' AND actual_why != 'unclear' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_why != '' AND actual_why != 'unclear' AND hit_why_top1 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'evaluated' AND actual_why != '' AND actual_why != 'unclear' AND hit_why_top3 != 0 THEN 1 ELSE 0 END), 0)
		FROM autoalign_turns
		WHERE cycle_id = ? AND (? = '' OR person = ?)`,
		cycleID, person, person,
	).Scan(
		&st.TotalSessions,
		&st.EvaluatedTurns,
		&st.PendingTurns,
		&st.DTypeEvaluated,
		&st.DTypeTop1Hits,
		&st.DTypeTop3Hits,
		&st.WhyEvaluated,
		&st.WhyTop1Hits,
		&st.WhyTop3Hits,
	)
	if err != nil {
		return AutoAlignStats{}, fmt.Errorf("storage: get autoalign stats: %w", err)
	}
	if st.DTypeEvaluated > 0 {
		st.DTypeTop1Pct = 100 * float64(st.DTypeTop1Hits) / float64(st.DTypeEvaluated)
		st.DTypeTop3Pct = 100 * float64(st.DTypeTop3Hits) / float64(st.DTypeEvaluated)
	}
	if st.WhyEvaluated > 0 {
		st.WhyTop1Pct = 100 * float64(st.WhyTop1Hits) / float64(st.WhyEvaluated)
		st.WhyTop3Pct = 100 * float64(st.WhyTop3Hits) / float64(st.WhyEvaluated)
	}
	return st, nil
}

// ListAutoAlignSessions lists sessions with AutoAlign records in one cycle,
// most recently updated first.
func (s *Store) ListAutoAlignSessions(cycleID int64, limit int) ([]AutoAlignSessionSummary, error) {
	return s.ListAutoAlignSessionsFor(cycleID, "", limit)
}

// ListAutoAlignSessionsFor is ListAutoAlignSessions for one person's sessions;
// an empty person lists everyone's.
func (s *Store) ListAutoAlignSessionsFor(cycleID int64, person string, limit int) ([]AutoAlignSessionSummary, error) {
	if cycleID <= 0 {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.Query(`
		SELECT
			a.cycle_id,
			COALESCE(s.id, MAX(a.session_rowid), 0) AS sess_rowid,
			a.tool,
			a.session_id,
			COALESCE(
				(SELECT m.text FROM messages m
				 WHERE m.tool = a.tool AND m.session_id = a.session_id AND m.kind = ? AND TRIM(m.text) != ''
				 ORDER BY m.seq ASC, m.id ASC LIMIT 1),
				MIN(NULLIF(a.prev_user_excerpt, '')),
				''
			) AS title,
			COALESCE(s.workspace, ''),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'pending' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_dtype != '' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_dtype != '' AND a.hit_dtype_top1 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_dtype != '' AND a.hit_dtype_top3 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_why != '' AND a.actual_why != 'unclear' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_why != '' AND a.actual_why != 'unclear' AND a.hit_why_top1 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.status = 'evaluated' AND a.actual_why != '' AND a.actual_why != 'unclear' AND a.hit_why_top3 != 0 THEN 1 ELSE 0 END), 0),
			COALESCE(NULLIF(s.last_updated_at, ''), NULLIF(s.ingested_at, ''), NULLIF(s.created_at, ''), MAX(a.updated_at)) AS last_updated
		FROM autoalign_turns a
		LEFT JOIN sessions s ON s.tool = a.tool AND s.session_id = a.session_id
		WHERE a.cycle_id = ? AND (? = '' OR a.person = ?)
		GROUP BY a.cycle_id, a.tool, a.session_id
		ORDER BY SUM(CASE WHEN a.status = 'pending' THEN 1 ELSE 0 END) > 0 DESC, last_updated DESC, MAX(a.updated_at) DESC, a.tool, a.session_id
		LIMIT ?`,
		KindUserText, cycleID, person, person, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list autoalign sessions: %w", err)
	}
	defer rows.Close()

	var out []AutoAlignSessionSummary
	for rows.Next() {
		var r AutoAlignSessionSummary
		if err := rows.Scan(
			&r.CycleID, &r.SessionRowID, &r.Tool, &r.SessionID, &r.Title, &r.Workspace,
			&r.EvaluatedTurns, &r.PendingTurns,
			&r.DTypeEvaluated, &r.DTypeTop1Hits, &r.DTypeTop3Hits,
			&r.WhyEvaluated, &r.WhyTop1Hits, &r.WhyTop3Hits,
			&r.LastUpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AutoAlignSessionsWithoutPerson lists the sessions that have AutoAlign rows
// with no person, such as rows written before migration 22.
func (s *Store) AutoAlignSessionsWithoutPerson() ([]SessionKey, error) {
	rows, err := s.db.Query(`SELECT DISTINCT tool, session_id FROM autoalign_turns WHERE person = ''`)
	if err != nil {
		return nil, fmt.Errorf("storage: autoalign sessions without person: %w", err)
	}
	defer rows.Close()
	var out []SessionKey
	for rows.Next() {
		var k SessionKey
		if err := rows.Scan(&k.Tool, &k.SessionID); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// FillAutoAlignPerson sets person on one session's AutoAlign rows that have
// none. Rows that already name a person keep it.
func (s *Store) FillAutoAlignPerson(tool, sessionID, person string) error {
	if person == "" {
		return nil
	}
	if _, err := s.db.Exec(`UPDATE autoalign_turns SET person = ? WHERE tool = ? AND session_id = ? AND person = ''`,
		person, tool, sessionID); err != nil {
		return fmt.Errorf("storage: fill autoalign person: %w", err)
	}
	return nil
}

// ListAutoAlignTurnsBySession returns all AutoAlign turns for one session within a cycle
// ordered by turn_idx.
func (s *Store) ListAutoAlignTurnsBySession(cycleID int64, tool, sessionID string) ([]AutoAlignTurn, error) {
	if cycleID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT `+autoAlignTurnColumns+`
		FROM autoalign_turns
		WHERE cycle_id = ? AND tool = ? AND session_id = ?
		ORDER BY turn_idx ASC`,
		cycleID, tool, sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list autoalign turns: %w", err)
	}
	defer rows.Close()

	var out []AutoAlignTurn
	for rows.Next() {
		t, err := scanAutoAlignTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAutoAlignPendingOrHeuristic returns turns in a specific cycle that are pending or
// labelled by heuristic so they can be finalized against behaviour_turns when the cycle closes.
func (s *Store) ListAutoAlignPendingOrHeuristic(cycleID int64) ([]AutoAlignTurn, error) {
	if cycleID <= 0 {
		return nil, nil
	}
	rows, err := s.db.Query(
		`SELECT `+autoAlignTurnColumns+`
		FROM autoalign_turns
		WHERE cycle_id = ? AND (status = 'pending' OR actual_source = 'heuristic')
		ORDER BY updated_at DESC`,
		cycleID,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list autoalign pending or heuristic: %w", err)
	}
	defer rows.Close()

	var out []AutoAlignTurn
	for rows.Next() {
		t, err := scanAutoAlignTurn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListSessionsActiveSince returns up to limit sessions whose activity timestamp
// (last_updated_at, ingested_at, created_at, or any spoken message created_at)
// is at or after sinceRFC3339. Pre-cycle historical sessions are excluded.
func (s *Store) ListSessionsActiveSince(sinceRFC3339 string, limit int) ([]SessionKey, error) {
	if sinceRFC3339 == "" {
		return nil, nil
	}
	sinceTime, err := parseRFC3339Any(sinceRFC3339)
	if err != nil {
		return nil, fmt.Errorf("storage: parse since timestamp %q: %w", sinceRFC3339, err)
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// Query candidate sessions using UTC string prefix pre-filter (with a 24h safety buffer
	// to accommodate any non-UTC offset strings), then enforce exact instant comparison in Go.
	sinceFloor := sinceTime.UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	rows, err := s.db.Query(`
		SELECT s.id, s.tool, s.session_id,
		       COALESCE(NULLIF(s.last_updated_at, ''), NULLIF(s.ingested_at, ''), COALESCE(s.created_at, '')) AS sess_ts,
		       COALESCE((
		           SELECT MAX(m.created_at) FROM messages m
		           WHERE m.tool = s.tool AND m.session_id = s.session_id
		             AND m.kind IN ('user_text', 'assistant_text')
		             AND m.created_at != ''
		       ), '') AS msg_ts
		FROM sessions s
		WHERE COALESCE(NULLIF(s.last_updated_at, ''), NULLIF(s.ingested_at, ''), COALESCE(s.created_at, '')) >= ?
		   OR EXISTS (
		       SELECT 1 FROM messages m
		       WHERE m.tool = s.tool AND m.session_id = s.session_id
		         AND m.kind IN ('user_text', 'assistant_text')
		         AND m.created_at >= ?
		   )
		ORDER BY MAX(
			COALESCE(NULLIF(s.last_updated_at, ''), NULLIF(s.ingested_at, ''), COALESCE(s.created_at, '')),
			COALESCE((
				SELECT MAX(m.created_at) FROM messages m
				WHERE m.tool = s.tool AND m.session_id = s.session_id
				  AND m.kind IN ('user_text', 'assistant_text')
				  AND m.created_at != ''
			), '')
		) DESC
		LIMIT ?`,
		sinceFloor, sinceFloor, limit*2,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list sessions active since: %w", err)
	}
	defer rows.Close()

	var out []SessionKey
	for rows.Next() {
		var k SessionKey
		var sessTS, msgTS string
		if err := rows.Scan(&k.RowID, &k.Tool, &k.SessionID, &sessTS, &msgTS); err != nil {
			return nil, err
		}
		// Prefer latest message timestamp when available; fall back to session timestamp.
		bestTS := sessTS
		var bestTime time.Time
		if t, ok := tryParseRFC3339(msgTS); ok {
			bestTime = t
			bestTS = msgTS
		}
		if t, ok := tryParseRFC3339(sessTS); ok && t.After(bestTime) {
			bestTime = t
			bestTS = sessTS
		}
		if bestTime.IsZero() || bestTime.Before(sinceTime) {
			continue
		}
		k.UpdatedAt = bestTS
		out = append(out, k)
		if len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

func parseRFC3339Any(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02 15:04:05", raw)
}

func tryParseRFC3339(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	t, err := parseRFC3339Any(raw)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

type autoAlignScanner interface {
	Scan(dest ...any) error
}

func scanAutoAlignTurn(sc autoAlignScanner) (AutoAlignTurn, error) {
	var t AutoAlignTurn
	var hD1, hD3, hW1, hW3 int
	err := sc.Scan(
		&t.ID, &t.CycleID, &t.CycleStartedAt, &t.SessionRowID, &t.Tool, &t.SessionID, &t.TurnIdx,
		&t.AgentMessageID, &t.HumanMessageID,
		&t.Status, &t.Mode, &t.Model, &t.WorkType, &t.PrevFailed, &t.Phase, &t.PrevWhy,
		&t.PrevUserExcerpt, &t.AgentExcerpt, &t.SteeringJSON, &t.WhyJSON, &t.AttributionsJSON, &t.EvidenceJSON,
		&t.MatchedTurns, &t.TotalTurns, &t.ActualReplyExcerpt, &t.ActualDType, &t.ActualWhy, &t.ActualSource,
		&hD1, &hD3, &hW1, &hW3,
		&t.PredictedAt, &t.EvaluatedAt, &t.UpdatedAt, &t.Person,
	)
	if err != nil {
		return AutoAlignTurn{}, err
	}
	t.HitDTypeTop1 = hD1 != 0
	t.HitDTypeTop3 = hD3 != 0
	t.HitWhyTop1 = hW1 != 0
	t.HitWhyTop3 = hW3 != 0
	return t, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

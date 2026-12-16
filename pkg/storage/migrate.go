package storage

import (
	"fmt"
)

// legacyMessageBackfillVersion is recorded by backfillLegacyMessages, not by the
// SQL list below. The next SQL migration is 20.
const legacyMessageBackfillVersion = 9

// migrations are applied in order. Each version runs once inside a transaction.
var migrations = []struct {
	version int
	name    string
	sql     string
}{
	{1, "base_capture", `
CREATE TABLE IF NOT EXISTS sessions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    workspace TEXT,
    transcript_path TEXT,
    model TEXT,
    status TEXT,
    extraction_status TEXT DEFAULT 'ok',
    human_id TEXT,
    hook_event TEXT,
    generation_id TEXT,
    commit_sha TEXT,
    pr_number TEXT,
    branch TEXT,
    phase_hint TEXT,
    created_at TEXT,
    last_updated_at TEXT,
    ingested_at TEXT NOT NULL,
    last_synced_at TEXT,
    raw_metadata TEXT,
    UNIQUE(tool, session_id)
);

CREATE TABLE IF NOT EXISTS messages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_rowid INTEGER NOT NULL REFERENCES sessions(id),
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    source_message_id TEXT NOT NULL,
    seq INTEGER NOT NULL DEFAULT 0,
    role TEXT NOT NULL,
    text TEXT,
    created_at TEXT,
    source TEXT NOT NULL,
    tool_name TEXT,
    raw TEXT,
    UNIQUE(tool, session_id, source_message_id)
);

CREATE TABLE IF NOT EXISTS watermarks (
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    last_synced_at TEXT NOT NULL,
    seen_ids TEXT,
    transcript_offset INTEGER DEFAULT 0,
    transcript_file_size INTEGER DEFAULT 0,
    PRIMARY KEY(tool, session_id)
);

CREATE TABLE IF NOT EXISTS artifacts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_rowid INTEGER NOT NULL REFERENCES sessions(id),
    message_id INTEGER REFERENCES messages(id),
    kind TEXT NOT NULL,
    path TEXT,
    content TEXT,
    content_hash TEXT,
    created_at TEXT,
    raw TEXT
);

CREATE TABLE IF NOT EXISTS raw_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    event_id TEXT NOT NULL UNIQUE,
    tool TEXT NOT NULL,
    session_id TEXT,
    payload TEXT NOT NULL,
    payload_hash TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'accepted',
    quarantine_reason TEXT,
    received_at TEXT NOT NULL,
    processed_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_sessions_tool_time ON sessions(tool, last_updated_at);
CREATE INDEX IF NOT EXISTS idx_sessions_workspace ON sessions(workspace);
CREATE INDEX IF NOT EXISTS idx_messages_session ON messages(session_rowid, seq, created_at);
CREATE INDEX IF NOT EXISTS idx_raw_events_tool ON raw_events(tool, received_at);
`},
	{2, "learning_domain", `
CREATE TABLE IF NOT EXISTS episodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_rowid INTEGER NOT NULL REFERENCES sessions(id),
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    human_id TEXT,
    workspace TEXT,
    phase TEXT DEFAULT 'unknown',
    status TEXT DEFAULT 'open',
    playbook_version TEXT,
    export_version TEXT,
    start_msg_id INTEGER,
    end_msg_id INTEGER,
    outcome TEXT DEFAULT 'unknown',
    outcome_confidence REAL DEFAULT 0,
    outcome_evidence_msg_id INTEGER,
    source TEXT DEFAULT 'live',
    created_at TEXT NOT NULL,
    closed_at TEXT,
    UNIQUE(tool, session_id, start_msg_id)
);

CREATE TABLE IF NOT EXISTS episode_outcomes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER NOT NULL REFERENCES episodes(id),
    outcome TEXT NOT NULL,
    confidence REAL DEFAULT 0,
    authority TEXT NOT NULL,
    evidence_msg_id INTEGER,
    evidence_text TEXT,
    source TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS workflow_links (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    from_episode_id INTEGER NOT NULL REFERENCES episodes(id),
    to_episode_id INTEGER NOT NULL REFERENCES episodes(id),
    link_kind TEXT NOT NULL,
    confidence REAL DEFAULT 0,
    evidence TEXT,
    created_at TEXT NOT NULL,
    UNIQUE(from_episode_id, to_episode_id, link_kind)
);

CREATE TABLE IF NOT EXISTS signals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER NOT NULL REFERENCES episodes(id),
    msg_id INTEGER,
    target_msg_id INTEGER,
    kind TEXT NOT NULL,
    severity INTEGER DEFAULT 1,
    evidence TEXT,
    target TEXT,
    confidence REAL DEFAULT 0,
    extractor_version TEXT,
    created_at TEXT NOT NULL,
    UNIQUE(episode_id, msg_id, kind, extractor_version)
);

CREATE TABLE IF NOT EXISTS reflections (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER NOT NULL REFERENCES episodes(id),
    signal_id INTEGER,
    pass TEXT NOT NULL,
    output_json TEXT NOT NULL,
    model TEXT,
    prompt_version TEXT,
    schema_version TEXT,
    created_at TEXT NOT NULL,
    UNIQUE(episode_id, signal_id, pass, prompt_version)
);

CREATE TABLE IF NOT EXISTS bullets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    public_id TEXT NOT NULL UNIQUE,
    layer INTEGER NOT NULL DEFAULT 1,
    scope_human TEXT,
    scope_project TEXT,
    phase TEXT DEFAULT 'any',
    category TEXT,
    trigger_text TEXT NOT NULL,
    content TEXT NOT NULL,
    mechanism TEXT,
    counterfactual TEXT,
    status TEXT DEFAULT 'candidate',
    helpful INTEGER DEFAULT 0,
    harmful INTEGER DEFAULT 0,
    neutral INTEGER DEFAULT 0,
    rederived INTEGER DEFAULT 0,
    parent_bullet_id INTEGER,
    embedding BLOB,
    embedding_model TEXT,
    embedding_version TEXT,
    created_at TEXT NOT NULL,
    last_fired_at TEXT,
    updated_at TEXT
);

CREATE TABLE IF NOT EXISTS bullet_deltas (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    op TEXT NOT NULL,
    bullet_id INTEGER,
    payload_json TEXT NOT NULL,
    source_reflection_id INTEGER,
    source_episode_id INTEGER,
    provenance_json TEXT,
    applied_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS retrievals (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER,
    session_rowid INTEGER,
    msg_id INTEGER,
    bullet_id INTEGER NOT NULL,
    phase TEXT,
    rank INTEGER,
    score REAL,
    channel TEXT DEFAULT 'mcp',
    playbook_version TEXT,
    cited INTEGER DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS retrieval_misses (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER,
    bullet_id INTEGER,
    trigger_match TEXT,
    reason TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS context_snapshots (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    episode_id INTEGER,
    session_rowid INTEGER,
    msg_id INTEGER,
    playbook_version TEXT,
    export_version TEXT,
    branch TEXT,
    commit_sha TEXT,
    skill_list_json TEXT,
    bullet_ids_json TEXT,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS external_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    source TEXT NOT NULL,
    external_id TEXT NOT NULL,
    kind TEXT NOT NULL,
    repo TEXT,
    pr_number TEXT,
    commit_sha TEXT,
    payload TEXT,
    link_status TEXT DEFAULT 'unlinked',
    episode_id INTEGER,
    confidence REAL DEFAULT 0,
    created_at TEXT NOT NULL,
    UNIQUE(source, external_id)
);

CREATE TABLE IF NOT EXISTS external_source_cursors (
    source TEXT NOT NULL,
    cursor_key TEXT NOT NULL,
    cursor_value TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY(source, cursor_key)
);

CREATE TABLE IF NOT EXISTS evaluations (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    freeze_at TEXT NOT NULL,
    playbook_version TEXT,
    metric_json TEXT NOT NULL,
    passed INTEGER DEFAULT 0,
    created_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS learn_config (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_episodes_session ON episodes(session_rowid);
CREATE INDEX IF NOT EXISTS idx_signals_episode ON signals(episode_id);
CREATE INDEX IF NOT EXISTS idx_bullets_status ON bullets(status, layer, phase);
CREATE INDEX IF NOT EXISTS idx_retrievals_episode ON retrievals(episode_id);
CREATE INDEX IF NOT EXISTS idx_external_events_link ON external_events(link_status);
`},
	{3, "jobs", `
CREATE TABLE IF NOT EXISTS jobs (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_type TEXT NOT NULL,
    idempotency_key TEXT NOT NULL,
    payload_json TEXT,
    status TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER DEFAULT 0,
    max_attempts INTEGER DEFAULT 5,
    available_at TEXT NOT NULL,
    leased_until TEXT,
    lease_owner TEXT,
    last_error TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(job_type, idempotency_key)
);

CREATE TABLE IF NOT EXISTS job_attempts (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    job_id INTEGER NOT NULL REFERENCES jobs(id),
    attempt INTEGER NOT NULL,
    status TEXT NOT NULL,
    error TEXT,
    started_at TEXT NOT NULL,
    finished_at TEXT
);

CREATE INDEX IF NOT EXISTS idx_jobs_claim ON jobs(status, available_at);
`},
	{4, "message_blocks", `
ALTER TABLE messages ADD COLUMN kind TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN tool_call_id TEXT NOT NULL DEFAULT '';
ALTER TABLE messages ADD COLUMN is_error INTEGER NOT NULL DEFAULT 0;
ALTER TABLE messages ADD COLUMN payload BLOB;

UPDATE messages SET kind = CASE
    WHEN role = 'user' THEN 'user_text'
    WHEN role = 'tool' THEN 'tool_result'
    WHEN role = 'system' THEN 'system'
    ELSE 'assistant_text'
END WHERE kind = '';

UPDATE messages SET payload = jsonb(json_object(
    'kind', kind,
    'role', role,
    'text', COALESCE(text, ''),
    'tool_name', COALESCE(tool_name, ''),
    'tool_call_id', COALESCE(tool_call_id, '')
)) WHERE payload IS NULL;

CREATE INDEX IF NOT EXISTS idx_messages_kind ON messages(session_rowid, kind);
CREATE INDEX IF NOT EXISTS idx_messages_tool_call ON messages(tool_call_id);
`},
	{5, "drop_external_evidence", `
DELETE FROM job_attempts WHERE job_id IN (
    SELECT id FROM jobs WHERE job_type = 'ingest_external_event'
);
DELETE FROM jobs WHERE job_type = 'ingest_external_event';
DROP TABLE IF EXISTS external_events;
DROP TABLE IF EXISTS external_source_cursors;
`},
	{6, "drop_export_channel", `
DELETE FROM retrievals WHERE channel = 'export';
ALTER TABLE episodes DROP COLUMN export_version;
ALTER TABLE context_snapshots DROP COLUMN export_version;
`},
	{7, "drop_learning_pipeline", `
DROP TABLE IF EXISTS job_attempts;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS reflections;
DROP TABLE IF EXISTS signals;
DROP TABLE IF EXISTS episode_outcomes;
DROP TABLE IF EXISTS workflow_links;
DROP TABLE IF EXISTS retrievals;
DROP TABLE IF EXISTS retrieval_misses;
DROP TABLE IF EXISTS context_snapshots;
DROP TABLE IF EXISTS bullet_deltas;
DROP TABLE IF EXISTS bullets;
DROP TABLE IF EXISTS episodes;
DROP TABLE IF EXISTS evaluations;
DROP TABLE IF EXISTS learn_config;
`},
	{8, "raw_event_retries", `
ALTER TABLE raw_events ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE raw_events ADD COLUMN next_attempt_at TEXT;
ALTER TABLE raw_events ADD COLUMN last_error TEXT;
`},
	{10, "skill_discovery", `
CREATE TABLE skill_proposals (
    key TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    body TEXT NOT NULL,
    evidence TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'proposed',
    edited INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE skill_runs (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    requested INTEGER NOT NULL DEFAULT 0,
    cursor_message_id INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    last_success_at TEXT NOT NULL DEFAULT '',
    next_attempt_at TEXT NOT NULL DEFAULT '',
    armed_at TEXT NOT NULL DEFAULT '',
    resume_tool TEXT NOT NULL DEFAULT '',
    resume_session TEXT NOT NULL DEFAULT '',
    snapshot_id INTEGER NOT NULL DEFAULT 0,
    mode TEXT NOT NULL DEFAULT ''
);

INSERT INTO skill_runs (id, armed_at)
VALUES (1, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'));
`},
	{11, "skill_request_seq", `
ALTER TABLE skill_runs ADD COLUMN request_seq INTEGER NOT NULL DEFAULT 0;
`},
	{12, "skill_run_times", `
ALTER TABLE skill_runs ADD COLUMN started_at TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_runs ADD COLUMN finished_at TEXT NOT NULL DEFAULT '';
`},
	{13, "skill_judged_version", `
ALTER TABLE skill_runs ADD COLUMN judged_version TEXT NOT NULL DEFAULT '';
`},
	{14, "skill_step_outcomes", `
ALTER TABLE skill_proposals ADD COLUMN succeeded_steps INTEGER NOT NULL DEFAULT 0;
ALTER TABLE skill_proposals ADD COLUMN corrected_steps INTEGER NOT NULL DEFAULT 0;
`},
	{15, "skill_verdicts", `
ALTER TABLE skill_proposals ADD COLUMN verdict TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_proposals ADD COLUMN verdict_reason TEXT NOT NULL DEFAULT '';
`},
	{16, "skill_cited_sessions", `
ALTER TABLE skill_proposals ADD COLUMN sessions TEXT NOT NULL DEFAULT '[]';
`},
	{17, "behaviour_analysis", `
CREATE TABLE IF NOT EXISTS behaviour_labels (
    question TEXT NOT NULL,
    key TEXT NOT NULL,
    choice TEXT NOT NULL,
    confidence REAL NOT NULL DEFAULT 0,
    PRIMARY KEY (question, key)
);

CREATE TABLE IF NOT EXISTS behaviour_turns (
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    idx INTEGER NOT NULL,
    started_at TEXT NOT NULL DEFAULT '',
    prev_intent TEXT NOT NULL DEFAULT '',
    intent TEXT NOT NULL DEFAULT '',
    prev_failed INTEGER NOT NULL DEFAULT 0,
    phase TEXT NOT NULL DEFAULT '',
    dtype TEXT NOT NULL DEFAULT '',
    why TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (tool, session_id, idx)
);
CREATE INDEX IF NOT EXISTS idx_behaviour_turns_session ON behaviour_turns(tool, session_id, idx);

CREATE TABLE IF NOT EXISTS behaviour_runs (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    requested INTEGER NOT NULL DEFAULT 0,
    request_seq INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    last_success_at TEXT NOT NULL DEFAULT '',
    sessions_analysed INTEGER NOT NULL DEFAULT 0,
    turns_analysed INTEGER NOT NULL DEFAULT 0,
    summary_json TEXT NOT NULL DEFAULT ''
);

INSERT OR IGNORE INTO behaviour_runs (id) VALUES (1);
`},
	{18, "autoalign", `
CREATE TABLE IF NOT EXISTS autoalign_turns (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_rowid INTEGER NOT NULL DEFAULT 0,
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    turn_idx INTEGER NOT NULL,
    agent_message_id INTEGER NOT NULL DEFAULT 0,
    human_message_id INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'pending',
    mode TEXT NOT NULL DEFAULT 'empirical',
    model TEXT NOT NULL DEFAULT '',
    work_type TEXT NOT NULL DEFAULT '',
    prev_failed INTEGER NOT NULL DEFAULT 0,
    phase TEXT NOT NULL DEFAULT '',
    prev_why TEXT NOT NULL DEFAULT '',
    prev_user_excerpt TEXT NOT NULL DEFAULT '',
    agent_excerpt TEXT NOT NULL DEFAULT '',
    steering_json TEXT NOT NULL DEFAULT '[]',
    why_json TEXT NOT NULL DEFAULT '[]',
    attributions_json TEXT NOT NULL DEFAULT '[]',
    evidence_json TEXT NOT NULL DEFAULT '[]',
    matched_turns INTEGER NOT NULL DEFAULT 0,
    total_turns INTEGER NOT NULL DEFAULT 0,
    actual_reply_excerpt TEXT NOT NULL DEFAULT '',
    actual_dtype TEXT NOT NULL DEFAULT '',
    actual_why TEXT NOT NULL DEFAULT '',
    actual_source TEXT NOT NULL DEFAULT '',
    hit_dtype_top1 INTEGER NOT NULL DEFAULT 0,
    hit_dtype_top3 INTEGER NOT NULL DEFAULT 0,
    hit_why_top1 INTEGER NOT NULL DEFAULT 0,
    hit_why_top3 INTEGER NOT NULL DEFAULT 0,
    predicted_at TEXT NOT NULL DEFAULT '',
    evaluated_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT '',
    UNIQUE(tool, session_id, turn_idx)
);
CREATE INDEX IF NOT EXISTS idx_autoalign_turns_session ON autoalign_turns(tool, session_id, turn_idx);
CREATE INDEX IF NOT EXISTS idx_autoalign_turns_status_updated ON autoalign_turns(status, updated_at DESC);
`},
	{19, "autoalign_cycles", `
CREATE TABLE IF NOT EXISTS autoalign_cycles (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    started_at TEXT NOT NULL,
    ended_at TEXT NOT NULL DEFAULT '',
    sessions_analysed INTEGER NOT NULL DEFAULT 0,
    turns_analysed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_autoalign_cycles_started ON autoalign_cycles(started_at DESC, id DESC);

INSERT INTO autoalign_cycles (started_at, ended_at, sessions_analysed, turns_analysed)
SELECT last_success_at, '', sessions_analysed, turns_analysed
FROM behaviour_runs
WHERE id = 1 AND last_success_at != ''
  AND NOT EXISTS (SELECT 1 FROM autoalign_cycles);

CREATE TABLE autoalign_turns_v2 (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    cycle_id INTEGER NOT NULL DEFAULT 0,
    cycle_started_at TEXT NOT NULL DEFAULT '',
    session_rowid INTEGER NOT NULL DEFAULT 0,
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    turn_idx INTEGER NOT NULL,
    agent_message_id INTEGER NOT NULL DEFAULT 0,
    human_message_id INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'pending',
    mode TEXT NOT NULL DEFAULT 'empirical',
    model TEXT NOT NULL DEFAULT '',
    work_type TEXT NOT NULL DEFAULT '',
    prev_failed INTEGER NOT NULL DEFAULT 0,
    phase TEXT NOT NULL DEFAULT '',
    prev_why TEXT NOT NULL DEFAULT '',
    prev_user_excerpt TEXT NOT NULL DEFAULT '',
    agent_excerpt TEXT NOT NULL DEFAULT '',
    steering_json TEXT NOT NULL DEFAULT '[]',
    why_json TEXT NOT NULL DEFAULT '[]',
    attributions_json TEXT NOT NULL DEFAULT '[]',
    evidence_json TEXT NOT NULL DEFAULT '[]',
    matched_turns INTEGER NOT NULL DEFAULT 0,
    total_turns INTEGER NOT NULL DEFAULT 0,
    actual_reply_excerpt TEXT NOT NULL DEFAULT '',
    actual_dtype TEXT NOT NULL DEFAULT '',
    actual_why TEXT NOT NULL DEFAULT '',
    actual_source TEXT NOT NULL DEFAULT '',
    hit_dtype_top1 INTEGER NOT NULL DEFAULT 0,
    hit_dtype_top3 INTEGER NOT NULL DEFAULT 0,
    hit_why_top1 INTEGER NOT NULL DEFAULT 0,
    hit_why_top3 INTEGER NOT NULL DEFAULT 0,
    predicted_at TEXT NOT NULL DEFAULT '',
    evaluated_at TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT '',
    UNIQUE(cycle_id, tool, session_id, turn_idx)
);

INSERT INTO autoalign_turns_v2 (
    id, cycle_id, cycle_started_at, session_rowid, tool, session_id, turn_idx,
    agent_message_id, human_message_id, status, mode, model, work_type, prev_failed, phase, prev_why,
    prev_user_excerpt, agent_excerpt, steering_json, why_json, attributions_json, evidence_json,
    matched_turns, total_turns, actual_reply_excerpt, actual_dtype, actual_why, actual_source,
    hit_dtype_top1, hit_dtype_top3, hit_why_top1, hit_why_top3, predicted_at, evaluated_at, updated_at
)
SELECT
    id,
    COALESCE((SELECT id FROM autoalign_cycles ORDER BY id DESC LIMIT 1), 0),
    COALESCE((SELECT started_at FROM autoalign_cycles ORDER BY id DESC LIMIT 1), ''),
    session_rowid, tool, session_id, turn_idx,
    agent_message_id, human_message_id, status, mode, model, work_type, prev_failed, phase, prev_why,
    prev_user_excerpt, agent_excerpt, steering_json, why_json, attributions_json, evidence_json,
    matched_turns, total_turns, actual_reply_excerpt, actual_dtype, actual_why, actual_source,
    hit_dtype_top1, hit_dtype_top3, hit_why_top1, hit_why_top3, predicted_at, evaluated_at, updated_at
FROM autoalign_turns;

DROP TABLE autoalign_turns;
ALTER TABLE autoalign_turns_v2 RENAME TO autoalign_turns;
CREATE INDEX IF NOT EXISTS idx_autoalign_turns_cycle_session ON autoalign_turns(cycle_id, tool, session_id, turn_idx);
CREATE INDEX IF NOT EXISTS idx_autoalign_turns_cycle_status ON autoalign_turns(cycle_id, status, updated_at DESC);
`},
	{20, "session_telemetry", `
ALTER TABLE sessions ADD COLUMN remote_session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN account_uuid TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN user_email TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN org_id TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN entrypoint TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN terminal_type TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN api_provider TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN plan TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN seat_type TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN cost_usd_micros INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN cache_creation_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN api_requests INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN api_errors INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN tool_rejections INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sessions ADD COLUMN telemetry_last_seen_at TEXT NOT NULL DEFAULT '';

-- Telemetry for a session that has no sessions row yet. UpsertSession moves
-- it onto the row when the hook or bridge stores the session.
CREATE TABLE IF NOT EXISTS session_telemetry_pending (
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    account_id TEXT NOT NULL DEFAULT '',
    remote_session_id TEXT NOT NULL DEFAULT '',
    account_uuid TEXT NOT NULL DEFAULT '',
    user_email TEXT NOT NULL DEFAULT '',
    org_id TEXT NOT NULL DEFAULT '',
    entrypoint TEXT NOT NULL DEFAULT '',
    terminal_type TEXT NOT NULL DEFAULT '',
    api_provider TEXT NOT NULL DEFAULT '',
    plan TEXT NOT NULL DEFAULT '',
    seat_type TEXT NOT NULL DEFAULT '',
    cost_usd_micros INTEGER NOT NULL DEFAULT 0,
    input_tokens INTEGER NOT NULL DEFAULT 0,
    output_tokens INTEGER NOT NULL DEFAULT 0,
    cache_read_tokens INTEGER NOT NULL DEFAULT 0,
    cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
    api_requests INTEGER NOT NULL DEFAULT 0,
    api_errors INTEGER NOT NULL DEFAULT 0,
    tool_rejections INTEGER NOT NULL DEFAULT 0,
    telemetry_last_seen_at TEXT NOT NULL DEFAULT '',
    received_at TEXT NOT NULL,
    PRIMARY KEY (tool, session_id)
);
CREATE INDEX IF NOT EXISTS idx_session_telemetry_pending_received ON session_telemetry_pending(received_at);

-- Counted telemetry events, so a retried export is not counted twice.
-- Written, never read for display.
CREATE TABLE IF NOT EXISTS telemetry_seen (
    tool TEXT NOT NULL,
    session_id TEXT NOT NULL,
    dedupe_key TEXT NOT NULL,
    seen_at TEXT NOT NULL,
    PRIMARY KEY (tool, session_id, dedupe_key)
);
CREATE INDEX IF NOT EXISTS idx_telemetry_seen_at ON telemetry_seen(seen_at);
`},
	{21, "session_origin", `
-- cloud: posted to /api/v1/ingest from another machine. Empty: captured here.
ALTER TABLE sessions ADD COLUMN origin TEXT NOT NULL DEFAULT '';
-- Only a Claude Code cloud session has a remote session id.
UPDATE sessions SET origin = 'cloud' WHERE remote_session_id <> '';
`},
	{22, "behaviour_people", `
-- person is a pkg/people key ("person:<name>", "email:<email>", "account:<id>",
-- or "unknown"), set when a behaviour pass or AutoAlign writes the row.
ALTER TABLE behaviour_turns ADD COLUMN person TEXT NOT NULL DEFAULT '';
ALTER TABLE autoalign_turns ADD COLUMN person TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_autoalign_turns_cycle_person ON autoalign_turns(cycle_id, person);

-- One behaviour summary per person, replaced by every pass.
CREATE TABLE IF NOT EXISTS behaviour_people (
    person TEXT PRIMARY KEY,
    name TEXT NOT NULL DEFAULT '',
    listed INTEGER NOT NULL DEFAULT 0,
    sessions INTEGER NOT NULL DEFAULT 0,
    turns INTEGER NOT NULL DEFAULT 0,
    summary_json TEXT NOT NULL DEFAULT ''
);

-- Rows from earlier passes have no person; ask for a pass that sets them.
UPDATE behaviour_runs SET requested = 1, request_seq = request_seq + 1
WHERE id = 1 AND last_success_at != '';
`},
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at TEXT NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("storage: create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		if m.version == legacyMessageBackfillVersion {
			return fmt.Errorf("storage: migration version %d is reserved for the legacy message backfill", m.version)
		}
		var exists int
		err := s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err != nil {
			return fmt.Errorf("storage: check migration %d: %w", m.version, err)
		}
		if exists > 0 {
			continue
		}
		tx, err := s.db.Begin()
		if err != nil {
			return fmt.Errorf("storage: begin migration %d: %w", m.version, err)
		}
		if _, err := tx.Exec(m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.Exec(
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, datetime('now'))`,
			m.version, m.name,
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("storage: record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("storage: commit migration %d: %w", m.version, err)
		}
	}
	if err := s.ensureLegacyCaptureColumns(); err != nil {
		return err
	}
	if err := s.backfillLegacyMessages(); err != nil {
		return err
	}
	var pending int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = 'session_telemetry_pending'`).Scan(&pending); err != nil {
		return fmt.Errorf("storage: check telemetry tables: %w", err)
	}
	s.telemetryReady = pending > 0
	return nil
}

// ensureLegacyCaptureColumns upgrades older capture-only DBs that were created
// before source_message_id/seq and session metadata columns existed.
// CREATE IF NOT EXISTS migrations do not alter existing tables.
func (s *Store) ensureLegacyCaptureColumns() error {
	sessionCols := []struct{ name, def string }{
		{"extraction_status", "TEXT DEFAULT 'ok'"},
		{"human_id", "TEXT"},
		{"hook_event", "TEXT"},
		{"generation_id", "TEXT"},
		{"commit_sha", "TEXT"},
		{"pr_number", "TEXT"},
		{"branch", "TEXT"},
		{"phase_hint", "TEXT"},
	}
	for _, c := range sessionCols {
		if err := s.addColumnIfMissing("sessions", c.name, c.def); err != nil {
			return err
		}
	}
	msgCols := []struct{ name, def string }{
		{"source_message_id", "TEXT"},
		{"seq", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, c := range msgCols {
		if err := s.addColumnIfMissing("messages", c.name, c.def); err != nil {
			return err
		}
	}
	return nil
}

// backfillLegacyMessages rewrites rows that predate source_message_id, seq, and
// session_rowid. Each statement scans the whole messages table, so it is recorded
// in schema_migrations and does not run again on later opens.
func (s *Store) backfillLegacyMessages() error {
	var done int
	if err := s.db.QueryRow(`SELECT COUNT(1) FROM schema_migrations WHERE version = ?`, legacyMessageBackfillVersion).Scan(&done); err != nil {
		return fmt.Errorf("storage: check legacy message backfill: %w", err)
	}
	if done > 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("storage: begin legacy message backfill: %w", err)
	}
	if _, err := tx.Exec(`
		UPDATE messages
		SET source_message_id = 'legacy-' || id
		WHERE source_message_id IS NULL OR source_message_id = ''
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: backfill source_message_id: %w", err)
	}
	if _, err := tx.Exec(`
		UPDATE messages
		SET seq = id
		WHERE seq = 0 OR seq IS NULL
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: backfill seq: %w", err)
	}
	if _, err := tx.Exec(`
		UPDATE messages
		SET session_rowid = (
			SELECT s.id FROM sessions s
			WHERE s.tool = messages.tool AND s.session_id = messages.session_id
		)
		WHERE session_rowid = 0 OR session_rowid IS NULL
	`); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: backfill session_rowid: %w", err)
	}
	if _, err := tx.Exec(
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, datetime('now'))`,
		legacyMessageBackfillVersion, "legacy_message_identity",
	); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: record legacy message backfill: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit legacy message backfill: %w", err)
	}
	return nil
}

func (s *Store) addColumnIfMissing(table, name, def string) error {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return fmt.Errorf("storage: pragma %s: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var colName, colType string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &colName, &colType, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if colName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + name + ` ` + def)
	if err != nil {
		return fmt.Errorf("storage: add column %s.%s: %w", table, name, err)
	}
	return nil
}

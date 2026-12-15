package storage

import (
	"database/sql"
	"fmt"
	"sort"
	"time"
)

// TelemetryEvent is one OpenTelemetry observation, ready to merge onto a
// session. pkg/telemetry builds these; storage does not know any agent's
// attribute names.
type TelemetryEvent struct {
	Tool      string
	SessionID string
	// DedupeKey is set on events that add to a counter. A key already stored
	// for the session adds nothing.
	DedupeKey string
	At        string // RFC 3339; empty when the export had no time

	// AccountID is stored as sessions.human_id when that is empty.
	AccountID       string
	RemoteSessionID string
	AccountUUID     string
	Email           string
	OrgID           string
	Entrypoint      string
	TerminalType    string
	APIProvider     string
	Plan            string
	SeatType        string

	CostMicros          int64
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	APIRequests         int64
	APIErrors           int64
	ToolRejections      int64
}

// SessionTelemetry is the telemetry stored on a session row.
type SessionTelemetry struct {
	RemoteSessionID     string
	AccountUUID         string
	Email               string
	OrgID               string
	Entrypoint          string
	TerminalType        string
	APIProvider         string
	Plan                string
	SeatType            string
	CostMicros          int64
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	APIRequests         int64
	APIErrors           int64
	ToolRejections      int64
	LastSeenAt          string
}

// Empty reports whether no telemetry has been stored.
func (t SessionTelemetry) Empty() bool {
	return t.LastSeenAt == ""
}

// TelemetryRetention is how long dedupe keys and unclaimed pending telemetry
// are kept. Exporters retry for minutes, and a session's hook or bridge post
// arrives within its first turn.
const TelemetryRetention = 7 * 24 * time.Hour

// telemetryDelta is the merged change for one session.
type telemetryDelta struct {
	tool, sessionID string
	TelemetryEvent
}

// ApplyTelemetry merges events onto their sessions in one transaction.
//
// Identity fields replace stored ones when they are not empty. The account
// id fills sessions.human_id only when it is empty, so an id from a hook is
// never overwritten. Counters add up; an event whose DedupeKey was already
// stored adds nothing. A session with no row yet is kept in
// session_telemetry_pending until UpsertSession creates it. It returns how
// many sessions changed.
func (s *Store) ApplyTelemetry(events []TelemetryEvent, now time.Time) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	nowStr := now.UTC().Format(time.RFC3339Nano)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("storage: begin telemetry: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	deltas := map[string]*telemetryDelta{}
	var order []string
	for _, ev := range events {
		if ev.Tool == "" || ev.SessionID == "" {
			continue
		}
		if ev.DedupeKey != "" {
			res, err := tx.Exec(`
				INSERT OR IGNORE INTO telemetry_seen (tool, session_id, dedupe_key, seen_at)
				VALUES (?, ?, ?, ?)
			`, ev.Tool, ev.SessionID, ev.DedupeKey, nowStr)
			if err != nil {
				return 0, fmt.Errorf("storage: record telemetry key: %w", err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				ev = withoutCounters(ev)
			}
		}
		key := ev.Tool + "\x00" + ev.SessionID
		d, ok := deltas[key]
		if !ok {
			d = &telemetryDelta{tool: ev.Tool, sessionID: ev.SessionID}
			deltas[key] = d
			order = append(order, key)
		}
		mergeEvent(&d.TelemetryEvent, ev, nowStr)
	}

	for _, key := range order {
		d := deltas[key]
		applied, err := applyToSession(tx, d.tool, d.sessionID, d.TelemetryEvent)
		if err != nil {
			return 0, err
		}
		if !applied {
			if err := addPending(tx, d.tool, d.sessionID, d.TelemetryEvent, nowStr); err != nil {
				return 0, err
			}
		}
	}

	cutoff := now.Add(-TelemetryRetention).UTC().Format(time.RFC3339Nano)
	if _, err := tx.Exec(`DELETE FROM telemetry_seen WHERE seen_at < ?`, cutoff); err != nil {
		return 0, fmt.Errorf("storage: prune telemetry keys: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM session_telemetry_pending WHERE received_at < ?`, cutoff); err != nil {
		return 0, fmt.Errorf("storage: prune pending telemetry: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("storage: commit telemetry: %w", err)
	}
	return len(order), nil
}

func withoutCounters(ev TelemetryEvent) TelemetryEvent {
	ev.CostMicros, ev.InputTokens, ev.OutputTokens = 0, 0, 0
	ev.CacheReadTokens, ev.CacheCreationTokens = 0, 0
	ev.APIRequests, ev.APIErrors, ev.ToolRejections = 0, 0, 0
	return ev
}

// mergeEvent folds ev into d: later non-empty identity wins, counters add,
// and At keeps the latest time.
func mergeEvent(d *TelemetryEvent, ev TelemetryEvent, now string) {
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&d.AccountID, ev.AccountID)
	set(&d.RemoteSessionID, ev.RemoteSessionID)
	set(&d.AccountUUID, ev.AccountUUID)
	set(&d.Email, ev.Email)
	set(&d.OrgID, ev.OrgID)
	set(&d.Entrypoint, ev.Entrypoint)
	set(&d.TerminalType, ev.TerminalType)
	set(&d.APIProvider, ev.APIProvider)
	set(&d.Plan, ev.Plan)
	set(&d.SeatType, ev.SeatType)
	d.CostMicros += ev.CostMicros
	d.InputTokens += ev.InputTokens
	d.OutputTokens += ev.OutputTokens
	d.CacheReadTokens += ev.CacheReadTokens
	d.CacheCreationTokens += ev.CacheCreationTokens
	d.APIRequests += ev.APIRequests
	d.APIErrors += ev.APIErrors
	d.ToolRejections += ev.ToolRejections
	at := ev.At
	if at == "" {
		at = now
	}
	if at > d.At {
		d.At = at
	}
}

const sessionTelemetrySet = `
	human_id = CASE WHEN COALESCE(human_id, '') = '' THEN ? ELSE human_id END,
	remote_session_id = COALESCE(NULLIF(?, ''), remote_session_id),
	account_uuid = COALESCE(NULLIF(?, ''), account_uuid),
	user_email = COALESCE(NULLIF(?, ''), user_email),
	org_id = COALESCE(NULLIF(?, ''), org_id),
	entrypoint = COALESCE(NULLIF(?, ''), entrypoint),
	terminal_type = COALESCE(NULLIF(?, ''), terminal_type),
	api_provider = COALESCE(NULLIF(?, ''), api_provider),
	plan = COALESCE(NULLIF(?, ''), plan),
	seat_type = COALESCE(NULLIF(?, ''), seat_type),
	cost_usd_micros = cost_usd_micros + ?,
	input_tokens = input_tokens + ?,
	output_tokens = output_tokens + ?,
	cache_read_tokens = cache_read_tokens + ?,
	cache_creation_tokens = cache_creation_tokens + ?,
	api_requests = api_requests + ?,
	api_errors = api_errors + ?,
	tool_rejections = tool_rejections + ?,
	telemetry_last_seen_at = MAX(telemetry_last_seen_at, ?)`

func sessionTelemetryArgs(d TelemetryEvent) []any {
	return []any{
		d.AccountID, d.RemoteSessionID, d.AccountUUID, d.Email, d.OrgID,
		d.Entrypoint, d.TerminalType, d.APIProvider, d.Plan, d.SeatType,
		d.CostMicros, d.InputTokens, d.OutputTokens, d.CacheReadTokens, d.CacheCreationTokens,
		d.APIRequests, d.APIErrors, d.ToolRejections, d.At,
	}
}

// applyToSession merges d onto an existing session row. It reports false when
// the row does not exist.
func applyToSession(tx *sql.Tx, tool, sessionID string, d TelemetryEvent) (bool, error) {
	// human_id is set only while it is empty, so a hook's id is kept.
	args := append(sessionTelemetryArgs(d), tool, sessionID)
	res, err := tx.Exec(`UPDATE sessions SET `+sessionTelemetrySet+` WHERE tool = ? AND session_id = ?`, args...)
	if err != nil {
		return false, fmt.Errorf("storage: apply telemetry: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("storage: apply telemetry rows: %w", err)
	}
	return n > 0, nil
}

func addPending(tx *sql.Tx, tool, sessionID string, d TelemetryEvent, now string) error {
	_, err := tx.Exec(`
		INSERT INTO session_telemetry_pending (
			tool, session_id, account_id, remote_session_id, account_uuid, user_email, org_id,
			entrypoint, terminal_type, api_provider, plan, seat_type,
			cost_usd_micros, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens,
			api_requests, api_errors, tool_rejections, telemetry_last_seen_at, received_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tool, session_id) DO UPDATE SET
			account_id = COALESCE(NULLIF(excluded.account_id, ''), account_id),
			remote_session_id = COALESCE(NULLIF(excluded.remote_session_id, ''), remote_session_id),
			account_uuid = COALESCE(NULLIF(excluded.account_uuid, ''), account_uuid),
			user_email = COALESCE(NULLIF(excluded.user_email, ''), user_email),
			org_id = COALESCE(NULLIF(excluded.org_id, ''), org_id),
			entrypoint = COALESCE(NULLIF(excluded.entrypoint, ''), entrypoint),
			terminal_type = COALESCE(NULLIF(excluded.terminal_type, ''), terminal_type),
			api_provider = COALESCE(NULLIF(excluded.api_provider, ''), api_provider),
			plan = COALESCE(NULLIF(excluded.plan, ''), plan),
			seat_type = COALESCE(NULLIF(excluded.seat_type, ''), seat_type),
			cost_usd_micros = cost_usd_micros + excluded.cost_usd_micros,
			input_tokens = input_tokens + excluded.input_tokens,
			output_tokens = output_tokens + excluded.output_tokens,
			cache_read_tokens = cache_read_tokens + excluded.cache_read_tokens,
			cache_creation_tokens = cache_creation_tokens + excluded.cache_creation_tokens,
			api_requests = api_requests + excluded.api_requests,
			api_errors = api_errors + excluded.api_errors,
			tool_rejections = tool_rejections + excluded.tool_rejections,
			telemetry_last_seen_at = MAX(telemetry_last_seen_at, excluded.telemetry_last_seen_at),
			received_at = excluded.received_at
	`,
		tool, sessionID, d.AccountID, d.RemoteSessionID, d.AccountUUID, d.Email, d.OrgID,
		d.Entrypoint, d.TerminalType, d.APIProvider, d.Plan, d.SeatType,
		d.CostMicros, d.InputTokens, d.OutputTokens, d.CacheReadTokens, d.CacheCreationTokens,
		d.APIRequests, d.APIErrors, d.ToolRejections, d.At, now,
	)
	if err != nil {
		return fmt.Errorf("storage: keep pending telemetry: %w", err)
	}
	return nil
}

// claimPendingTelemetry moves pending telemetry onto the session row that
// now exists. It runs inside UpsertSession's transaction.
func claimPendingTelemetry(tx *sql.Tx, tool, sessionID string) error {
	var d TelemetryEvent
	err := tx.QueryRow(`
		SELECT account_id, remote_session_id, account_uuid, user_email, org_id,
			entrypoint, terminal_type, api_provider, plan, seat_type,
			cost_usd_micros, input_tokens, output_tokens, cache_read_tokens, cache_creation_tokens,
			api_requests, api_errors, tool_rejections, telemetry_last_seen_at
		FROM session_telemetry_pending WHERE tool = ? AND session_id = ?
	`, tool, sessionID).Scan(
		&d.AccountID, &d.RemoteSessionID, &d.AccountUUID, &d.Email, &d.OrgID,
		&d.Entrypoint, &d.TerminalType, &d.APIProvider, &d.Plan, &d.SeatType,
		&d.CostMicros, &d.InputTokens, &d.OutputTokens, &d.CacheReadTokens, &d.CacheCreationTokens,
		&d.APIRequests, &d.APIErrors, &d.ToolRejections, &d.At,
	)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return fmt.Errorf("storage: read pending telemetry: %w", err)
	}
	if _, err := applyToSession(tx, tool, sessionID, d); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM session_telemetry_pending WHERE tool = ? AND session_id = ?`, tool, sessionID); err != nil {
		return fmt.Errorf("storage: clear pending telemetry: %w", err)
	}
	return nil
}

// GetSessionTelemetry returns the telemetry stored on a session row, or nil
// when the row does not exist.
func (s *Store) GetSessionTelemetry(rowid int64) (*SessionTelemetry, error) {
	var t SessionTelemetry
	err := s.db.QueryRow(`
		SELECT remote_session_id, account_uuid, user_email, org_id, entrypoint, terminal_type,
			api_provider, plan, seat_type, cost_usd_micros, input_tokens, output_tokens,
			cache_read_tokens, cache_creation_tokens, api_requests, api_errors, tool_rejections,
			telemetry_last_seen_at
		FROM sessions WHERE id = ?
	`, rowid).Scan(
		&t.RemoteSessionID, &t.AccountUUID, &t.Email, &t.OrgID, &t.Entrypoint, &t.TerminalType,
		&t.APIProvider, &t.Plan, &t.SeatType, &t.CostMicros, &t.InputTokens, &t.OutputTokens,
		&t.CacheReadTokens, &t.CacheCreationTokens, &t.APIRequests, &t.APIErrors, &t.ToolRejections,
		&t.LastSeenAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: get session telemetry: %w", err)
	}
	return &t, nil
}

// PendingTelemetrySessions lists sessions with telemetry and no row yet,
// for tests and diagnostics.
func (s *Store) PendingTelemetrySessions() ([]string, error) {
	rows, err := s.db.Query(`SELECT tool || ' ' || session_id FROM session_telemetry_pending`)
	if err != nil {
		return nil, fmt.Errorf("storage: list pending telemetry: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	sort.Strings(out)
	return out, rows.Err()
}

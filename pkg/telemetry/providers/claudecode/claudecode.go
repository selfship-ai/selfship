// Package claudecode maps Claude Code's OpenTelemetry log events.
//
// Claude Code puts identity on every event's attributes, not on the
// resource, so any event, including startup and shutdown events, carries the
// account. Only the attributes named here are read: prompt, response and tool
// input attributes are never touched.
//
// Reference: https://code.claude.com/docs/en/monitoring-usage
package claudecode

import (
	"math"
	"strings"

	"github.com/selfship-ai/selfship/pkg/telemetry"
)

// Name is the pkg/extract tool name Claude Code sessions are stored under.
const Name = "claude_code"

const (
	serviceName = "claude-code"
	scopeName   = "com.anthropic.claude_code.events"
	bodyPrefix  = "claude_code."

	// slackEntrypoint runs under the organisation's shared service identity.
	slackEntrypoint = "claude-in-slack"
)

func init() { telemetry.Register(Provider{}) }

// Provider is the Claude Code telemetry provider.
type Provider struct{}

// Name implements telemetry.Provider.
func (Provider) Name() string { return Name }

// Match implements telemetry.Provider.
func (Provider) Match(res telemetry.Resource, scope telemetry.Scope) bool {
	return res.Attrs.Str("service.name") == serviceName || scope.Name == scopeName
}

// Map implements telemetry.Provider.
func (Provider) Map(rec telemetry.Record) ([]telemetry.Observation, error) {
	a := rec.Attrs
	sessionID := a.Str("session.id")
	if sessionID == "" {
		return nil, nil
	}
	name := eventName(rec)
	at := rec.Time
	if ts := a.Str("event.timestamp"); ts != "" {
		if t, err := parseTime(ts); err == nil {
			at = t
		}
	}

	obs := telemetry.Observation{
		Keys: telemetry.JoinKeys{
			Tool:            Name,
			SessionID:       sessionID,
			RemoteSessionID: a.Str("ccr.session.id"),
			PromptID:        a.Str("prompt.id"),
			ToolCallID:      a.Str("tool_use_id"),
		},
		At:       at,
		Identity: identity(a),
	}

	switch name {
	case "api_request":
		obs.APICall = &telemetry.APICall{
			Model:               a.Str("model"),
			QuerySource:         a.Str("query_source"),
			InputTokens:         intAttr(a, "input_tokens"),
			OutputTokens:        intAttr(a, "output_tokens"),
			CacheReadTokens:     intAttr(a, "cache_read_tokens"),
			CacheCreationTokens: intAttr(a, "cache_creation_tokens"),
			CostMicros:          costMicros(a),
			DurationMs:          intAttr(a, "duration_ms"),
			Status:              telemetry.APICallOK,
		}
	case "api_error":
		obs.APICall = &telemetry.APICall{
			Model:      a.Str("model"),
			DurationMs: intAttr(a, "duration_ms"),
			Status:     telemetry.APICallError,
		}
	case "tool_decision":
		obs.ToolDecision = &telemetry.ToolDecision{
			ToolName: a.Str("tool_name"),
			Decision: strings.ToLower(a.Str("decision")),
			Source:   a.Str("source"),
		}
	case "tool_result":
		ok, _ := a.Bool("success")
		obs.ToolResult = &telemetry.ToolResult{
			ToolName:   a.Str("tool_name"),
			Success:    ok,
			DurationMs: intAttr(a, "duration_ms"),
		}
	}
	if obs.APICall != nil || obs.ToolDecision != nil {
		obs.DedupeKey = dedupeKey(name, a)
	}
	return []telemetry.Observation{obs}, nil
}

// eventName prefers the event.name attribute and falls back to the record
// body, which is "claude_code.<name>".
func eventName(rec telemetry.Record) string {
	if n := rec.Attrs.Str("event.name"); n != "" {
		return n
	}
	return strings.TrimPrefix(strings.TrimSpace(rec.Body), bodyPrefix)
}

func identity(a telemetry.Attrs) *telemetry.Identity {
	id := &telemetry.Identity{
		AccountID:    a.Str("user.account_id"),
		AccountUUID:  a.Str("user.account_uuid"),
		Email:        a.Str("user.email"),
		OrgID:        a.Str("organization.id"),
		Entrypoint:   a.Str("app.entrypoint"),
		TerminalType: a.Str("terminal.type"),
		APIProvider:  a.Str("anthropic.provider"),
		Plan:         a.Str("anthropic.plan"),
		SeatType:     a.Str("anthropic.seat_type"),
	}
	switch {
	case id.Entrypoint == slackEntrypoint:
		id.AuthKind = telemetry.AuthAgent
	case id.AccountID == "" && id.AccountUUID == "":
		id.AuthKind = telemetry.AuthNone
	default:
		id.AuthKind = telemetry.AuthUser
	}
	return id
}

// dedupeKey names one event across retries. event.sequence restarts when a
// session is resumed in a new process, so the timestamp is part of the key.
func dedupeKey(name string, a telemetry.Attrs) string {
	seq := a.Str("event.sequence")
	ts := a.Str("event.timestamp")
	if seq == "" && ts == "" {
		return ""
	}
	return name + "|" + seq + "|" + ts
}

func intAttr(a telemetry.Attrs, key string) int64 {
	n, _ := a.Int(key)
	return n
}

// costMicros prefers the exact integer cost and falls back to the float.
func costMicros(a telemetry.Attrs) int64 {
	if n, ok := a.Int("cost_usd_micros"); ok {
		return n
	}
	if f, ok := a.Float("cost_usd"); ok {
		return int64(math.Round(f * 1e6))
	}
	return 0
}

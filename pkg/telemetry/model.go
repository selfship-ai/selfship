package telemetry

import (
	"time"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// JoinKeys tie an observation to stored sessions and messages.
type JoinKeys struct {
	// Tool is the pkg/extract tool name, such as "claude_code". With
	// SessionID it is the sessions row the observation belongs to.
	Tool      string
	SessionID string
	// RemoteSessionID is the cloud session that outlives a /clear.
	RemoteSessionID string
	PromptID        string
	ToolCallID      string
}

// AuthKind says whose identity an Identity carries.
type AuthKind string

const (
	// AuthUser is a person's account.
	AuthUser AuthKind = "user"
	// AuthAgent is a shared service identity, such as a Slack integration.
	// It does not name the person who started the session.
	AuthAgent AuthKind = "agent"
	// AuthNone means the export named no account, as with an API key or a
	// cloud provider's model access.
	AuthNone AuthKind = "none"
)

// Identity is who and where a session ran.
type Identity struct {
	AccountID    string
	AccountUUID  string
	Email        string
	OrgID        string
	Entrypoint   string
	TerminalType string
	APIProvider  string
	Plan         string
	SeatType     string
	AuthKind     AuthKind
}

// APICallStatus is the outcome of one model request.
type APICallStatus string

const (
	APICallOK    APICallStatus = "ok"
	APICallError APICallStatus = "error"
)

// APICall is one model request.
type APICall struct {
	Model               string
	QuerySource         string
	InputTokens         int64
	OutputTokens        int64
	CacheReadTokens     int64
	CacheCreationTokens int64
	CostMicros          int64
	DurationMs          int64
	Status              APICallStatus
}

// ToolDecision is a permission decision on one tool call.
type ToolDecision struct {
	ToolName string
	Decision string // accept | reject
	Source   string
}

// ToolResult is the outcome of one tool call. It carries no tool output.
type ToolResult struct {
	ToolName   string
	Success    bool
	DurationMs int64
}

// Observation is what a provider made of one record. Identity may ride along
// with any of the other parts.
type Observation struct {
	Keys JoinKeys
	At   time.Time
	// DedupeKey identifies the event across exporter retries. A provider
	// must set it on every observation that adds to a counter.
	DedupeKey    string
	Identity     *Identity
	APICall      *APICall
	ToolDecision *ToolDecision
	ToolResult   *ToolResult
}

// Events turns observations into storage rows. An observation with no
// session is dropped.
func Events(obs []Observation) []storage.TelemetryEvent {
	out := make([]storage.TelemetryEvent, 0, len(obs))
	for _, o := range obs {
		if o.Keys.Tool == "" || o.Keys.SessionID == "" {
			continue
		}
		ev := storage.TelemetryEvent{
			Tool:            o.Keys.Tool,
			SessionID:       o.Keys.SessionID,
			RemoteSessionID: o.Keys.RemoteSessionID,
		}
		if !o.At.IsZero() {
			ev.At = o.At.UTC().Format(time.RFC3339Nano)
		}
		if id := o.Identity; id != nil {
			ev.Entrypoint = id.Entrypoint
			ev.TerminalType = id.TerminalType
			ev.APIProvider = id.APIProvider
			ev.OrgID = id.OrgID
			// A shared service identity does not say who started the
			// session, so its account is not stored as the session's person.
			if id.AuthKind == AuthUser {
				ev.AccountID = id.AccountID
				ev.AccountUUID = id.AccountUUID
				ev.Email = id.Email
				ev.Plan = id.Plan
				ev.SeatType = id.SeatType
			}
		}
		counted := false
		if c := o.APICall; c != nil {
			counted = true
			switch c.Status {
			case APICallError:
				ev.APIErrors = 1
			default:
				ev.APIRequests = 1
				ev.InputTokens = c.InputTokens
				ev.OutputTokens = c.OutputTokens
				ev.CacheReadTokens = c.CacheReadTokens
				ev.CacheCreationTokens = c.CacheCreationTokens
				ev.CostMicros = c.CostMicros
			}
		}
		if d := o.ToolDecision; d != nil {
			counted = true
			if d.Decision == "reject" {
				ev.ToolRejections = 1
			}
		}
		if counted {
			if o.DedupeKey == "" {
				// Without a key a retried batch would be counted twice.
				continue
			}
			ev.DedupeKey = o.DedupeKey
		}
		out = append(out, ev)
	}
	return out
}

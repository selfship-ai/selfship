package cursor

import (
	"encoding/json"
	"time"
)

// Role identifies who sent a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleSystem    Role = "system"
	RoleTool      Role = "tool"
)

// Message is one canonical block from a Cursor transcript or bubble.
type Message struct {
	ID         string          `json:"id"`
	Role       Role            `json:"role"`
	Kind       string          `json:"kind,omitempty"`
	Text       string          `json:"text"`
	ToolName   string          `json:"toolName,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	Source     string          `json:"source,omitempty"`
	Raw        json.RawMessage `json:"raw,omitempty"`
}

// Composer is metadata for a Cursor chat session.
type Composer struct {
	ID            string    `json:"composerId"`
	Name          string    `json:"name"`
	Workspace     string    `json:"workspace,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	LastUpdatedAt time.Time `json:"lastUpdatedAt"`
	UnifiedMode   string    `json:"unifiedMode,omitempty"`
	HeaderCount   int       `json:"headerCount,omitempty"`
}

// SessionDump is the JSON output for dump/sync commands.
type SessionDump struct {
	ComposerID string    `json:"composerId"`
	Name       string    `json:"name"`
	Workspace  string    `json:"workspace,omitempty"`
	Source     string    `json:"source"`
	Messages   []Message `json:"messages"`
}

// ListOptions filters composer discovery.
type ListOptions struct {
	Workspace string
	Since     time.Time
	Until     time.Time
	Full      bool
	// Paths is the Cursor user directory. When the global database has no
	// composerHeaders table, discovery also reads the per-workspace indexes there.
	Paths Paths
}

// FetchOptions controls message extraction.
type FetchOptions struct {
	Since  time.Time
	Until  time.Time
	Source string // "sqlite", "transcript", "both"
}

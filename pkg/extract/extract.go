package extract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// ErrUnsupported indicates the extractor is not implemented for this tool.
var ErrUnsupported = errors.New("extractor unsupported")

// Result holds extracted messages and updated watermark state.
type Result struct {
	Messages       []storage.Message
	Artifacts      []storage.Artifact
	Watermark      storage.Watermark
	PartialFailure bool
	Status         string // ok | partial | unsupported | failed
}

// Extractor is the interface each tool extractor implements.
type Extractor interface {
	Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error)
}

// GetExtractor returns the extractor for a given tool name, or nil if unknown.
func GetExtractor(tool string) Extractor {
	switch tool {
	case "claude_code":
		return &ClaudeCodeExtractor{}
	case "cursor":
		return &CursorExtractor{}
	case "codex":
		return &CodexExtractor{}
	case "hermes":
		return &HermesExtractor{}
	case "goose":
		return &GooseExtractor{}
	case "openhands":
		return &OpenHandsExtractor{}
	default:
		return nil
	}
}

// NormalizeSession converts a raw hook payload into a storage.Session.
func NormalizeSession(tool string, raw map[string]any) storage.Session {
	sess := storage.Session{
		Tool:             tool,
		RawMetadata:      encodeJSON(raw),
		ExtractionStatus: "ok",
	}

	switch tool {
	case "claude_code":
		sess.SessionID = str(raw, "session_id")
		sess.Workspace = str(raw, "cwd")
		sess.TranscriptPath = str(raw, "transcript_path")
		sess.HookEvent = str(raw, "hook_event_name")
		sess.GenerationID = str(raw, "generation_id")
		sess.Model = str(raw, "model")
		sess.CommitSHA = firstStr(raw, "commit_sha", "git_commit")
		sess.Branch = firstStr(raw, "branch", "git_branch")
		sess.PRNumber = firstStr(raw, "pr_number", "pull_request")
		sess.HumanID = firstStr(raw, "user_id", "human_id")
		if ev := sess.HookEvent; ev == "SessionEnd" {
			sess.Status = str(raw, "reason")
		} else {
			sess.Status = "completed"
		}
		sess.PhaseHint = inferPhaseHint(raw)
	case "cursor":
		sess.SessionID = firstStr(raw, "conversation_id", "session_id")
		if roots, ok := raw["workspace_roots"].([]any); ok && len(roots) > 0 {
			sess.Workspace = fmt.Sprintf("%v", roots[0])
		}
		sess.TranscriptPath = str(raw, "transcript_path")
		sess.Model = str(raw, "model")
		sess.Status = firstStr(raw, "status", "final_status", "reason")
		sess.HookEvent = firstStr(raw, "hook_event_name", "event")
		sess.GenerationID = firstStr(raw, "generation_id")
		sess.CommitSHA = firstStr(raw, "commit_sha", "git_commit")
		sess.Branch = firstStr(raw, "branch", "git_branch")
		sess.PRNumber = firstStr(raw, "pr_number", "pull_request")
		sess.HumanID = firstStr(raw, "user_id", "human_id")
		sess.PhaseHint = inferPhaseHint(raw)
	case "codex":
		sess.SessionID = str(raw, "session_id")
		sess.Workspace = str(raw, "cwd")
		sess.TranscriptPath = str(raw, "transcript_path")
		sess.Model = str(raw, "model")
		sess.Status = "completed"
	case "hermes":
		sess.SessionID = str(raw, "session_id")
		sess.Workspace = str(raw, "cwd")
		sess.HookEvent = firstStr(raw, "hook_event_name", "event")
		sess.CreatedAt = str(raw, "created_at")
		home := str(raw, "hermes_home")
		if home != "" {
			sess.TranscriptPath = filepath.Join(home, "state.db")
		} else if db := hermes.StateDBForProfile(hermes.DefaultRoot(), str(raw, "profile")); db != "" {
			sess.TranscriptPath = db
		}
		if extra, ok := raw["extra"].(map[string]any); ok {
			sess.Model = str(extra, "model")
			if interrupted, ok := extra["interrupted"].(bool); ok && interrupted {
				sess.Status = "interrupted"
			} else if completed, ok := extra["completed"].(bool); ok && completed {
				sess.Status = "completed"
			}
		}
		if sess.Status == "" {
			sess.Status = "completed"
		}
	case "goose":
		sess.SessionID = str(raw, "session_id")
		sess.Workspace = str(raw, "working_dir")
	case "openhands":
		sess.SessionID = str(raw, "session_id")
		sess.Workspace = str(raw, "working_dir")
		sess.TranscriptPath = str(raw, "transcript_path")
	}

	return sess
}

func inferPhaseHint(raw map[string]any) string {
	if p := firstStr(raw, "phase", "phase_hint"); p != "" {
		return p
	}
	mode := firstStr(raw, "unifiedMode", "mode", "agent_mode")
	switch mode {
	case "plan", "planning":
		return "plan"
	case "agent", "edit", "build":
		return "build"
	case "ask":
		return "elicit"
	}
	return ""
}

func str(m map[string]any, key string) string {
	if v, ok := m[key]; ok {
		return fmt.Sprintf("%v", v)
	}
	return ""
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			s := fmt.Sprintf("%v", v)
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func encodeJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func lineSourceID(tool, sessionID string, lineNum int, text string) string {
	h := sha256.Sum256([]byte(tool + "\x00" + sessionID + "\x00" + strconv.Itoa(lineNum) + "\x00" + text))
	return "line:" + hex.EncodeToString(h[:12])
}

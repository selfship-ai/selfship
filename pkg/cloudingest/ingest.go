// Package cloudingest posts canonical blocks from a cloud agent's machine
// to aptsy.selfship.ai. The VM has no daemon, so the bridge runs extraction
// and sends the blocks with an organization ingest key.
package cloudingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/extract"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// Message is one canonical block.
type Message struct {
	SourceMessageID string          `json:"source_message_id"`
	Seq             int             `json:"seq"`
	Role            string          `json:"role"`
	Kind            string          `json:"kind"`
	Text            string          `json:"text,omitempty"`
	CreatedAt       string          `json:"created_at,omitempty"`
	Source          string          `json:"source"`
	ToolName        string          `json:"tool_name,omitempty"`
	ToolCallID      string          `json:"tool_call_id,omitempty"`
	IsError         bool            `json:"is_error,omitempty"`
	Payload         json.RawMessage `json:"payload,omitempty"`
}

// Session is the hook's session metadata.
type Session struct {
	SessionID      string `json:"session_id"`
	Workspace      string `json:"workspace,omitempty"`
	TranscriptPath string `json:"transcript_path,omitempty"`
	Model          string `json:"model,omitempty"`
	Status         string `json:"status,omitempty"`
	HumanID        string `json:"human_id,omitempty"`
	HookEvent      string `json:"hook_event,omitempty"`
	CommitSHA      string `json:"commit_sha,omitempty"`
	PRNumber       string `json:"pr_number,omitempty"`
	Branch         string `json:"branch,omitempty"`
}

// Body is POST /api/v1/ingest.
type Body struct {
	Tool             string          `json:"tool"`
	ExtractionStatus string          `json:"extraction_status,omitempty"`
	ClerkUserID      string          `json:"clerk_user_id,omitempty"`
	Session          Session         `json:"session"`
	Messages         []Message       `json:"messages,omitempty"`
	Raw              json.RawMessage `json:"raw,omitempty"`
}

// FromHook extracts what it can from a hook payload. A failed extraction still
// returns the raw payload so the event is not dropped.
func FromHook(tool string, raw []byte) Body {
	return FromHookWithTranscript(tool, raw, "")
}

// FromHookWithTranscript is FromHook for the cloud parse service: the
// extractor reads the uploaded copy at transcriptPath instead of the path in
// the hook, and never looks for a local tool store. The reported
// transcript_path stays the one from the hook.
func FromHookWithTranscript(tool string, raw []byte, transcriptPath string) Body {
	body := Body{Tool: tool, ExtractionStatus: "ok", Raw: raw}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		body.ExtractionStatus = "failed"
		body.Session.SessionID = "unparsed"
		return body
	}
	sess := extract.NormalizeSession(tool, payload)
	body.Session = Session{
		SessionID: sess.SessionID, Workspace: sess.Workspace, TranscriptPath: sess.TranscriptPath,
		Model: sess.Model, Status: sess.Status, HumanID: sess.HumanID, HookEvent: sess.HookEvent,
		CommitSHA: sess.CommitSHA, PRNumber: sess.PRNumber, Branch: sess.Branch,
	}
	if body.Session.SessionID == "" {
		body.Session.SessionID = "unknown"
		body.ExtractionStatus = "failed"
		return body
	}
	ex := extract.GetExtractor(tool)
	if ex == nil {
		body.ExtractionStatus = "unsupported"
		return body
	}
	if transcriptPath != "" {
		sess.TranscriptPath = transcriptPath
		if c, ok := ex.(*extract.CursorExtractor); ok {
			c.TranscriptOnly = true
		}
	}
	wm := storage.Watermark{Tool: tool, SessionID: sess.SessionID}
	result, err := ex.Extract(&sess, &wm)
	if err != nil {
		body.ExtractionStatus = "failed"
		return body
	}
	if result.Status != "" {
		body.ExtractionStatus = result.Status
	}
	for i, message := range result.Messages {
		var payload json.RawMessage
		if json.Valid([]byte(message.Payload)) && message.Payload != "" {
			payload = json.RawMessage(message.Payload)
		}
		body.Messages = append(body.Messages, Message{
			SourceMessageID: message.SourceMessageID,
			Seq:             i,
			Role:            message.Role,
			Kind:            message.Kind,
			Text:            message.Text,
			CreatedAt:       message.CreatedAt,
			Source:          message.Source,
			ToolName:        message.ToolName,
			ToolCallID:      message.ToolCallID,
			IsError:         message.IsError,
			Payload:         payload,
		})
	}
	return body
}

// Post sends body to the ingest URL with the organization key.
func Post(ctx context.Context, ingestURL, key string, body Body) error {
	if key == "" {
		return fmt.Errorf("APTSY_INGEST_KEY is not set")
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(ingestURL, "/") + "/api/v1/ingest"
	var last error
	delay := retryDelay
	for attempt := 0; attempt < 3; attempt++ {
		last = postOnce(ctx, endpoint, key, encoded)
		if last == nil {
			return nil
		}
		var stop noRetry
		if errors.As(last, &stop) || attempt == 2 || ctx.Err() != nil {
			return last
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return last
		case <-timer.C:
		}
		if delay < 4*time.Second {
			delay *= 2
		}
	}
	return last
}

// retryDelay is the first wait between ingest attempts. Tests shorten it.
var retryDelay = time.Second

func postOnce(ctx context.Context, endpoint, key string, encoded []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return fmt.Errorf("ingest %s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	if resp.StatusCode >= 300 {
		return errNoRetry(fmt.Sprintf("ingest %s: %s", resp.Status, strings.TrimSpace(string(respBody))))
	}
	return nil
}

type noRetry string

func errNoRetry(message string) error { return noRetry(message) }

func (e noRetry) Error() string { return string(e) }

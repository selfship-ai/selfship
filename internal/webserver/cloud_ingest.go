package webserver

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/ingestkey"
	"github.com/selfship-ai/selfship/pkg/cloudingest"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// ingestToolName limits the tool a cloud post can name to a plain identifier.
var ingestToolName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

var ingestKinds = map[string]bool{
	"":                        true,
	storage.KindUserText:      true,
	storage.KindAssistantText: true,
	storage.KindThinking:      true,
	storage.KindToolCall:      true,
	storage.KindToolResult:    true,
	storage.KindSystem:        true,
}

var ingestStatuses = map[string]bool{"": true, "ok": true, "partial": true, "failed": true, "unsupported": true}

// SetIngestKeySource replaces where the /api/v1/ingest key is read from.
// The default reads ~/.selfship/sship-oss/ingest_key on every request, so a
// key made with selfship ingest-key works without a restart.
func (s *Server) SetIngestKeySource(load func() string) { s.ingestKey = load }

func (s *Server) loadIngestKey() string {
	if s.ingestKey != nil {
		return s.ingestKey()
	}
	return ingestkey.Load()
}

// handleCloudIngest accepts the body selfship-bridge --cloud posts from a
// machine that has no daemon. The bridge has already extracted the blocks
// there, because this machine cannot read that machine's transcript. Each
// post carries the whole session from its first block, so a block's
// position is its seq and a block already stored is left as it is.
//
// The route is not limited to loopback: a tunnel delivers it from the
// internet. The bearer ingest key is the only gate, and with no key saved
// the route is off.
func (s *Server) handleCloudIngest(w http.ResponseWriter, r *http.Request) {
	if !s.checkIngestKey(w, r) {
		return
	}
	if s.store == nil {
		http.Error(w, "storage unavailable", http.StatusServiceUnavailable)
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()
	if int64(len(raw)) > maxBodyBytes {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	var body cloudingest.Body
	if err := json.Unmarshal(raw, &body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if msg := validateCloudBody(body); msg != "" {
		http.Error(w, msg, http.StatusUnprocessableEntity)
		return
	}

	sess := storage.Session{
		Tool:             body.Tool,
		SessionID:        body.Session.SessionID,
		Workspace:        body.Session.Workspace,
		TranscriptPath:   body.Session.TranscriptPath,
		Model:            body.Session.Model,
		Status:           body.Session.Status,
		ExtractionStatus: extractionStatus(body.ExtractionStatus),
		HumanID:          body.Session.HumanID,
		HookEvent:        body.Session.HookEvent,
		CommitSHA:        body.Session.CommitSHA,
		PRNumber:         body.Session.PRNumber,
		Branch:           body.Session.Branch,
	}

	mu := s.sessionLock(sess.Tool, sess.SessionID)
	mu.Lock()
	defer mu.Unlock()

	rowid, err := s.store.UpsertSession(sess)
	if err != nil {
		s.logger.Error("cloud ingest: upsert session", "tool", sess.Tool, "error", err)
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	sess.ID = rowid

	msgs := make([]storage.Message, 0, len(body.Messages))
	for _, m := range body.Messages {
		msg := storage.Message{
			SessionRowID:    rowid,
			Tool:            sess.Tool,
			SessionID:       sess.SessionID,
			SourceMessageID: m.SourceMessageID,
			Seq:             m.Seq + 1,
			Role:            m.Role,
			Kind:            m.Kind,
			Text:            m.Text,
			CreatedAt:       m.CreatedAt,
			Source:          m.Source,
			ToolName:        m.ToolName,
			ToolCallID:      m.ToolCallID,
			IsError:         m.IsError,
			Payload:         objectOrEmpty(m.Payload),
		}
		if msg.SourceMessageID == "" {
			msg.SourceMessageID = storage.FallbackSourceMessageID(msg)
		}
		msgs = append(msgs, msg)
	}
	inserted, err := s.store.InsertMessages(msgs)
	if err != nil {
		_ = s.store.UpdateExtractionStatus(rowid, "failed")
		s.logger.Error("cloud ingest: insert messages", "tool", sess.Tool, "error", err)
		http.Error(w, "storage error", http.StatusInternalServerError)
		return
	}
	if err := s.store.MarkSessionCloud(rowid); err != nil {
		s.logger.Warn("cloud ingest: mark cloud", "error", err)
	}
	if err := s.store.UpdateSessionSync(rowid); err != nil {
		s.logger.Warn("cloud ingest: session sync time", "error", err)
	}
	if err := s.store.UpdateExtractionStatus(rowid, sess.ExtractionStatus); err != nil {
		s.logger.Warn("cloud ingest: extraction status", "error", err)
	}

	s.logger.Info("cloud session ingested",
		"tool", sess.Tool,
		"session_id", sess.SessionID,
		"messages", inserted,
		"received", len(msgs),
		"status", sess.ExtractionStatus,
	)
	s.recordCloudIngest(sess)
	if s.eventBus != nil {
		s.eventBus.Publish(context.Background(), Event{Name: "session.ingested", Payload: sess, At: time.Now()})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "messages": inserted})
}

// checkIngestKey answers 403 when no ingest key is saved and 401 when the
// request's bearer token is not that key. It reports whether to go on. The
// cloud routes are reachable from the internet through a tunnel, so this is
// their only gate.
func (s *Server) checkIngestKey(w http.ResponseWriter, r *http.Request) bool {
	key := s.loadIngestKey()
	if key == "" {
		http.Error(w, "cloud ingest is off: run selfship ingest-key", http.StatusForbidden)
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(key)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// validateCloudBody returns why a body cannot be stored, or "".
func validateCloudBody(body cloudingest.Body) string {
	if !ingestToolName.MatchString(body.Tool) {
		return "tool must be a lowercase name"
	}
	switch body.Session.SessionID {
	case "", "unknown", "unparsed":
		return "session.session_id is required"
	}
	if !ingestStatuses[body.ExtractionStatus] {
		return "unknown extraction_status " + body.ExtractionStatus
	}
	for i, m := range body.Messages {
		if m.Seq < 0 {
			return fmt.Sprintf("messages[%d].seq is negative", i)
		}
		if !ingestKinds[m.Kind] {
			return fmt.Sprintf("messages[%d].kind %q is unknown", i, m.Kind)
		}
		if !payloadObject(m.Payload) {
			return fmt.Sprintf("messages[%d].payload is not a JSON object", i)
		}
	}
	return ""
}

// payloadObject reports an absent payload or a JSON object. Storage keeps
// payload as a BlockPayload object.
func payloadObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return true
	}
	return trimmed[0] == '{' && json.Valid(trimmed)
}

func extractionStatus(v string) string {
	if v == "" {
		return "ok"
	}
	return v
}

// objectOrEmpty drops a null payload so storage rebuilds it from the columns.
func objectOrEmpty(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if string(trimmed) == "null" {
		return ""
	}
	return string(trimmed)
}

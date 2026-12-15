package webserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"

	"github.com/selfship-ai/selfship/pkg/extract"
	"github.com/selfship-ai/selfship/pkg/hermes"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	// maxBodyBytes is the largest webhook body the ingest handler accepts.
	maxBodyBytes = 20 << 20
)

// Server receives local HTTP events (tool hook ingestion).
type Server struct {
	addr           string
	logger         *slog.Logger
	store          *storage.Store
	eventBus       *EventBus
	server         *http.Server
	token          string
	allowRemote    bool
	sessionMu      sync.Map // tool|session_id -> *sync.Mutex
	catalogMu      sync.Mutex
	catalog        map[string][]string // live ACP model ids, keyed by agent
	ingestKey      func() string       // /api/v1/ingest key; nil reads ingestkey.Load
	cloudMu        sync.Mutex
	cloudSetupPath string
	cloudKey       func() (string, error)                                    // nil calls ingestkey.Ensure
	funnelOrigin   func() string                                             // nil runs tailscale funnel status
	tailscale      func(ctx context.Context, args ...string) ([]byte, error) // nil runs the tailscale CLI
	cloudNow       func() time.Time
	// telemetryMark is the last session written to the /cloud telemetry
	// mark, so an export every second does not rewrite the file each time.
	telemetryMarkMu sync.Mutex
	telemetryMark   cloudTelemetryMark
}

// New creates an HTTP server bound to addr.
func New(addr string, store *storage.Store, eventBus *EventBus, logger *slog.Logger) *Server {
	return &Server{addr: addr, store: store, eventBus: eventBus, logger: logger}
}

// SetAuthToken sets an optional shared secret for mutating requests.
func (s *Server) SetAuthToken(token string) { s.token = token }

// SetAllowRemote controls whether non-loopback binds are permitted.
func (s *Server) SetAllowRemote(v bool) { s.allowRemote = v }

func (s *Server) Name() string { return "webserver" }

func (s *Server) Run(ctx context.Context) error {
	if err := s.validateBind(); err != nil {
		return err
	}

	s.server = &http.Server{
		Addr:              s.addr,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		// WriteTimeout covers handler time. Refreshing models starts an ACP
		// process and waits for its catalog.
		WriteTimeout: 45 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("webserver listening", "addr", s.addr)
		if err := s.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()
	s.replaySpool()
	go s.retryAccepted(ctx)
	go s.watchHermes(ctx)
	go s.ensureFunnelOTLP(ctx)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.logger.Info("webserver shutting down")
		if err := s.server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("webserver shutdown: %w", err)
		}
		return ctx.Err()
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("webserver: %w", err)
		}
		return nil
	}
}

// Handler is the webhook server plus the local session UI.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /{$}", s.loopbackOnly(s.handleSessions))
	mux.HandleFunc("GET /skills", s.loopbackOnly(s.handleSkills))
	mux.HandleFunc("POST /skills/analyse", s.loopbackOnly(s.handleSkillsAnalyse))
	mux.HandleFunc("GET /behaviour/autoalign", s.loopbackOnly(s.handleBehaviourAutoAlign))
	mux.HandleFunc("GET /behaviour/autoalign/session", s.loopbackOnly(s.handleBehaviourAutoAlignSession))
	mux.HandleFunc("POST /behaviour/autoalign/evaluate", s.loopbackOnly(s.handleBehaviourAutoAlignEvaluate))
	mux.HandleFunc("GET /behaviour/verify", s.loopbackOnly(s.handleBehaviourVerify))
	mux.HandleFunc("GET /behaviour", s.loopbackOnly(s.handleBehaviour))
	mux.HandleFunc("POST /behaviour/analyse", s.loopbackOnly(s.handleBehaviourAnalyse))
	mux.HandleFunc("POST /behaviour/predict", s.loopbackOnly(s.handleBehaviourPredict))
	mux.HandleFunc("POST /behaviour/replay", s.loopbackOnly(s.handleBehaviourReplay))
	mux.HandleFunc("GET /sessions/{id}", s.loopbackOnly(s.handleSession))
	mux.HandleFunc("GET /settings", s.loopbackOnly(s.handleSettings))
	mux.HandleFunc("POST /settings", s.loopbackOnly(s.handleSettingsSave))
	mux.HandleFunc("GET /settings/models", s.loopbackOnly(s.handleSettingsModels))
	mux.HandleFunc("POST /settings/models", s.loopbackOnly(s.handleListEndpointModels))
	mux.HandleFunc("POST /settings/models/refresh", s.loopbackOnly(s.handleRefreshAgentModels))
	mux.HandleFunc("GET /cloud", s.loopbackOnly(s.handleCloudSetup))
	mux.HandleFunc("POST /cloud/agent", s.loopbackOnly(s.handleCloudAgent))
	mux.HandleFunc("POST /cloud", s.loopbackOnly(s.handleCloudChoice))
	mux.HandleFunc("POST /cloud/origin", s.loopbackOnly(s.handleCloudOrigin))
	mux.HandleFunc("POST /cloud/next", s.loopbackOnly(s.handleCloudNext))
	mux.HandleFunc("POST /cloud/back", s.loopbackOnly(s.handleCloudBack))
	mux.HandleFunc("POST /cloud/wait", s.loopbackOnly(s.handleCloudWaitStart))
	mux.HandleFunc("POST /cloud/reset", s.loopbackOnly(s.handleCloudReset))
	mux.HandleFunc("GET /cloud/wait", s.loopbackOnly(s.handleCloudWait))
	mux.Handle("GET /static/", s.loopbackOnlyHandler(uiAssetsHandler()))
	mux.HandleFunc("POST /webhook", s.handleWebhook)
	mux.HandleFunc("POST /webhook/{source}", s.handleWebhook)
	mux.HandleFunc("POST /api/v1/ingest", s.handleCloudIngest)
	mux.HandleFunc("POST "+otlpPath+"/v1/logs", s.handleOTLPLogs)
	mux.HandleFunc("POST "+otlpPath+"/v1/metrics", s.handleOTLPDiscard)
	mux.HandleFunc("POST "+otlpPath+"/v1/traces", s.handleOTLPDiscard)
	return mux
}

func (s *Server) loopbackOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requestFromLoopback(r) {
			http.Error(w, "ui is local only", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (s *Server) loopbackOnlyHandler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !requestFromLoopback(r) {
			http.Error(w, "ui is local only", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func requestFromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) validateBind() error {
	host, _, err := net.SplitHostPort(s.addr)
	if err != nil {
		return fmt.Errorf("webserver: invalid addr %q: %w", s.addr, err)
	}
	if s.allowRemote {
		return nil
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("webserver: refusing non-loopback bind %q (set -insecure-allow-remote)", s.addr)
}

func (s *Server) authorize(r *http.Request) bool {
	if s.token == "" {
		return true
	}
	return r.Header.Get("X-Aptsy-Token") == s.token
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	count := 0
	if s.store != nil {
		count, _ = s.store.SessionCount()
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":   "ok",
		"service":  "webserver",
		"ingested": count,
	})
}

func (s *Server) handleWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.authorize(r) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	// Read one byte past the cap so a body of exactly maxBodyBytes is accepted.
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	source := r.PathValue("source")
	if source == "" {
		source = r.Header.Get("X-Event-Type")
	}
	if source == "" {
		source = "unknown"
	}

	if len(body) == 0 {
		http.Error(w, "empty body", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > maxBodyBytes {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}

	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		eventID := storage.EventIDFromPayload(source, body)
		if s.store != nil {
			_, _ = s.store.InsertRawEvent(storage.RawEvent{
				EventID:          eventID,
				Tool:             source,
				Payload:          string(body),
				PayloadHash:      storage.PayloadHash(body),
				Status:           "quarantined",
				QuarantineReason: "invalid json",
			})
		}
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	eventID := storage.EventIDFromPayload(source, body)
	if s.store != nil {
		inserted, err := s.store.InsertRawEvent(storage.RawEvent{
			EventID:     eventID,
			Tool:        source,
			SessionID:   firstSessionID(payload),
			Payload:     string(body),
			PayloadHash: storage.PayloadHash(body),
			Status:      "accepted",
		})
		if err != nil {
			s.logger.Error("raw event insert", "error", err)
			http.Error(w, "storage error", http.StatusInternalServerError)
			return
		}
		if !inserted {
			// Duplicate delivery — still ack.
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"accepted":true,"duplicate":true}`))
			return
		}
	}

	s.logger.Info("webhook received",
		"source", source,
		"event_id", eventID,
		"remote", r.RemoteAddr,
		"payload_size", len(body),
	)

	if s.store != nil {
		go s.ingest(source, eventID, payload)
	}

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"accepted":true}`))
}

func (s *Server) sessionLock(tool, sessionID string) *sync.Mutex {
	key := tool + "|" + sessionID
	v, _ := s.sessionMu.LoadOrStore(key, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// ingest normalizes the payload, stores session metadata, and triggers async content extraction.
func (s *Server) ingest(tool, eventID string, raw map[string]any) {
	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("ingest panic", "tool", tool, "error", r)
			s.retryLater(tool, eventID, fmt.Errorf("panic: %v", r))
		}
	}()

	sess := extract.NormalizeSession(tool, raw)
	if sess.SessionID == "" {
		s.logger.Warn("ingest: no session_id in payload", "tool", tool)
		_ = s.store.QuarantineRawEvent(eventID, "missing session_id")
		return
	}

	mu := s.sessionLock(tool, sess.SessionID)
	mu.Lock()
	defer mu.Unlock()

	rowid, err := s.store.UpsertSession(sess)
	if err != nil {
		s.logger.Error("ingest: upsert session", "tool", tool, "error", err)
		s.retryLater(tool, eventID, err)
		return
	}
	sess.ID = rowid

	s.logger.Info("session ingested",
		"tool", tool,
		"session_id", sess.SessionID,
		"workspace", sess.Workspace,
		"rowid", rowid,
	)

	ext := extract.GetExtractor(tool)
	if ext == nil {
		_ = s.store.UpdateExtractionStatus(rowid, "unsupported")
		s.logger.Warn("ingest: no extractor for tool", "tool", tool)
		s.finishIngest(sess, eventID, "unsupported")
		return
	}

	wm, _ := s.store.GetWatermark(tool, sess.SessionID)
	result, err := ext.Extract(&sess, wm)
	if err != nil {
		if errors.Is(err, extract.ErrUnsupported) {
			_ = s.store.UpdateExtractionStatus(rowid, "unsupported")
			s.logger.Warn("ingest: unsupported extractor", "tool", tool)
			s.finishIngest(sess, eventID, "unsupported")
			return
		}
		_ = s.store.UpdateExtractionStatus(rowid, "failed")
		if errors.Is(err, fs.ErrNotExist) {
			// A transcript missing at hook time does not appear later.
			// Sessions run with persistence off never write one.
			s.logger.Warn("ingest: transcript missing", "tool", tool, "session_id", sess.SessionID, "error", err)
			if eventID != "" {
				_ = s.store.QuarantineRawEvent(eventID, "transcript missing")
			}
			return
		}
		s.logger.Error("ingest: extract", "tool", tool, "error", err)
		s.retryLater(tool, eventID, err)
		return
	}
	if result == nil {
		result = &extract.Result{Status: "ok"}
	}

	// Assign session row id and sequence numbers.
	nextSeq, err := s.store.NextMessageSeq(rowid)
	if err != nil {
		s.logger.Error("ingest: next seq", "error", err)
		s.retryLater(tool, eventID, err)
		return
	}
	for i := range result.Messages {
		result.Messages[i].SessionRowID = rowid
		if result.Messages[i].Seq == 0 {
			result.Messages[i].Seq = nextSeq
			nextSeq++
		}
		if result.Messages[i].SourceMessageID == "" {
			result.Messages[i].SourceMessageID = storage.FallbackSourceMessageID(result.Messages[i])
		}
	}

	status := result.Status
	if status == "" {
		status = "ok"
	}
	if result.PartialFailure {
		status = "partial"
	}

	inserted := 0
	if len(result.Messages) > 0 || result.Watermark.Tool != "" {
		wmOut := result.Watermark
		if wmOut.Tool == "" {
			wmOut.Tool = tool
			wmOut.SessionID = sess.SessionID
		}
		inserted, err = s.store.CommitExtraction(rowid, result.Messages, wmOut)
		if err != nil {
			_ = s.store.UpdateExtractionStatus(rowid, "failed")
			s.logger.Error("ingest: commit extraction", "tool", tool, "error", err)
			s.retryLater(tool, eventID, err)
			return
		}
	}

	for _, a := range result.Artifacts {
		a.SessionRowID = rowid
		if _, err := s.store.InsertArtifact(a); err != nil {
			s.logger.Warn("ingest: artifact", "error", err)
		}
	}

	s.logger.Info("extraction complete",
		"tool", tool,
		"session_id", sess.SessionID,
		"messages", inserted,
		"status", status,
	)

	s.finishIngest(sess, eventID, status)
}

// finishIngest records extraction status and marks the hook processed.
func (s *Server) finishIngest(sess storage.Session, eventID, status string) {
	if err := s.store.UpdateExtractionStatus(sess.ID, status); err != nil {
		s.logger.Error("ingest: extraction status", "error", err)
		s.retryLater(sess.Tool, eventID, err)
		return
	}
	// A sweep has no raw_events row. Only a webhook delivery is marked processed.
	if eventID != "" {
		if err := s.store.MarkRawEventProcessed(eventID); err != nil {
			s.logger.Error("ingest: mark processed", "error", err)
			s.retryLater(sess.Tool, eventID, err)
			return
		}
	}
	if s.eventBus != nil {
		s.eventBus.Publish(context.Background(), Event{
			Name:    "session.ingested",
			Payload: sess,
			At:      time.Now(),
		})
	}
}

// replaySpool reads hook payloads the bridge wrote when the daemon was down.
// They stay at status=accepted so retryAccepted extracts them.
func (s *Server) replaySpool() {
	if s.store == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	root := apphome.In(home, "spool")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, toolDir := range entries {
		if !toolDir.IsDir() {
			continue
		}
		tool := toolDir.Name()
		files, _ := os.ReadDir(filepath.Join(root, tool))
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			path := filepath.Join(root, tool, f.Name())
			b, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			eventID := storage.EventIDFromPayload(tool, b)
			inserted, err := s.store.InsertRawEvent(storage.RawEvent{
				EventID:     eventID,
				Tool:        tool,
				Payload:     string(b),
				PayloadHash: storage.PayloadHash(b),
				Status:      "accepted",
			})
			if err != nil {
				s.logger.Warn("spool insert", "error", err, "file", f.Name())
				continue
			}
			if !inserted {
				_ = os.Remove(path)
				continue
			}
			var payload map[string]any
			if err := json.Unmarshal(b, &payload); err != nil {
				_ = s.store.QuarantineRawEvent(eventID, "invalid json in spool")
				_ = os.Remove(path)
				continue
			}
			s.logger.Info("spool replay queued", "tool", tool, "file", f.Name())
			_ = os.Remove(path)
		}
	}
}

const (
	acceptedReplayAge = 20 * time.Second
	// A failed hook event is retried at most ingestMaxRetries times, waiting
	// ingestRetryBase and doubling after each failure (30s, 1m, 2m ... 32m).
	ingestMaxRetries = 7
	ingestRetryBase  = 30 * time.Second
)

// retryLater counts a failed ingest of a hook event and schedules the next
// attempt, or quarantines the event once its retries are used up.
func (s *Server) retryLater(tool, eventID string, cause error) {
	if eventID == "" || s.store == nil {
		return
	}
	failures, quarantined, err := s.store.RecordRawEventFailure(eventID, cause.Error(), ingestMaxRetries, ingestRetryBase)
	if err != nil {
		s.logger.Error("ingest: record failure", "tool", tool, "event_id", eventID, "error", err)
		return
	}
	if quarantined {
		s.logger.Warn("ingest: quarantined after retries", "tool", tool, "event_id", eventID, "retries", ingestMaxRetries, "error", cause)
		return
	}
	if failures > 0 {
		s.logger.Info("ingest: retry scheduled", "tool", tool, "event_id", eventID, "retry", failures, "in", ingestRetryBase<<(failures-1))
	}
}

// retryAccepted re-ingests hook payloads left at status=accepted. A failed
// ingest schedules its next attempt with backoff; see retryLater.
func (s *Server) retryAccepted(ctx context.Context) {
	if s.store == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	s.replayAccepted()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.replayAccepted()
		}
	}
}

func (s *Server) replayAccepted() {
	events, err := s.store.ListStaleAcceptedRawEvents(time.Now().Add(-acceptedReplayAge), 20)
	if err != nil {
		s.logger.Warn("replay accepted events", "error", err)
		return
	}
	for _, ev := range events {
		var payload map[string]any
		if err := json.Unmarshal([]byte(ev.Payload), &payload); err != nil {
			_ = s.store.QuarantineRawEvent(ev.EventID, "invalid json")
			continue
		}
		s.ingest(ev.Tool, ev.EventID, payload)
	}
}

// watchHermes registers profiles as they appear and reads each profile's
// state.db. A deleted profile drops out of the registry; stored chats stay.
func (s *Server) watchHermes(ctx context.Context) {
	if s.store == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		s.logger.Warn("hermes watch", "error", err)
		return
	}
	hermes.Watch(ctx, hermes.Config{
		Root:         hermes.DefaultRoot(),
		BridgePath:   apphome.In(home, "hooks", "selfship-bridge"),
		RegistryPath: filepath.Join(s.store.DataDir(), "hermes_profiles.json"),
		Logger:       s.logger,
		Ingest: func(src hermes.SourceSession, h hermes.Home) error {
			mu := s.sessionLock("hermes", src.ID)
			mu.Lock()
			defer mu.Unlock()
			n, err := extract.Commit(s.store, src.ToStorage(h))
			if err == nil && n > 0 && s.eventBus != nil {
				s.eventBus.Publish(context.Background(), Event{
					Name:    "session.ingested",
					Payload: storage.Session{Tool: "hermes", SessionID: src.ID},
					At:      time.Now(),
				})
			}
			return err
		},
	})
}

func firstSessionID(raw map[string]any) string {
	for _, k := range []string{"session_id", "conversation_id"} {
		if v, ok := raw[k]; ok {
			s := fmt.Sprintf("%v", v)
			if s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

// EventBus is a minimal in-process pub/sub for wiring events to other components.
type EventBus struct {
	mu       sync.RWMutex
	handlers map[string][]func(context.Context, Event)
}

type Event struct {
	Name    string
	Payload any
	At      time.Time
}

func NewEventBus() *EventBus {
	return &EventBus{handlers: make(map[string][]func(context.Context, Event))}
}

func (b *EventBus) Subscribe(event string, fn func(context.Context, Event)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[event] = append(b.handlers[event], fn)
}

func (b *EventBus) Publish(ctx context.Context, evt Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, fn := range b.handlers[evt.Name] {
		fn(ctx, evt)
	}
	for _, fn := range b.handlers["*"] {
		fn(ctx, evt)
	}
}

package webserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/selfship-ai/selfship/pkg/telemetry"
	_ "github.com/selfship-ai/selfship/pkg/telemetry/providers/all"
)

// otlpPath is the OTLP/HTTP base. An exporter given
// OTEL_EXPORTER_OTLP_ENDPOINT=<origin>/api/v1/otlp posts to otlpPath+"/v1/logs".
const otlpPath = "/api/v1/otlp"

// handleOTLPLogs receives OpenTelemetry log exports, maps them through the
// telemetry providers, and merges identity, cost and tokens onto sessions.
//
// Like /api/v1/ingest it is reachable through a tunnel, so the bearer ingest
// key is the only gate.
func (s *Server) handleOTLPLogs(w http.ResponseWriter, r *http.Request) {
	enc, ok := s.otlpRequest(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	body, err := telemetry.ReadBody(r.Body, r.Header.Get("Content-Encoding"), maxBodyBytes)
	if errors.Is(err, telemetry.ErrTooLarge) {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	records, err := telemetry.DecodeLogs(body, enc)
	if err != nil {
		http.Error(w, "invalid OTLP logs request", http.StatusBadRequest)
		return
	}

	res := telemetry.Observe(records)
	events := telemetry.Events(res.Observations)
	now := s.cloudClock()
	sessions, err := s.store.ApplyTelemetry(events, now)
	if err != nil {
		s.logger.Error("otlp: apply telemetry", "error", err)
		// 503 is retryable, so the exporter sends the batch again.
		http.Error(w, "storage error", http.StatusServiceUnavailable)
		return
	}
	if res.Unmatched > 0 || res.Failed > 0 {
		s.logger.Debug("otlp: records dropped", "unmatched", res.Unmatched, "failed", res.Failed)
	}
	if len(events) > 0 {
		s.logger.Debug("otlp: telemetry stored", "records", len(records), "sessions", sessions, "providers", res.Providers)
		s.recordCloudTelemetry(events[len(events)-1].Tool, events[len(events)-1].SessionID, now)
	}
	writeOTLPResponse(w, enc)
}

// handleOTLPDiscard accepts metrics and traces and drops them. Logs carry
// everything stored; answering 200 stops an exporter that also sends these
// from retrying and logging errors.
func (s *Server) handleOTLPDiscard(w http.ResponseWriter, r *http.Request) {
	enc, ok := s.otlpRequest(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	if _, err := telemetry.ReadBody(r.Body, r.Header.Get("Content-Encoding"), maxBodyBytes); err != nil {
		if errors.Is(err, telemetry.ErrTooLarge) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	writeOTLPResponse(w, enc)
}

// otlpRequest checks the key, the store and the Content-Type.
func (s *Server) otlpRequest(w http.ResponseWriter, r *http.Request) (telemetry.Encoding, bool) {
	if !s.checkIngestKey(w, r) {
		return telemetry.EncodingUnknown, false
	}
	if s.store == nil {
		http.Error(w, "storage unavailable", http.StatusServiceUnavailable)
		return telemetry.EncodingUnknown, false
	}
	enc, err := telemetry.EncodingFor(r.Header.Get("Content-Type"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		return telemetry.EncodingUnknown, false
	}
	return enc, true
}

func writeOTLPResponse(w http.ResponseWriter, enc telemetry.Encoding) {
	w.Header().Set("Content-Type", enc.ContentType())
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(telemetry.EmptyResponse(enc))
}

// telemetryMarkEvery is how often the same session's mark is rewritten.
const telemetryMarkEvery = time.Minute

// recordCloudTelemetry remembers the last stored export for the /cloud page.
func (s *Server) recordCloudTelemetry(tool, sessionID string, at time.Time) {
	s.telemetryMarkMu.Lock()
	last := s.telemetryMark
	if last.Tool == tool && last.SessionID == sessionID && at.Sub(last.At) < telemetryMarkEvery {
		s.telemetryMarkMu.Unlock()
		return
	}
	s.telemetryMark = cloudTelemetryMark{At: at, Tool: tool, SessionID: sessionID}
	s.telemetryMarkMu.Unlock()

	err := s.updateCloudState(func(st *cloudState) {
		st.LastTelemetry = &cloudTelemetryMark{At: at, Tool: tool, SessionID: sessionID}
	})
	if err != nil && s.logger != nil {
		s.logger.Warn("cloud setup state", "component", "cloud", "error", err)
	}
}

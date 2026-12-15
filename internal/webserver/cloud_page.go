package webserver

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/version"
)

type cloudPage struct {
	Error         string
	Hosting       string
	Origin        string
	Detected      string
	AddressSaved  bool
	UsingDetected bool
	Key           string
	KeyError      string
	Phase         string
	Script        string
	EnvBlock      string
	Hook          string
	Prompt        string
	Oneshot       string
	Tailscale     string
	CanCopyEnv    bool
	CanCopyPrompt bool
	SessionHref   string
	SessionID     string
	Step          string
	// TelemetryAt is when the last OpenTelemetry export was stored, or "".
	TelemetryAt string
}

func (s *Server) handleCloudSetup(w http.ResponseWriter, r *http.Request) {
	page, err := s.cloudView(r, true)
	if err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup page", "error", err)
		page.Error = "The saved cloud setup could not be read."
	}
	renderPage(w, r, http.StatusOK, cloudPageView(page))
}

func (s *Server) handleCloudWait(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") != "true" {
		http.Redirect(w, r, "/cloud", http.StatusSeeOther)
		return
	}
	page, err := s.cloudView(r, false)
	if err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup wait", "error", err)
		page.Error = "The saved cloud setup could not be read."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = cloudWait(page).Render(r.Context(), w)
}

func (s *Server) handleCloudAgent(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if r.FormValue("agent") != cloudAgentTool {
		http.Error(w, "choose Claude Code", http.StatusBadRequest)
		return
	}
	if err := s.updateCloudState(func(st *cloudState) {
		st.Agent = cloudAgentTool
		st.Step = cloudStepHosting
		clearCloudCheck(st)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup agent", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup agent", "agent", cloudAgentTool)
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudChoice(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	hosting := r.FormValue("hosting")
	if hosting != cloudHostingAnthropic && hosting != cloudHostingSelf {
		http.Error(w, "choose Anthropic-hosted or Self-hosted", http.StatusBadRequest)
		return
	}
	if err := s.updateCloudState(func(st *cloudState) {
		st.Hosting = hosting
		st.Step = cloudStepAddress
		clearCloudCheck(st)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup choice", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup choice", "hosting", hosting)
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudOrigin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	origin, err := parseCloudOrigin(r.FormValue("origin"))
	if err != nil || origin == "" {
		http.Redirect(w, r, "/cloud?error=address", http.StatusSeeOther)
		return
	}
	if err := s.updateCloudState(func(st *cloudState) {
		st.Origin = origin
		st.Step = cloudStepAfterAddress(st.Hosting)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup origin", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup origin saved", "has_origin", origin != "")
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudNext(w http.ResponseWriter, r *http.Request) {
	if err := s.updateCloudState(func(st *cloudState) {
		step := cloudVisibleStep(*st, "")
		st.Step = cloudAdvanceStep(step)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup next", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudBack(w http.ResponseWriter, r *http.Request) {
	if err := s.updateCloudState(func(st *cloudState) {
		phase := cloudPhase(*st, s.cloudClock())
		step := cloudVisibleStep(*st, phase)
		if step == cloudStepCheck {
			clearCloudCheck(st)
		}
		st.Step = cloudRetreatStep(step, st.Hosting)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup back", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudWaitStart(w http.ResponseWriter, r *http.Request) {
	now := s.cloudClock()
	if err := s.updateCloudState(func(st *cloudState) {
		st.Step = cloudStepCheck
		st.WaitingSince = now
		st.TimeoutLogged = false
		st.Matched = nil
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup wait", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup waiting")
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudReset(w http.ResponseWriter, r *http.Request) {
	if err := s.updateCloudState(func(st *cloudState) {
		st.Step = cloudStepCheck
		clearCloudCheck(st)
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup reset", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup reset")
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) cloudView(r *http.Request, detect bool) (cloudPage, error) {
	st, phase, err := s.prepareCloudState()
	page := cloudPage{
		Hosting:   st.Hosting,
		Origin:    st.Origin,
		Phase:     phase,
		Step:      cloudVisibleStep(st, phase),
		Hook:      cloudHookJSON,
		Oneshot:   cloudOneshot,
		Tailscale: cloudTailscale,
	}
	if err != nil {
		page.Step = cloudStepHarness
		return page, err
	}
	if r.URL.Query().Get("error") == "address" {
		page.Error = "The address must be an https origin, with no path."
		page.Step = cloudStepAddress
	}
	if detect && page.Step == cloudStepAddress {
		page.Detected = s.detectedOrigin()
	}
	page.AddressSaved = st.Origin != ""
	shown := st.Origin
	if shown == "" {
		shown = page.Detected
		page.UsingDetected = page.Detected != ""
	}
	page.Origin = shown
	key, keyErr := s.loadIngestKeyForSetup()
	if keyErr != nil {
		page.KeyError = "The ingest key could not be read."
		s.logCloud(slog.LevelWarn, "cloud setup key", "error", keyErr)
	}
	page.Key = strings.TrimSpace(key)
	page.Script = cloudSetupScript(version.Version)
	page.EnvBlock = cloudEnvBlock(shown, page.Key)
	page.Prompt = cloudSelfHostedPrompt(version.Version, shown, page.Key)
	page.CanCopyEnv = shown != "" && page.Key != ""
	page.CanCopyPrompt = page.CanCopyEnv
	if st.LastTelemetry != nil && !st.LastTelemetry.At.IsZero() {
		page.TelemetryAt = st.LastTelemetry.At.Local().Format("2 Jan 2006 15:04:05")
	}
	if phase == "success" && st.Matched != nil {
		page.SessionID = st.Matched.SessionID
		if st.Matched.RowID > 0 {
			page.SessionHref = fmt.Sprintf("/sessions/%d", st.Matched.RowID)
		}
	}
	return page, nil
}

func clearCloudCheck(st *cloudState) {
	st.WaitingSince = time.Time{}
	st.TimeoutLogged = false
	st.Matched = nil
}

func (s *Server) logCloud(level slog.Level, msg string, args ...any) {
	if s.logger == nil {
		return
	}
	args = append([]any{"component", "cloud"}, args...)
	s.logger.Log(context.Background(), level, msg, args...)
}

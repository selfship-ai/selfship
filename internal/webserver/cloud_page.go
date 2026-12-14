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
		st.WaitingSince = time.Time{}
		st.TimeoutLogged = false
		st.Matched = nil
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
	if err != nil {
		http.Redirect(w, r, "/cloud?error=address", http.StatusSeeOther)
		return
	}
	if err := s.updateCloudState(func(st *cloudState) {
		st.Origin = origin
	}); err != nil {
		s.logCloud(slog.LevelWarn, "cloud setup origin", "error", err)
		http.Error(w, "could not save", http.StatusInternalServerError)
		return
	}
	s.logCloud(slog.LevelInfo, "cloud setup origin saved", "has_origin", origin != "")
	http.Redirect(w, r, "/cloud", http.StatusSeeOther)
}

func (s *Server) handleCloudWaitStart(w http.ResponseWriter, r *http.Request) {
	now := s.cloudClock()
	if err := s.updateCloudState(func(st *cloudState) {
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
		st.WaitingSince = time.Time{}
		st.TimeoutLogged = false
		st.Matched = nil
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
		Hook:      cloudHookJSON,
		Oneshot:   cloudOneshot,
		Tailscale: cloudTailscale,
	}
	if err != nil {
		return page, err
	}
	if r.URL.Query().Get("error") == "address" {
		page.Error = "The address must be an https origin, with no path."
	}
	if detect {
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
	if phase == "success" && st.Matched != nil {
		page.SessionID = st.Matched.SessionID
		if st.Matched.RowID > 0 {
			page.SessionHref = fmt.Sprintf("/sessions/%d", st.Matched.RowID)
		}
	}
	return page, nil
}

func (s *Server) logCloud(level slog.Level, msg string, args ...any) {
	if s.logger == nil {
		return
	}
	args = append([]any{"component", "cloud"}, args...)
	s.logger.Log(context.Background(), level, msg, args...)
}

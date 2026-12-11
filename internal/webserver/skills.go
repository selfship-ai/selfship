package webserver

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

type skillsPage struct {
	ModelConfigured bool
	// Running is true while a pass is calling the model. Queued is true when
	// a pass is due but has not started.
	Running      bool
	RunningSince string
	Queued       bool
	Started      bool
	// Notice is a current blocker, such as a missing key. LastResult is the
	// previous pass's outcome with the time it ended.
	Notice     string
	LastResult string
	Proposed   []skillCardView
	Accepted   []skillCardView
	Ignored    []skillCardView
}

type skillCardView struct {
	Key      string
	Title    string
	Body     string
	Evidence string
	// Outcomes says how the steps in the cited sessions went, or is empty.
	Outcomes string
	// Checked is the verifier's reason, or empty for an unchecked proposal.
	Checked string
}

func (s *Server) handleSkills(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	page, err := s.loadSkillsPage()
	if err != nil {
		http.Error(w, "failed to load skills", http.StatusInternalServerError)
		return
	}
	page.Started = r.URL.Query().Get("started") == "1"
	renderPage(w, r, http.StatusOK, skillsPageView(page))
}

func (s *Server) handleSkillsAnalyse(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := s.store.RequestSkillDiscovery(); err != nil {
		http.Error(w, "failed to start analysis", http.StatusInternalServerError)
		return
	}
	_ = s.store.RequestBehaviourAnalysis()
	skills.Wake()
	behaviour.Wake()
	http.Redirect(w, r, "/skills?started=1", http.StatusSeeOther)
}

func (s *Server) loadSkillsPage() (skillsPage, error) {
	rows, err := s.store.ListSkillProposals()
	if err != nil {
		return skillsPage{}, err
	}
	run, err := s.store.SkillRun()
	if err != nil {
		return skillsPage{}, err
	}
	client := evaluation.NewClient()
	page := skillsPage{ModelConfigured: client.Available()}
	page.Running = !run.StartedAt.IsZero() && run.StartedAt.After(run.FinishedAt)
	if page.Running {
		page.RunningSince = skillTime(run.StartedAt)
	}
	page.Queued = !page.Running && (run.Requested || run.Status == "partial")
	page.Notice = client.BlockedReason()
	page.LastResult = lastSkillResult(run, page.Notice)
	for _, row := range rows {
		card := skillCardView{Key: row.Key, Title: row.Title, Body: row.Body, Evidence: row.Evidence,
			Outcomes: skillOutcomes(row.Succeeded, row.Corrected),
			Checked:  skillChecked(row.Verdict, row.VerdictReason)}
		switch row.Status {
		case skills.StatusAccepted:
			page.Accepted = append(page.Accepted, card)
		case skills.StatusIgnored:
			page.Ignored = append(page.Ignored, card)
		default:
			page.Proposed = append(page.Proposed, card)
		}
	}
	return page, nil
}

// skillChecked is the card line for the verifier's verdict.
func skillChecked(verdict, reason string) string {
	reason = strings.TrimSpace(reason)
	switch verdict {
	case skills.VerdictEdit:
		if reason == "" {
			return "Corrected after checking against its sessions."
		}
		return "Corrected after checking against its sessions: " + reason
	case skills.VerdictKeep:
		if reason == "" {
			return "Checked against its sessions."
		}
		return "Checked against its sessions: " + reason
	}
	return ""
}

// skillOutcomes is the card line for step outcomes in the cited sessions.
func skillOutcomes(succeeded, corrected int) string {
	if succeeded == 0 && corrected == 0 {
		return ""
	}
	return fmt.Sprintf("In the sessions behind this skill, %s succeeded and %s corrected.",
		plural(succeeded, "step"), plural(corrected, "step was", "steps were"))
}

func plural(n int, one string, many ...string) string {
	word := one + "s"
	if len(many) > 0 {
		word = many[0]
	}
	if n == 1 {
		word = one
	}
	return fmt.Sprintf("%d %s", n, word)
}

// lastSkillResult describes the previous pass with the time it ended, so an
// old error is not read as the state of the run in progress.
func lastSkillResult(run storage.SkillRun, blocked string) string {
	at := run.FinishedAt
	if at.IsZero() && run.Status == "ok" {
		at = run.LastSuccess
	}
	when := ""
	if !at.IsZero() {
		when = " at " + skillTime(at)
	}
	switch run.Status {
	case "error":
		msg := strings.TrimSpace(run.Error)
		if msg == "" || msg == blocked {
			return ""
		}
		if len(msg) > 240 {
			msg = msg[:240]
		}
		if when == "" {
			return "The last run failed (time not recorded): " + msg
		}
		return "The last run failed" + when + ": " + msg
	case "ok":
		return "The last run finished" + when + "."
	case "partial":
		return "The last batch finished" + when + ". More chats are queued."
	}
	return ""
}

func skillTime(t time.Time) string {
	local := t.Local()
	if y, m, d := time.Now().Date(); local.Year() == y && local.Month() == m && local.Day() == d {
		return local.Format("15:04")
	}
	return local.Format("Jan 2, 15:04")
}

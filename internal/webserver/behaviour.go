package webserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/behaviour"
)

const initialWorkflowLimit = 6

type behaviourPage struct {
	ProviderConfigured bool
	ProviderLabel      string
	Running            bool
	RunningSince       string
	Queued             bool
	Started            bool
	Notice             string
	LastResult         string
	HasData            bool
	Summary            behaviour.Summary
	TopWorkflows       []behaviour.Workflow
	MoreWorkflows      []behaviour.Workflow
	MaxWorkflowSess    int
}

func (s *Server) handleBehaviour(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	page, err := s.loadBehaviourPage()
	if err != nil {
		http.Error(w, "failed to load behaviour", http.StatusInternalServerError)
		return
	}
	page.Started = r.URL.Query().Get("started") == "1"
	renderPage(w, r, http.StatusOK, behaviourPageView(page))
}

func (s *Server) handleBehaviourAnalyse(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := s.store.RequestBehaviourAnalysis(); err != nil {
		http.Error(w, "failed to start behaviour analysis", http.StatusInternalServerError)
		return
	}
	behaviour.Wake()
	http.Redirect(w, r, "/behaviour?started=1", http.StatusSeeOther)
}

func (s *Server) loadBehaviourPage() (behaviourPage, error) {
	run, err := s.store.BehaviourRunState()
	if err != nil {
		return behaviourPage{}, err
	}
	_, choice, clientErr := evaluation.DecisionClient(evaluation.ConfigPath())
	page := behaviourPage{
		ProviderConfigured: clientErr == nil,
		ProviderLabel:      fmt.Sprintf("%s (%s)", labelProviderName(choice.Provider), choice.Model),
	}
	page.Running = !run.StartedAt.IsZero() && run.StartedAt.After(run.FinishedAt)
	if page.Running {
		page.RunningSince = skillTime(run.StartedAt)
	}
	page.Queued = !page.Running && run.Requested
	if run.Status == "error" && strings.TrimSpace(run.Error) != "" {
		page.Notice = "Last pass failed: " + run.Error
	}
	if !run.LastSuccess.IsZero() {
		page.LastResult = fmt.Sprintf("Last analysed %s · %d sessions · %d decisions",
			skillTime(run.LastSuccess), run.SessionsAnalysed, run.TurnsAnalysed)
	}
	if strings.TrimSpace(run.SummaryJSON) != "" {
		if err := json.Unmarshal([]byte(run.SummaryJSON), &page.Summary); err == nil && page.Summary.TotalTurns > 0 {
			page.HasData = true
			if len(page.Summary.Workflows) > initialWorkflowLimit {
				page.TopWorkflows = page.Summary.Workflows[:initialWorkflowLimit]
				page.MoreWorkflows = page.Summary.Workflows[initialWorkflowLimit:]
			} else {
				page.TopWorkflows = page.Summary.Workflows
			}
			for _, wf := range page.Summary.Workflows {
				if wf.Sessions > page.MaxWorkflowSess {
					page.MaxWorkflowSess = wf.Sessions
				}
			}
		}
	}
	return page, nil
}

func behPct(v float64) string {
	return fmt.Sprintf("%.0f%%", v)
}

func behBarWidth(pct float64) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("width:%.1f%%", pct)
}

func behWorkflowCount(wf behaviour.Workflow) string {
	if wf.Loop {
		if wf.WholeSessions > 0 && wf.WholeSessions < wf.Sessions {
			return fmt.Sprintf("%d sessions · %d whole", wf.Sessions, wf.WholeSessions)
		}
		return fmt.Sprintf("%d sessions", wf.Sessions)
	}
	if wf.WholeSessions > 0 && wf.WholeSessions == wf.Sessions {
		return fmt.Sprintf("%d whole sessions", wf.Sessions)
	}
	if wf.WholeSessions > 0 {
		return fmt.Sprintf("%d pass through · %d whole", wf.Sessions, wf.WholeSessions)
	}
	return fmt.Sprintf("%d pass through", wf.Sessions)
}

func behWorkflowWidth(sessions, maxSess int) string {
	if maxSess <= 0 {
		return "width:0%"
	}
	p := 100 * float64(sessions) / float64(maxSess)
	if p > 100 {
		p = 100
	}
	return fmt.Sprintf("width:%.1f%%", p)
}

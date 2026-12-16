package webserver

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/inference"
)

const initialWorkflowLimit = 6

type behaviourPage struct {
	View               string
	ProviderConfigured bool
	ProviderLabel      string
	Running            bool
	RunningSince       stamp
	Queued             bool
	Started            bool
	Notice             string
	LastResult         stampedText
	HasData            bool
	Summary            behaviour.Summary
	TopWorkflows       []behaviour.Workflow
	MoreWorkflows      []behaviour.Workflow
	MaxWorkflowSess    int
	HasHoldout         bool
	Holdout            behaviour.HoldoutMetrics
	AutoAlign          autoAlignData
	// Person is the pkg/people key shown, or "" for everyone. PersonQuery is
	// the value links and forms carry ("all" for everyone).
	Person      string
	PersonQuery string
	PersonName  string
	People      []personOption
	// PersonMissing is set when the last pass stored no summary for Person.
	PersonMissing bool
	// PersonSessions is how many stored sessions belong to Person, and
	// PersonDetail the line under the picker (sessions and decisions).
	PersonSessions int
	PersonDetail   string
}

func (s *Server) handleBehaviour(w http.ResponseWriter, r *http.Request) {
	s.renderBehaviourPage(w, r, "overview")
}

func (s *Server) handleBehaviourVerify(w http.ResponseWriter, r *http.Request) {
	s.renderBehaviourPage(w, r, "verify")
}

func (s *Server) renderBehaviourPage(w http.ResponseWriter, r *http.Request, view string) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	page, err := s.loadBehaviourPage(requestedPerson(r))
	if err != nil {
		http.Error(w, "failed to load behaviour", http.StatusInternalServerError)
		return
	}
	page.View = view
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
	http.Redirect(w, r, withPerson("/behaviour?started=1", strings.TrimSpace(r.FormValue("person"))), http.StatusSeeOther)
}

func (s *Server) handleBehaviourPredict(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	if mode != behaviour.ModeBlended {
		mode = behaviour.ModeEmpirical
	}
	var opts []string
	for _, line := range strings.Split(r.FormValue("options"), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			opts = append(opts, t)
		}
	}
	req := behaviour.ScenarioRequest{
		Scenario: r.FormValue("scenario"),
		WorkType: r.FormValue("work_type"),
		Failed:   r.FormValue("failed"),
		Phase:    r.FormValue("phase"),
		Tool:     r.FormValue("tool"),
		PrevWhy:  r.FormValue("prev_why"),
		Options:  opts,
		Mode:     mode,
		TopK:     4,
	}
	var client inference.ChoiceClient
	if mode == behaviour.ModeBlended {
		if c, _, err := evaluation.DecisionClient(evaluation.ConfigPath()); err == nil {
			client = c
		}
	}
	pred, err := behaviour.PredictFor(r.Context(), s.store, client, personKey(requestedPerson(r)), req)
	if err != nil {
		http.Error(w, "prediction failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	renderPage(w, r, http.StatusOK, behaviourPredictResult(pred))
}

func (s *Server) handleBehaviourReplay(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	mode := strings.TrimSpace(r.FormValue("mode"))
	if mode != behaviour.ModeBlended {
		mode = behaviour.ModeEmpirical
	}
	idx, _ := strconv.Atoi(strings.TrimSpace(r.FormValue("index")))
	if idx < 0 {
		idx = 0
	}
	var client inference.ChoiceClient
	if mode == behaviour.ModeBlended {
		if c, _, err := evaluation.DecisionClient(evaluation.ConfigPath()); err == nil {
			client = c
		}
	}
	person := strings.TrimSpace(r.FormValue("person"))
	rc, err := behaviour.SampleReplayFor(r.Context(), s.store, client, personKey(requestedPerson(r)), mode, idx)
	if err != nil {
		renderPage(w, r, http.StatusOK, behaviourVerifyError(err.Error()))
		return
	}
	renderPage(w, r, http.StatusOK, behaviourReplayResult(rc, mode, person))
}

func (s *Server) loadBehaviourPage(person string) (behaviourPage, error) {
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
		page.RunningSince = stampOf(run.StartedAt, timeStyleClock)
	}
	page.Queued = !page.Running && run.Requested
	if run.Status == "error" && strings.TrimSpace(run.Error) != "" {
		page.Notice = "Last pass failed: " + run.Error
	}
	s.setPerson(&page, person)
	summaryJSON := run.SummaryJSON
	sessions, turns := run.SessionsAnalysed, run.TurnsAnalysed
	if page.Person != "" {
		p, err := s.store.GetBehaviourPerson(page.Person)
		if err != nil {
			return behaviourPage{}, err
		}
		if p == nil {
			page.PersonMissing = true
			summaryJSON, sessions, turns = "", 0, 0
		} else {
			summaryJSON, sessions, turns = p.SummaryJSON, p.Sessions, p.Turns
		}
	}
	if !run.LastSuccess.IsZero() {
		page.LastResult = stampedText{
			Before: "Last analysed ",
			At:     stampOf(run.LastSuccess, timeStyleClock),
			After:  fmt.Sprintf(" · %d sessions · %d decisions", sessions, turns),
		}
		if page.PersonMissing {
			page.LastResult.After = ""
		}
	}
	if strings.TrimSpace(summaryJSON) != "" {
		if err := json.Unmarshal([]byte(summaryJSON), &page.Summary); err == nil && page.Summary.TotalTurns > 0 {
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
			if all, err := s.store.ListBehaviourTurns(); err == nil && len(behaviour.TurnsFor(all, page.Person)) > 0 {
				hm := behaviour.EvaluateHoldout(behaviour.TurnsFor(all, page.Person))
				if hm.TestTurns > 0 {
					page.Holdout = hm
					page.HasHoldout = true
				}
			}
		}
	}
	return page, nil
}

func behDelta(v float64) string {
	if v > 0.4 {
		return fmt.Sprintf("+%.0f%%", v)
	}
	if v < -0.4 {
		return fmt.Sprintf("%.0f%%", v)
	}
	return "0%"
}

func behDeltaClass(v float64) string {
	if v >= 2 {
		return "beh-delta beh-delta--up"
	}
	if v <= -2 {
		return "beh-delta beh-delta--down"
	}
	return "beh-delta"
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

type radarSpoke struct {
	X1, Y1, X2, Y2 float64
}

type radarLabel struct {
	X, Y         float64
	Anchor       string
	Lines        []string
	Title        string
	DotX, DotY   float64
	DotClass     string
	SwatchClass  string
	Legend       string
	LegendMeta   string
	LegendDetail string
}

type radarScale struct {
	X, Y float64
	Text string
}

type radarChart struct {
	Rings  []string
	Spokes []radarSpoke
	Shape  string
	Labels []radarLabel
	Scales []radarScale
	Class  string
	Label  string
	CX, CY float64
}

// behRadar lays out one distribution as a radar chart. The axis runs to the
// next 10% at or above the largest share, so a 34% peak is not a speck on a
// 0–100 scale. Fewer than three rows cannot form a polygon.
func behRadar(rows []behaviour.BarRow, kind string) (radarChart, bool) {
	if len(rows) < 3 {
		return radarChart{}, false
	}
	maxPct := 0.0
	for _, row := range rows {
		if row.Pct > maxPct {
			maxPct = row.Pct
		}
	}
	if maxPct <= 0 {
		return radarChart{}, false
	}
	axis := math.Ceil(maxPct/10) * 10
	if axis < 10 {
		axis = 10
	}
	const (
		cx     = 320.0
		cy     = 250.0
		radius = 150.0
	)
	n := len(rows)
	at := func(i int, frac float64) (float64, float64) {
		ang := -math.Pi/2 + 2*math.Pi*float64(i)/float64(n)
		return cx + radius*frac*math.Cos(ang), cy + radius*frac*math.Sin(ang)
	}
	chart := radarChart{Class: "beh-radar-shape--" + kind, CX: cx, CY: cy}
	var shape []string
	var summary []string
	for i, row := range rows {
		x1, y1 := at(i, 1)
		chart.Spokes = append(chart.Spokes, radarSpoke{X1: cx, Y1: cy, X2: x1, Y2: y1})
		frac := row.Pct / axis
		if frac < 0 {
			frac = 0
		}
		if frac > 1 {
			frac = 1
		}
		dx, dy := at(i, frac)
		shape = append(shape, fmt.Sprintf("%.1f,%.1f", dx, dy))
		ang := -math.Pi/2 + 2*math.Pi*float64(i)/float64(n)
		lx := cx + radius*1.28*math.Cos(ang)
		ly := cy + radius*1.28*math.Sin(ang)
		anchor := "middle"
		switch {
		case math.Cos(ang) > 0.35:
			anchor = "start"
		case math.Cos(ang) < -0.35:
			anchor = "end"
		}
		dotClass := "beh-radar-dot--" + kind
		swatch := dotClass
		if kind == "why" {
			if row.IsFriction {
				dotClass = "beh-radar-dot--friction"
			} else {
				dotClass = "beh-radar-dot--progress"
			}
			swatch = dotClass
		}
		title := fmt.Sprintf("%s, %s, %d", row.Label, behPct(row.Pct), row.Count)
		if row.Description != "" {
			title += ". " + row.Description
		}
		chart.Labels = append(chart.Labels, radarLabel{
			X: lx, Y: ly, Anchor: anchor,
			Lines: radarLines(row.Label),
			Title: title,
			DotX:  dx, DotY: dy, DotClass: dotClass, SwatchClass: swatch,
			Legend:       row.Label,
			LegendMeta:   fmt.Sprintf("%s · %d", behPct(row.Pct), row.Count),
			LegendDetail: row.Description,
		})
		summary = append(summary, fmt.Sprintf("%s %s", row.Label, behPct(row.Pct)))
	}
	chart.Shape = strings.Join(shape, " ")
	chart.Label = strings.Join(summary, ", ")
	for _, frac := range []float64{0.25, 0.5, 0.75, 1} {
		var pts []string
		for i := 0; i < n; i++ {
			x, y := at(i, frac)
			pts = append(pts, fmt.Sprintf("%.1f,%.1f", x, y))
		}
		chart.Rings = append(chart.Rings, strings.Join(pts, " "))
		// Sit the ring labels in the wedge between the first two spokes so they
		// do not cover the largest vertex, which is drawn on the top spoke.
		ang := -math.Pi/2 + math.Pi/float64(n)
		chart.Scales = append(chart.Scales, radarScale{
			X:    cx + radius*frac*math.Cos(ang),
			Y:    cy + radius*frac*math.Sin(ang),
			Text: fmt.Sprintf("%.0f%%", axis*frac),
		})
	}
	return chart, true
}

func radarLines(label string) []string {
	if i := strings.Index(label, " / "); i >= 0 {
		return []string{label[:i], strings.TrimSpace(label[i+3:])}
	}
	if len([]rune(label)) <= 16 {
		return []string{label}
	}
	runes := []rune(label)
	mid := len(runes) / 2
	best := -1
	for i, r := range runes {
		if r == ' ' && (best < 0 || absInt(i-mid) < absInt(best-mid)) {
			best = i
		}
	}
	if best <= 0 {
		return []string{label}
	}
	return []string{string(runes[:best]), strings.TrimSpace(string(runes[best+1:]))}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func behF(v float64) string {
	return fmt.Sprintf("%.1f", v)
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

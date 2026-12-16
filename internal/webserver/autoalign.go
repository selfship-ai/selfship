package webserver

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	autoAlignSessionsLimit = 50
	autoAlignCyclesLimit   = 25
)

type autoAlignData struct {
	ActiveCycle      *autoAlignCycleOption
	ViewingCycle     *autoAlignCycleOption
	Cycles           []autoAlignCycleOption
	IsViewingActive  bool
	HasPastCycles    bool
	Stats            storage.AutoAlignStats
	Sessions         []autoAlignSessionRow
	Selected         *autoAlignSessionDetail
	EvaluatedBanner  stampedText
	HasBehaviourData bool
}

type autoAlignCycleOption struct {
	ID               int64
	StartedAt        string
	EndedAt          string
	StartedLabel     stamp
	EndedLabel       stamp
	NextRunLabel     stamp
	SessionsAnalysed int
	TurnsAnalysed    int
	AuditedSessions  int
	EvaluatedTurns   int
	PendingTurns     int
	IsActive         bool
	Selected         bool
	Href             string
	OptionLabel      string
	OptionLocalLabel string
}

type autoAlignSessionRow struct {
	CycleID         int64
	SessionRowID    int64
	Tool            string
	ToolLabel       string
	SessionID       string
	ShortID         string
	Title           string
	WorkspaceBase   string
	EvaluatedTurns  int
	PendingTurns    int
	DTypeEvaluated  int
	DTypeTop1Hits   int
	DTypeTop3Hits   int
	SteeringTop1Pct float64
	SteeringTop3Pct float64
	HasSteeringEval bool
	WhyEvaluated    int
	WhyTop1Hits     int
	WhyTop3Hits     int
	DriverTop1Pct   float64
	DriverTop3Pct   float64
	HasDriverEval   bool
	LastUpdated     stamp
	Selected        bool
	Href            string
	PartialHref     string
}

type autoAlignSessionDetail struct {
	Summary autoAlignSessionRow
	Turns   []autoAlignTurnView
}

type autoAlignTurnView struct {
	TurnIdx            int
	Status             string
	IsPending          bool
	ModeLabel          string
	Model              string
	WorkTypeLabel      string
	Failed             bool
	Phase              string
	PrevWhyLabel       string
	PrevUserExcerpt    string
	AgentExcerpt       string
	SteeringChoices    []behaviour.ChoiceProb
	WhyChoices         []behaviour.ChoiceProb
	Attributions       []behaviour.FeatureShift
	Evidence           []behaviour.EvidenceTurn
	MatchedTurns       int
	TotalTurns         int
	ActualReplyExcerpt string
	ActualDTypeKey     string
	ActualDTypeLabel   string
	ActualDTypeDesc    string
	ActualWhyKey       string
	ActualWhyLabel     string
	ActualWhyDesc      string
	ActualSourceLabel  string
	HasActualWhy       bool
	HitDTypeTop1       bool
	HitDTypeTop3       bool
	HitWhyTop1         bool
	HitWhyTop3         bool
	PredictedAt        stamp
	EvaluatedAt        stamp
}

func (s *Server) handleBehaviourAutoAlign(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	page, err := s.loadBehaviourPage(requestedPerson(r))
	if err != nil {
		http.Error(w, "failed to load behaviour", http.StatusInternalServerError)
		return
	}
	selTool := strings.TrimSpace(r.URL.Query().Get("tool"))
	selSID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	var reqCycleID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("cycle")); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			reqCycleID = id
		}
	}
	aa, err := s.loadAutoAlignData(reqCycleID, selTool, selSID, page.PersonQuery, r)
	if err != nil {
		http.Error(w, "failed to load autoalign", http.StatusInternalServerError)
		return
	}
	page.View = "autoalign"
	page.Started = r.URL.Query().Get("started") == "1"
	page.AutoAlign = aa
	renderPage(w, r, http.StatusOK, behaviourPageView(page))
}

func (s *Server) handleBehaviourAutoAlignSession(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	tool := strings.TrimSpace(r.URL.Query().Get("tool"))
	sid := strings.TrimSpace(r.URL.Query().Get("session_id"))
	if tool == "" || sid == "" {
		http.Error(w, "missing tool or session_id", http.StatusBadRequest)
		return
	}

	var cycleID int64
	if raw := strings.TrimSpace(r.URL.Query().Get("cycle")); raw != "" {
		if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
			cycleID = id
		}
	}
	activeCycle, err := s.store.ActiveAutoAlignCycle()
	if err != nil {
		http.Error(w, "failed to load cycle", http.StatusInternalServerError)
		return
	}
	if cycleID == 0 && activeCycle != nil {
		cycleID = activeCycle.ID
	}
	isViewingActive := activeCycle != nil && cycleID == activeCycle.ID
	person := strings.TrimSpace(r.URL.Query().Get("person"))

	sessions, err := s.store.ListAutoAlignSessionsFor(cycleID, personKey(requestedPerson(r)), autoAlignSessionsLimit)
	if err != nil {
		http.Error(w, "failed to load sessions", http.StatusInternalServerError)
		return
	}
	var matched *autoAlignSessionRow
	for _, raw := range sessions {
		if raw.Tool == tool && raw.SessionID == sid {
			row := buildAutoAlignSessionRow(raw, isViewingActive, true, person)
			matched = &row
			break
		}
	}
	if matched == nil {
		http.NotFound(w, r)
		return
	}
	detail, err := s.loadAutoAlignSessionDetail(*matched)
	if err != nil {
		http.Error(w, "failed to load session turns", http.StatusInternalServerError)
		return
	}
	renderPage(w, r, http.StatusOK, autoAlignDetailPanel(&detail))
}

// handleBehaviourAutoAlignEvaluate checks only sessions active within the current
// cycle (>= T). It never backfills or evaluates pre-T historical sessions.
func (s *Server) handleBehaviourAutoAlignEvaluate(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		http.Error(w, "store unavailable", http.StatusServiceUnavailable)
		return
	}
	res, err := behaviour.EvaluateCurrentCycleSessions(r.Context(), s.store, autoAlignSessionsLimit)
	if err != nil {
		http.Error(w, "failed to check current cycle sessions: "+err.Error(), http.StatusInternalServerError)
		return
	}
	q := url.Values{}
	q.Set("checked", "1")
	if p := strings.TrimSpace(r.FormValue("person")); p != "" {
		q.Set("person", p)
	}
	q.Set("evaluated", strconv.Itoa(res.TurnsEvaluated))
	q.Set("sessions", strconv.Itoa(res.SessionsProcessed))
	if res.TurnsPending > 0 {
		q.Set("pending", strconv.Itoa(res.TurnsPending))
	}
	http.Redirect(w, r, "/behaviour/autoalign?"+q.Encode(), http.StatusSeeOther)
}

func (s *Server) loadAutoAlignData(reqCycleID int64, selTool, selSID, person string, r *http.Request) (autoAlignData, error) {
	rawCycles, err := s.store.ListAutoAlignCycles(autoAlignCyclesLimit)
	if err != nil {
		return autoAlignData{}, err
	}
	behTurns, _ := s.store.ListBehaviourTurns()

	data := autoAlignData{
		HasBehaviourData: len(behTurns) > 0,
	}

	if len(rawCycles) == 0 {
		return data, nil
	}

	// Default to the current active cycle (newest cycle where EndedAt == ""),
	// or the latest cycle if none is marked active.
	activeIdx := 0
	for i, c := range rawCycles {
		if c.IsActive {
			activeIdx = i
			break
		}
	}
	viewingIdx := activeIdx
	if reqCycleID > 0 {
		for i, c := range rawCycles {
			if c.ID == reqCycleID {
				viewingIdx = i
				break
			}
		}
	}

	data.Cycles = make([]autoAlignCycleOption, 0, len(rawCycles))
	for i, c := range rawCycles {
		opt := buildAutoAlignCycleOption(c, i == viewingIdx)
		data.Cycles = append(data.Cycles, opt)
	}
	activeCopy := data.Cycles[activeIdx]
	viewingCopy := data.Cycles[viewingIdx]
	data.ActiveCycle = &activeCopy
	data.ViewingCycle = &viewingCopy
	data.IsViewingActive = viewingIdx == activeIdx
	data.HasPastCycles = len(data.Cycles) > 1

	cycleID := viewingCopy.ID
	stats, err := s.store.GetAutoAlignStatsFor(cycleID, personKey(orDefaultPerson(person)))
	if err != nil {
		return autoAlignData{}, err
	}
	data.Stats = stats

	if r != nil && r.URL.Query().Has("checked") {
		evN, _ := strconv.Atoi(r.URL.Query().Get("evaluated"))
		sessN, _ := strconv.Atoi(r.URL.Query().Get("sessions"))
		pendN, _ := strconv.Atoi(r.URL.Query().Get("pending"))
		since := func(before, after string) stampedText {
			return stampedText{Before: before, At: viewingCopy.StartedLabel, After: after}
		}
		switch {
		case evN == 0 && pendN == 0 && sessN > 0:
			data.EvaluatedBanner = since(fmt.Sprintf("Checked %d active-cycle sessions — all turns since ", sessN), " are up to date.")
		case evN == 0 && pendN == 0:
			data.EvaluatedBanner = since("No new sessions have arrived since ", " yet.")
		case pendN > 0 && evN > 0:
			data.EvaluatedBanner = since(fmt.Sprintf("Evaluated %d turns and logged %d pending live turns across %d sessions since ", evN, pendN, sessN), ".")
		case pendN > 0:
			data.EvaluatedBanner = since(fmt.Sprintf("Logged %d pending live turns across %d sessions since ", pendN, sessN), ".")
		default:
			data.EvaluatedBanner = since(fmt.Sprintf("Evaluated %d turns across %d sessions since ", evN, sessN), ".")
		}
	}

	rawSessions, err := s.store.ListAutoAlignSessionsFor(cycleID, personKey(orDefaultPerson(person)), autoAlignSessionsLimit)
	if err != nil {
		return autoAlignData{}, err
	}
	if len(rawSessions) == 0 {
		return data, nil
	}

	selectedIdx := 0
	if selTool != "" && selSID != "" {
		for i, rs := range rawSessions {
			if rs.Tool == selTool && rs.SessionID == selSID {
				selectedIdx = i
				break
			}
		}
	}

	data.Sessions = make([]autoAlignSessionRow, 0, len(rawSessions))
	for i, rs := range rawSessions {
		data.Sessions = append(data.Sessions, buildAutoAlignSessionRow(rs, data.IsViewingActive, i == selectedIdx, person))
	}

	detail, err := s.loadAutoAlignSessionDetail(data.Sessions[selectedIdx])
	if err != nil {
		return autoAlignData{}, err
	}
	data.Selected = &detail
	return data, nil
}

func (s *Server) loadAutoAlignSessionDetail(summary autoAlignSessionRow) (autoAlignSessionDetail, error) {
	rawTurns, err := s.store.ListAutoAlignTurnsBySession(summary.CycleID, summary.Tool, summary.SessionID)
	if err != nil {
		return autoAlignSessionDetail{}, err
	}
	turns := make([]autoAlignTurnView, 0, len(rawTurns))
	for _, rt := range rawTurns {
		turns = append(turns, buildAutoAlignTurnView(rt))
	}
	return autoAlignSessionDetail{
		Summary: summary,
		Turns:   turns,
	}, nil
}

func buildAutoAlignCycleOption(c storage.AutoAlignCycle, selected bool) autoAlignCycleOption {
	startedLabel := formatAutoAlignWhen(c.StartedAt)
	endedLabel := formatAutoAlignWhen(c.EndedAt)
	var nextRunLabel stamp
	if c.IsActive {
		if t, err := parseAutoAlignTimestamp(c.StartedAt); err == nil {
			nextRunLabel = stampOf(t.Add(behaviour.RunInterval()), timeStyleShort)
		}
	}
	href := "/behaviour/autoalign"
	if !c.IsActive {
		href = "/behaviour/autoalign?cycle=" + strconv.FormatInt(c.ID, 10)
	}
	// An <option> cannot hold a <time>, so LocalLabel marks each time as
	// {RFC 3339} for app.js to rewrite.
	var label, localLabel string
	if c.IsActive {
		label = fmt.Sprintf("Active · since %s (%d eval)", startedLabel, c.EvaluatedTurns)
		localLabel = fmt.Sprintf("Active · since %s (%d eval)", timeToken(startedLabel), c.EvaluatedTurns)
	} else {
		label = fmt.Sprintf("Cycle #%d · %s – %s (%d eval)", c.ID, startedLabel, endedLabel, c.EvaluatedTurns)
		localLabel = fmt.Sprintf("Cycle #%d · %s – %s (%d eval)", c.ID, timeToken(startedLabel), timeToken(endedLabel), c.EvaluatedTurns)
	}
	return autoAlignCycleOption{
		ID:               c.ID,
		StartedAt:        c.StartedAt,
		EndedAt:          c.EndedAt,
		StartedLabel:     startedLabel,
		EndedLabel:       endedLabel,
		NextRunLabel:     nextRunLabel,
		SessionsAnalysed: c.SessionsAnalysed,
		TurnsAnalysed:    c.TurnsAnalysed,
		AuditedSessions:  c.AuditedSessions,
		EvaluatedTurns:   c.EvaluatedTurns,
		PendingTurns:     c.PendingTurns,
		IsActive:         c.IsActive,
		Selected:         selected,
		Href:             href,
		OptionLabel:      label,
		OptionLocalLabel: localLabel,
	}
}

func buildAutoAlignSessionRow(r storage.AutoAlignSessionSummary, isViewingActive, selected bool, person string) autoAlignSessionRow {
	title := oneLine(r.Title, 110)
	if title == "" {
		title = shortSessionID(r.SessionID)
	}
	ws := ""
	if r.Workspace != "" {
		ws = filepath.Base(r.Workspace)
	}
	q := url.Values{}
	if !isViewingActive && r.CycleID > 0 {
		q.Set("cycle", strconv.FormatInt(r.CycleID, 10))
	}
	q.Set("tool", r.Tool)
	q.Set("session_id", r.SessionID)
	if person != "" {
		q.Set("person", person)
	}
	qs := q.Encode()

	partialQ := url.Values{}
	if r.CycleID > 0 {
		partialQ.Set("cycle", strconv.FormatInt(r.CycleID, 10))
	}
	partialQ.Set("tool", r.Tool)
	partialQ.Set("session_id", r.SessionID)
	if person != "" {
		partialQ.Set("person", person)
	}

	row := autoAlignSessionRow{
		CycleID:        r.CycleID,
		SessionRowID:   r.SessionRowID,
		Tool:           r.Tool,
		ToolLabel:      behaviour.ToolLabel(r.Tool),
		SessionID:      r.SessionID,
		ShortID:        shortSessionID(r.SessionID),
		Title:          title,
		WorkspaceBase:  ws,
		EvaluatedTurns: r.EvaluatedTurns,
		PendingTurns:   r.PendingTurns,
		DTypeEvaluated: r.DTypeEvaluated,
		DTypeTop1Hits:  r.DTypeTop1Hits,
		DTypeTop3Hits:  r.DTypeTop3Hits,
		WhyEvaluated:   r.WhyEvaluated,
		WhyTop1Hits:    r.WhyTop1Hits,
		WhyTop3Hits:    r.WhyTop3Hits,
		LastUpdated:    formatAutoAlignWhen(r.LastUpdatedAt),
		Selected:       selected,
		Href:           "/behaviour/autoalign?" + qs,
		PartialHref:    "/behaviour/autoalign/session?" + partialQ.Encode(),
	}
	if r.DTypeEvaluated > 0 {
		row.HasSteeringEval = true
		row.SteeringTop1Pct = 100 * float64(r.DTypeTop1Hits) / float64(r.DTypeEvaluated)
		row.SteeringTop3Pct = 100 * float64(r.DTypeTop3Hits) / float64(r.DTypeEvaluated)
	}
	if r.WhyEvaluated > 0 {
		row.HasDriverEval = true
		row.DriverTop1Pct = 100 * float64(r.WhyTop1Hits) / float64(r.WhyEvaluated)
		row.DriverTop3Pct = 100 * float64(r.WhyTop3Hits) / float64(r.WhyEvaluated)
	}
	return row
}

func buildAutoAlignTurnView(t storage.AutoAlignTurn) autoAlignTurnView {
	modeLabel := "Empirical"
	if t.Mode == behaviour.ModeBlended {
		modeLabel = "Blended"
	}
	workLabel := ""
	if t.WorkType != "" {
		workLabel = behaviour.IntentLabel(t.WorkType)
	}
	prevWhyLabel := ""
	if t.PrevWhy != "" {
		prevWhyLabel = behaviour.WhyLabel(t.PrevWhy)
	}
	hasWhy := t.ActualWhy != "" && t.ActualWhy != "unclear"
	return autoAlignTurnView{
		TurnIdx:            t.TurnIdx,
		Status:             t.Status,
		IsPending:          t.Status == storage.AutoAlignStatusPending,
		ModeLabel:          modeLabel,
		Model:              t.Model,
		WorkTypeLabel:      workLabel,
		Failed:             t.PrevFailed > 0,
		Phase:              t.Phase,
		PrevWhyLabel:       prevWhyLabel,
		PrevUserExcerpt:    displayUserText(t.PrevUserExcerpt),
		AgentExcerpt:       t.AgentExcerpt,
		SteeringChoices:    behaviour.DecodeChoicesJSON(t.SteeringJSON),
		WhyChoices:         behaviour.DecodeChoicesJSON(t.WhyJSON),
		Attributions:       behaviour.DecodeAttributionsJSON(t.AttributionsJSON),
		Evidence:           displayEvidence(behaviour.DecodeEvidenceJSON(t.EvidenceJSON)),
		MatchedTurns:       t.MatchedTurns,
		TotalTurns:         t.TotalTurns,
		ActualReplyExcerpt: displayUserText(t.ActualReplyExcerpt),
		ActualDTypeKey:     t.ActualDType,
		ActualDTypeLabel:   behaviour.DTypeLabel(t.ActualDType),
		ActualDTypeDesc:    behaviour.DTypeDesc(t.ActualDType),
		ActualWhyKey:       t.ActualWhy,
		ActualWhyLabel:     behaviour.WhyLabel(t.ActualWhy),
		ActualWhyDesc:      behaviour.WhyDesc(t.ActualWhy),
		ActualSourceLabel:  autoAlignSourceLabel(t.ActualSource),
		HasActualWhy:       hasWhy,
		HitDTypeTop1:       t.HitDTypeTop1,
		HitDTypeTop3:       t.HitDTypeTop3,
		HitWhyTop1:         t.HitWhyTop1,
		HitWhyTop3:         t.HitWhyTop3,
		PredictedAt:        formatAutoAlignWhen(t.PredictedAt),
		EvaluatedAt:        formatAutoAlignWhen(t.EvaluatedAt),
	}
}

// skillPrefix starts the text Claude Code stores as the person's message when
// they run a skill: the skill's folder, then its whole body.
const skillPrefix = "Base directory for this skill:"

// displayUserText shows a skill run as "/name (skill)" instead of the skill's
// body, which the harness wrote and the person never typed. The turn is still
// scored: running a skill is a real steering move.
func displayUserText(s string) string {
	rest, ok := strings.CutPrefix(strings.TrimSpace(s), skillPrefix)
	if !ok {
		return s
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "Ran a skill"
	}
	return "/" + filepath.Base(fields[0]) + " (skill)"
}

func displayEvidence(ev []behaviour.EvidenceTurn) []behaviour.EvidenceTurn {
	for i := range ev {
		ev[i].PrevUser = displayUserText(ev[i].PrevUser)
		ev[i].ActualReply = displayUserText(ev[i].ActualReply)
	}
	return ev
}

// choiceRank is the 1-based rank of key among choices, or 0 when it is not
// among them.
func choiceRank(choices []behaviour.ChoiceProb, key string) int {
	if key == "" {
		return 0
	}
	for i, c := range choices {
		if c.Key == key {
			return i + 1
		}
	}
	return 0
}

// aaResult describes how one prediction row compares with what happened.
type aaResult struct {
	Text  string
	Class string
}

func autoAlignRowResult(pending, scored bool, rank int) aaResult {
	switch {
	case pending:
		return aaResult{Text: "Waiting", Class: "beh-badge beh-badge--pending"}
	case !scored:
		return aaResult{Text: "Not scored", Class: "beh-badge aa-badge--muted"}
	case rank == 1:
		return aaResult{Text: "✓ Top guess", Class: "beh-badge beh-badge--hit"}
	case rank > 1:
		return aaResult{Text: "≈ Guess #" + strconv.Itoa(rank), Class: "beh-badge beh-badge--near"}
	default:
		return aaResult{Text: "✗ Missed", Class: "beh-badge beh-badge--miss"}
	}
}

// autoAlignVerdict is the card's one-line summary of the two predictions.
func autoAlignVerdict(t autoAlignTurnView) aaResult {
	if t.IsPending {
		return aaResult{Text: "Waiting for your reply", Class: "beh-badge beh-badge--pending"}
	}
	total, right := 1, 0
	if t.HitDTypeTop1 {
		right++
	}
	if t.HasActualWhy {
		total++
		if t.HitWhyTop1 {
			right++
		}
	}
	near := t.HitDTypeTop3 || (t.HasActualWhy && t.HitWhyTop3)
	switch {
	case right == total:
		return aaResult{Text: "Top guess right", Class: "beh-badge beh-badge--hit"}
	case right > 0:
		return aaResult{Text: "Partly right", Class: "beh-badge beh-badge--near"}
	case near:
		return aaResult{Text: "Close: in top 3", Class: "beh-badge beh-badge--near"}
	default:
		return aaResult{Text: "Missed", Class: "beh-badge beh-badge--miss"}
	}
}

func autoAlignSourceLabel(src string) string {
	switch src {
	case "behaviour_turn":
		return "Behaviour model"
	case "behaviour_cache":
		return "Cached classifier"
	case "llm":
		return "Live classifier"
	case "heuristic":
		return "Live heuristic (finalizes at cycle close)"
	default:
		return src
	}
}

func parseAutoAlignTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, raw)
}

func formatAutoAlignWhen(raw string) stamp {
	return stampRaw(raw, timeStyleShort)
}

func shortSessionID(id string) string {
	if len(id) <= 10 {
		return id
	}
	return id[:10]
}

// aaPoints renders a difference between two percentages in percentage points.
func aaPoints(v float64) string {
	if v < 0 {
		v = -v
	}
	if v < 0.5 {
		return "no"
	}
	return fmt.Sprintf("%.0f points", v)
}

// aaSignedPoints is aaPoints with a sign, for a guess compared with usual.
func aaSignedPoints(v float64) string {
	switch {
	case v >= 0.5:
		return fmt.Sprintf("+%.0f pts", v)
	case v <= -0.5:
		return fmt.Sprintf("−%.0f pts", -v)
	default:
		return "±0 pts"
	}
}

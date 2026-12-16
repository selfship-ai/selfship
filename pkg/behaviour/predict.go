package behaviour

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"unicode"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	ModeEmpirical = "empirical"
	ModeBlended   = "blended"
)

// ScenarioRequest describes a hypothetical or replayed situation to predict.
type ScenarioRequest struct {
	Scenario string   `json:"scenario"`
	WorkType string   `json:"work_type"` // "" or "auto", or one of plan/build/debug/verify/review/ship/ops/research/write
	Failed   string   `json:"failed"`    // "" or "auto", "clean", "failed"
	Phase    string   `json:"phase"`     // "", "early", "mid", "late"
	Tool     string   `json:"tool"`      // "", "cursor", "claude_code", ...
	PrevWhy  string   `json:"prev_why"`  // "", or a why key
	Options  []string `json:"options"`   // optional 2-4 custom concrete choices
	Mode     string   `json:"mode"`      // "empirical" or "blended"
	TopK     int      `json:"top_k"`     // default 4
}

// ChoiceProb is one predicted choice with its calibrated probability and baseline comparison.
type ChoiceProb struct {
	Key          string  `json:"key"`
	Label        string  `json:"label"`
	Description  string  `json:"description,omitempty"`
	Prob         float64 `json:"prob"`          // 0..100
	EmpiricalPct float64 `json:"empirical_pct"` // pure empirical 0..100
	BaselinePct  float64 `json:"baseline_pct"`  // overall personal baseline 0..100
	DeltaPct     float64 `json:"delta_pct"`     // Prob - BaselinePct
	IsFriction   bool    `json:"is_friction,omitempty"`
}

// FeatureShift explains how one learned behavioral association moved the prediction.
type FeatureShift struct {
	Feature   string  `json:"feature"`
	SampleN   int     `json:"sample_n"`
	TopChoice string  `json:"top_choice"`
	DeltaPct  float64 `json:"delta_pct"`
}

// EvidenceTurn is a real past turn from the user's history matching the scenario.
type EvidenceTurn struct {
	SessionRowID int64  `json:"session_row_id"`
	Tool         string `json:"tool"`
	ToolLabel    string `json:"tool_label"`
	SessionID    string `json:"session_id"`
	Idx          int    `json:"idx"`
	WorkType     string `json:"work_type"`
	Failed       bool   `json:"failed"`
	PrevUser     string `json:"prev_user"`
	AgentReply   string `json:"agent_reply"`
	ActualReply  string `json:"actual_reply"`
	ActualDType  string `json:"actual_dtype"`
	ActualWhy    string `json:"actual_why"`
}

// Prediction is the output of the behaviour verification engine for one scenario.
type Prediction struct {
	Mode             string         `json:"mode"`
	UsedJev          bool           `json:"used_jev"`
	InferredWorkType string         `json:"inferred_work_type,omitempty"`
	InferredFailed   string         `json:"inferred_failed,omitempty"`
	MatchedTurns     int            `json:"matched_turns"`
	TotalTurns       int            `json:"total_turns"`
	SteeringChoices  []ChoiceProb   `json:"steering_choices"`
	WhyChoices       []ChoiceProb   `json:"why_choices"`
	CustomChoices    []ChoiceProb   `json:"custom_choices,omitempty"`
	Attributions     []FeatureShift `json:"attributions"`
	Evidence         []EvidenceTurn `json:"evidence"`
	Warning          string         `json:"warning,omitempty"`
	// EveryoneFallback is set when the person had fewer than MinPersonTurns
	// decision turns, so the prediction used everyone's turns.
	EveryoneFallback bool `json:"everyone_fallback,omitempty"`
}

// HoldoutMetrics summarizes chronological holdout accuracy and calibration of
// the learned empirical associations on the last 25% of sessions.
type HoldoutMetrics struct {
	TrainSessions int     `json:"train_sessions"`
	TestSessions  int     `json:"test_sessions"`
	TestTurns     int     `json:"test_turns"`
	DTypeTop1     float64 `json:"dtype_top1"`
	DTypeTop3     float64 `json:"dtype_top3"`
	DTypeBrier    float64 `json:"dtype_brier"`
	DTypeMajority float64 `json:"dtype_majority"`
	WhyTop1       float64 `json:"why_top1"`
	WhyTop3       float64 `json:"why_top3"`
	WhyBrier      float64 `json:"why_brier"`
	WhyMajority   float64 `json:"why_majority"`
}

// ReplayCase pairs a real past turn (with the human reply hidden before reveal)
// against the model's prediction trained only on earlier sessions.
type ReplayCase struct {
	Index        int        `json:"index"`
	TotalPool    int        `json:"total_pool"`
	SessionRowID int64      `json:"session_row_id"`
	Tool         string     `json:"tool"`
	ToolLabel    string     `json:"tool_label"`
	SessionID    string     `json:"session_id"`
	Idx          int        `json:"idx"`
	WorkType     string     `json:"work_type"`
	Failed       bool       `json:"failed"`
	Phase        string     `json:"phase"`
	PrevWhy      string     `json:"prev_why,omitempty"`
	PrevUser     string     `json:"prev_user"`
	AgentReply   string     `json:"agent_reply"`
	ActualReply  string     `json:"actual_reply"`
	ActualDType  string     `json:"actual_dtype"`
	ActualWhy    string     `json:"actual_why"`
	Prediction   Prediction `json:"prediction"`
	HitDTypeTop1 bool       `json:"hit_dtype_top1"`
	HitDTypeTop3 bool       `json:"hit_dtype_top3"`
	HitWhyTop1   bool       `json:"hit_why_top1"`
	HitWhyTop3   bool       `json:"hit_why_top3"`
}

var (
	dtypeClasses = []string{
		"pivot", "seek_clarity", "verify_first", "choose_approach",
		"approve_ship", "correct_reject", "narrow_scope", "none",
	}
	whyClasses = []string{
		"ready_to_advance", "distrust_or_error", "needs_research", "different_pov",
		"risk_or_safety", "scope_or_focus", "did_not_understand", "priority_shift",
	}
)

type condTable struct {
	classes []string
	total   float64
	counts  map[string]float64
	byFeat  map[string]map[string]float64
	featTot map[string]float64
}

func newCondTable(classes []string) *condTable {
	return &condTable{
		classes: classes,
		counts:  map[string]float64{},
		byFeat:  map[string]map[string]float64{},
		featTot: map[string]float64{},
	}
}

func (ct *condTable) add(label string, feats []string) {
	if label == "" {
		return
	}
	valid := false
	for _, c := range ct.classes {
		if c == label {
			valid = true
			break
		}
	}
	if !valid {
		return
	}
	ct.total++
	ct.counts[label]++
	for _, f := range feats {
		if ct.byFeat[f] == nil {
			ct.byFeat[f] = map[string]float64{}
		}
		ct.byFeat[f][label]++
		ct.featTot[f]++
	}
}

func (ct *condTable) baseline() map[string]float64 {
	out := make(map[string]float64, len(ct.classes))
	k := float64(len(ct.classes))
	denom := ct.total + k
	for _, c := range ct.classes {
		out[c] = (ct.counts[c] + 1.0) / denom
	}
	return out
}

func (ct *condTable) condGiven(feat string, m float64, base map[string]float64) (map[string]float64, int) {
	n := ct.featTot[feat]
	out := make(map[string]float64, len(ct.classes))
	if n <= 0 {
		for _, c := range ct.classes {
			out[c] = base[c]
		}
		return out, 0
	}
	fc := ct.byFeat[feat]
	denom := n + m
	for _, c := range ct.classes {
		out[c] = (fc[c] + m*base[c]) / denom
	}
	return out, int(n)
}

func (ct *condTable) predict(feats []string) (map[string]float64, map[string]float64) {
	base := ct.baseline()
	logp := make(map[string]float64, len(ct.classes))
	for _, c := range ct.classes {
		logp[c] = math.Log(math.Max(base[c], 1e-9))
	}
	for _, f := range feats {
		isPair := strings.HasPrefix(f, "pair:")
		m := 10.0
		w := 0.65
		minN := 5
		if isPair {
			m = 15.0
			w = 0.45
			minN = 20
		}
		cond, n := ct.condGiven(f, m, base)
		if n < minN {
			continue
		}
		for _, c := range ct.classes {
			ratio := math.Max(cond[c], 1e-9) / math.Max(base[c], 1e-9)
			logp[c] += w * math.Log(ratio)
		}
	}
	return softmaxMap(logp, ct.classes), base
}

func softmaxMap(logp map[string]float64, classes []string) map[string]float64 {
	maxv := math.Inf(-1)
	for _, c := range classes {
		if logp[c] > maxv {
			maxv = logp[c]
		}
	}
	sum := 0.0
	out := make(map[string]float64, len(classes))
	for _, c := range classes {
		v := math.Exp(logp[c] - maxv)
		out[c] = v
		sum += v
	}
	if sum <= 0 {
		u := 1.0 / float64(len(classes))
		for _, c := range classes {
			out[c] = u
		}
		return out
	}
	for _, c := range classes {
		out[c] /= sum
	}
	return out
}

// AssociationModel holds smoothed empirical distributions learned from stored turns.
type AssociationModel struct {
	TotalTurns int
	dtype      *condTable
	why        *condTable
}

// NewAssociationModel trains an empirical association model from stored turns.
func NewAssociationModel(turns []storage.BehaviourTurn) *AssociationModel {
	m := &AssociationModel{
		TotalTurns: len(turns),
		dtype:      newCondTable(dtypeClasses),
		why:        newCondTable(whyClasses),
	}
	prevWhyBySess := map[string]string{}
	for _, t := range turns {
		sk := t.Tool + "\x00" + t.SessionID
		pw := prevWhyBySess[sk]
		feats := turnFeatures(t.PrevIntent, failedState(t.PrevFailed > 0), t.Phase, t.Tool, pw)
		if t.DType != "" {
			m.dtype.add(t.DType, feats)
		}
		if t.DType != "" && t.DType != "none" && t.Why != "" && t.Why != "unclear" {
			m.why.add(t.Why, feats)
			prevWhyBySess[sk] = t.Why
		}
	}
	return m
}

func failedState(failed bool) string {
	if failed {
		return "failed"
	}
	return "clean"
}

func turnFeatures(workType, failed, phase, tool, prevWhy string) []string {
	var feats []string
	workType = normalizeOpt(workType)
	failed = normalizeOpt(failed)
	phase = normalizeOpt(phase)
	tool = normalizeOpt(tool)
	prevWhy = normalizeOpt(prevWhy)

	if workType != "" && workType != "continue" {
		feats = append(feats, "intent="+workType)
	}
	if failed == "clean" || failed == "failed" {
		feats = append(feats, "failed="+failed)
	}
	if phase == "early" || phase == "mid" || phase == "late" {
		feats = append(feats, "phase="+phase)
	}
	if tool != "" {
		feats = append(feats, "tool="+tool)
	}
	if prevWhy != "" && prevWhy != "unclear" {
		feats = append(feats, "prev_why="+prevWhy)
	}
	if workType != "" && workType != "continue" && (failed == "clean" || failed == "failed") {
		feats = append(feats, "pair:intent="+workType+"+failed="+failed)
	}
	return feats
}

func normalizeOpt(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "auto" || s == "any" {
		return ""
	}
	return s
}

func featureLabel(f string) string {
	switch {
	case strings.HasPrefix(f, "pair:intent="):
		rest := strings.TrimPrefix(f, "pair:intent=")
		parts := strings.Split(rest, "+failed=")
		if len(parts) == 2 {
			st := "clean step"
			if parts[1] == "failed" {
				st = "tool failed"
			}
			return fmt.Sprintf("%s + %s", IntentLabel(parts[0]), st)
		}
	case strings.HasPrefix(f, "intent="):
		return "Work type: " + IntentLabel(strings.TrimPrefix(f, "intent="))
	case f == "failed=failed":
		return "Agent tool/test failed"
	case f == "failed=clean":
		return "Clean agent step"
	case strings.HasPrefix(f, "phase="):
		p := strings.TrimPrefix(f, "phase=")
		return "Session phase: " + strings.ToUpper(p[:1]) + p[1:]
	case strings.HasPrefix(f, "tool="):
		return "Agent: " + ToolLabel(strings.TrimPrefix(f, "tool="))
	case strings.HasPrefix(f, "prev_why="):
		return "Previous driver: " + WhyLabel(strings.TrimPrefix(f, "prev_why="))
	}
	return f
}

// Predict evaluates a scenario against the learned behavioral associations in store.
func Predict(ctx context.Context, store *storage.Store, client inference.ChoiceClient, req ScenarioRequest) (Prediction, error) {
	return PredictFor(ctx, store, client, "", req)
}

// PredictFor is Predict for one person: it learns from that person's turns,
// or from everyone's when they have fewer than MinPersonTurns. An empty
// person learns from everyone.
func PredictFor(ctx context.Context, store *storage.Store, client inference.ChoiceClient, person string, req ScenarioRequest) (Prediction, error) {
	all, err := store.ListBehaviourTurns()
	if err != nil {
		return Prediction{}, err
	}
	turns, personal := ModelTurns(all, person)
	model := NewAssociationModel(turns)
	pred, err := predictWithModel(ctx, store, client, model, turns, req, "")
	pred.EveryoneFallback = person != "" && !personal
	return pred, err
}

func predictWithModel(
	ctx context.Context,
	store *storage.Store,
	client inference.ChoiceClient,
	model *AssociationModel,
	allTurns []storage.BehaviourTurn,
	req ScenarioRequest,
	excludeSess string,
) (Prediction, error) {
	return predictWithModelCached(ctx, store, client, model, allTurns, req, excludeSess, nil)
}

type cachedSessionSteps struct {
	rowID int64
	steps []skills.Step
}

func predictWithModelCached(
	ctx context.Context,
	store *storage.Store,
	client inference.ChoiceClient,
	model *AssociationModel,
	allTurns []storage.BehaviourTurn,
	req ScenarioRequest,
	excludeSess string,
	stepCache map[string]cachedSessionSteps,
) (Prediction, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != ModeBlended {
		mode = ModeEmpirical
	}
	topK := req.TopK
	if topK <= 0 {
		topK = 4
	}

	pred := Prediction{
		Mode:       mode,
		TotalTurns: model.TotalTurns,
	}

	scenario := strings.TrimSpace(req.Scenario)
	workType := normalizeOpt(req.WorkType)
	failed := normalizeOpt(req.Failed)
	phase := normalizeOpt(req.Phase)
	tool := normalizeOpt(req.Tool)
	prevWhy := normalizeOpt(req.PrevWhy)

	if workType == "" && scenario != "" {
		if mode == ModeBlended && client != nil {
			callCtx, cancel := context.WithTimeout(ctx, callTimeout)
			ans, err := client.Choice(callCtx, inference.RedactSecrets("[Scenario]\n"+tailRunes(scenario, 2500)),
				"Decide what kind of work the scenario is currently in.", intentCriteria)
			cancel()
			if err == nil && ans.Choice != "" && ans.Choice != "continue" {
				workType = ans.Choice
				pred.InferredWorkType = IntentLabel(workType)
			}
		}
		if workType == "" {
			if kw := inferWorkTypeKeywords(scenario); kw != "" {
				workType = kw
				pred.InferredWorkType = IntentLabel(workType)
			}
		}
	}
	if failed == "" && scenario != "" {
		if inferFailedKeywords(scenario) {
			failed = "failed"
			pred.InferredFailed = "Tool/test failed"
		}
	}

	feats := turnFeatures(workType, failed, phase, tool, prevWhy)
	empDType, baseDType := model.dtype.predict(feats)
	empWhy, baseWhy := model.why.predict(feats)

	finalDType := copyDist(empDType)
	finalWhy := copyDist(empWhy)

	// Attributions from the empirical association model.
	pred.Attributions = computeAttributions(model.why, feats, baseWhy)
	pred.MatchedTurns = countMatchingTurns(allTurns, workType, failed, tool)

	// Clean custom options (up to 4 non-empty lines).
	var opts []string
	for _, o := range req.Options {
		o = strings.TrimSpace(o)
		if o != "" {
			opts = append(opts, o)
		}
		if len(opts) == 4 {
			break
		}
	}

	// Evidence retrieval from real stored sessions.
	if store != nil && len(allTurns) > 0 {
		pred.Evidence = retrieveEvidenceCached(store, allTurns, workType, failed, tool, phase, scenario, excludeSess, 3, stepCache)
	}

	// Optional Jev blend when requested and configured.
	if mode == ModeBlended {
		if client == nil {
			pred.Warning = "No decision provider configured; showing pure learned empirical associations."
		} else if scenario == "" {
			pred.Warning = "Enter scenario text to blend Jev with your learned associations; showing empirical associations."
		} else {
			profileCtx := formatProfileForJev(scenario, feats, empDType, empWhy, pred.Evidence)
			var wg sync.WaitGroup
			var jevDType, jevWhy, jevCustom map[string]float64
			var errD, errW, errC error

			wg.Add(2)
			go func() {
				defer wg.Done()
				callCtx, cancel := context.WithTimeout(ctx, callTimeout)
				defer cancel()
				ans, err := client.Choice(callCtx, profileCtx, predictDTypeInstr, dtypeCriteria)
				if err != nil {
					errD = err
					return
				}
				jevDType = normalizeAnswerProbs(ans, dtypeClasses)
			}()
			go func() {
				defer wg.Done()
				callCtx, cancel := context.WithTimeout(ctx, callTimeout)
				defer cancel()
				ans, err := client.Choice(callCtx, profileCtx, predictWhyInstr, whyPredictCriteria())
				if err != nil {
					errW = err
					return
				}
				jevWhy = normalizeAnswerProbs(ans, whyClasses)
			}()
			if len(opts) >= 2 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					crit := map[string]string{}
					keys := make([]string, len(opts))
					for i, o := range opts {
						k := fmt.Sprintf("option_%d", i+1)
						keys[i] = k
						crit[k] = o
					}
					callCtx, cancel := context.WithTimeout(ctx, callTimeout)
					defer cancel()
					ans, err := client.Choice(callCtx, profileCtx, predictCustomInstr, crit)
					if err != nil {
						errC = err
						return
					}
					jevCustom = normalizeAnswerProbs(ans, keys)
				}()
			}
			wg.Wait()

			if errD == nil && len(jevDType) > 0 {
				finalDType = blendDists(empDType, jevDType, dtypeClasses, 0.45)
				pred.UsedJev = true
			}
			if errW == nil && len(jevWhy) > 0 {
				finalWhy = blendDists(empWhy, jevWhy, whyClasses, 0.45)
				pred.UsedJev = true
			}
			if errD != nil || errW != nil || errC != nil {
				first := errD
				if first == nil {
					first = errW
				}
				if first == nil {
					first = errC
				}
				pred.Warning = fmt.Sprintf("Jev call failed (%v); fell back to learned empirical associations.", first)
			}
			if len(opts) >= 2 && len(jevCustom) > 0 {
				pred.CustomChoices = buildCustomChoices(opts, jevCustom)
			}
		}
	}

	if len(opts) >= 2 && len(pred.CustomChoices) == 0 {
		pred.CustomChoices = scoreCustomEmpirical(opts, finalDType, finalWhy)
	}

	pred.SteeringChoices = rankChoices(finalDType, empDType, baseDType, dtypeClasses, topK, false)
	pred.WhyChoices = rankChoices(finalWhy, empWhy, baseWhy, whyClasses, topK, true)
	return pred, nil
}

const (
	predictDTypeInstr = "Given the coding scenario and this person's learned empirical decision profile, " +
		"predict which steering move this person is most likely to make next."
	predictWhyInstr = "Given the coding scenario and this person's learned empirical decision profile, " +
		"predict the primary underlying reason driving this person's next decision."
	predictCustomInstr = "Given the coding scenario and this person's learned empirical decision profile, " +
		"predict which of the candidate choices this person is most likely to pick."
)

func whyPredictCriteria() map[string]string {
	m := make(map[string]string, len(whyClasses))
	for _, k := range whyClasses {
		m[k] = whyCriteria[k]
	}
	return m
}

func formatProfileForJev(scenario string, feats []string, empDType, empWhy map[string]float64, ev []EvidenceTurn) string {
	var b strings.Builder
	b.WriteString("[Scenario]\n")
	b.WriteString(inference.RedactSecrets(tailRunes(scenario, 2500)))
	b.WriteString("\n\n[Person's learned empirical priors for this context]\n")
	if len(feats) > 0 {
		var fl []string
		for _, f := range feats {
			if !strings.HasPrefix(f, "pair:") {
				fl = append(fl, featureLabel(f))
			}
		}
		b.WriteString("Active context: " + strings.Join(fl, ", ") + "\n")
	}
	b.WriteString("Top steering tendencies: ")
	b.WriteString(formatTopDist(empDType, dtypeClasses, DTypeLabel, 4))
	b.WriteString("\nTop decision drivers: ")
	b.WriteString(formatTopDist(empWhy, whyClasses, WhyLabel, 4))
	if len(ev) > 0 {
		b.WriteString("\n\n[Similar past moments from this person's history]\n")
		for i, e := range ev {
			if i >= 2 {
				break
			}
			b.WriteString(fmt.Sprintf("- (%s, %s) Agent said: %q -> Person replied: %q [%s / %s]\n",
				e.WorkType, failedWord(e.Failed),
				inference.RedactSecrets(clipSnippet(e.AgentReply, 140)),
				inference.RedactSecrets(clipSnippet(e.ActualReply, 140)),
				e.ActualDType, e.ActualWhy,
			))
		}
	}
	return b.String()
}

func formatTopDist(dist map[string]float64, classes []string, labelFn func(string) string, k int) string {
	type kv struct {
		c string
		p float64
	}
	var all []kv
	for _, c := range classes {
		all = append(all, kv{c, dist[c]})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].p > all[j].p })
	if len(all) > k {
		all = all[:k]
	}
	parts := make([]string, len(all))
	for i, x := range all {
		parts[i] = fmt.Sprintf("%s %.0f%%", labelFn(x.c), 100*x.p)
	}
	return strings.Join(parts, ", ")
}

func failedWord(b bool) string {
	if b {
		return "tool failed"
	}
	return "clean step"
}

func normalizeAnswerProbs(ans inference.ChoiceAnswer, classes []string) map[string]float64 {
	out := make(map[string]float64, len(classes))
	sum := 0.0
	for _, c := range classes {
		if p, ok := ans.Probabilities[c]; ok && p > 0 {
			out[c] = p
			sum += p
		}
	}
	if sum > 0 {
		for _, c := range classes {
			out[c] = out[c] / sum
		}
		return out
	}
	// Fallback when a provider returns only Choice + Confidence.
	conf := ans.Confidence
	if conf <= 0 || conf >= 1 {
		conf = 0.65
	}
	rest := (1.0 - conf) / float64(max(1, len(classes)-1))
	for _, c := range classes {
		if c == ans.Choice {
			out[c] = conf
		} else {
			out[c] = rest
		}
	}
	return out
}

func blendDists(emp, jev map[string]float64, classes []string, alpha float64) map[string]float64 {
	logp := make(map[string]float64, len(classes))
	for _, c := range classes {
		pe := math.Max(emp[c], 1e-6)
		pj := math.Max(jev[c], 1e-6)
		logp[c] = alpha*math.Log(pe) + (1-alpha)*math.Log(pj)
	}
	return softmaxMap(logp, classes)
}

func copyDist(m map[string]float64) map[string]float64 {
	out := make(map[string]float64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func rankChoices(final, emp, base map[string]float64, classes []string, topK int, isWhy bool) []ChoiceProb {
	var out []ChoiceProb
	for _, c := range classes {
		p := 100 * final[c]
		ep := 100 * emp[c]
		bp := 100 * base[c]
		row := ChoiceProb{
			Key:          c,
			Prob:         p,
			EmpiricalPct: ep,
			BaselinePct:  bp,
			DeltaPct:     p - bp,
		}
		if isWhy {
			row.Label = WhyLabel(c)
			row.Description = WhyDesc(c)
			row.IsFriction = WhyIsFriction(c)
		} else {
			row.Label = DTypeLabel(c)
			row.Description = DTypeDesc(c)
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Prob != out[j].Prob {
			return out[i].Prob > out[j].Prob
		}
		return out[i].Key < out[j].Key
	})
	if topK > 0 && len(out) > topK {
		out = out[:topK]
	}
	return out
}

func buildCustomChoices(opts []string, probs map[string]float64) []ChoiceProb {
	base := 100.0 / float64(len(opts))
	out := make([]ChoiceProb, 0, len(opts))
	for i, o := range opts {
		k := fmt.Sprintf("option_%d", i+1)
		p := 100 * probs[k]
		out = append(out, ChoiceProb{
			Key:         k,
			Label:       o,
			Prob:        p,
			BaselinePct: base,
			DeltaPct:    p - base,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Prob != out[j].Prob {
			return out[i].Prob > out[j].Prob
		}
		return out[i].Key < out[j].Key
	})
	return out
}

func scoreCustomEmpirical(opts []string, dtypeDist, whyDist map[string]float64) []ChoiceProb {
	raw := make([]float64, len(opts))
	sum := 0.0
	for i, opt := range opts {
		toks := tokenize(opt)
		score := 0.05
		for _, c := range dtypeClasses {
			ov := tokenOverlap(toks, tokenize(DTypeLabel(c)+" "+DTypeDesc(c)+" "+dtypeKeywords[c]))
			score += dtypeDist[c] * (0.1 + 3.0*ov)
		}
		for _, c := range whyClasses {
			ov := tokenOverlap(toks, tokenize(WhyLabel(c)+" "+WhyDesc(c)+" "+whyKeywords[c]))
			score += whyDist[c] * (0.1 + 2.0*ov)
		}
		raw[i] = score
		sum += score
	}
	probs := map[string]float64{}
	for i := range opts {
		k := fmt.Sprintf("option_%d", i+1)
		probs[k] = raw[i] / sum
	}
	out := buildCustomChoices(opts, probs)
	for i := range out {
		out[i].EmpiricalPct = out[i].Prob
	}
	return out
}

var dtypeKeywords = map[string]string{
	"verify_first":    "test run check verify inspect log logs repro reproduce confirm review diff output",
	"correct_reject":  "fix revert undo reject wrong broken bug mistake no stop roll back rollback fail",
	"approve_ship":    "commit push ship merge pr deploy release publish lgtm looks good go ahead",
	"seek_clarity":    "why explain how clarify question understand show read investigate research",
	"choose_approach": "use instead prefer architecture design approach pattern option refactor",
	"narrow_scope":    "only minimal keep small skip defer drop simple narrow focus",
	"pivot":           "next move on switch another task different bug",
	"none":            "continue ok yes sure",
}

var whyKeywords = map[string]string{
	"distrust_or_error":  "broken bug error fail failed wrong mismatch unverified flake flaky timeout",
	"risk_or_safety":     "risk safe safety prod production rollback security reversible staging",
	"needs_research":     "investigate inspect read check data logs compare",
	"different_pov":      "prefer cleaner better design ux architecture",
	"scope_or_focus":     "minimal small focused bloat over-engineering",
	"ready_to_advance":   "ship commit merge ready done advance",
	"did_not_understand": "explain unclear confusing",
	"priority_shift":     "urgent priority later defer",
}

func computeAttributions(ct *condTable, feats []string, base map[string]float64) []FeatureShift {
	var out []FeatureShift
	for _, f := range feats {
		m := 10.0
		minN := 5
		if strings.HasPrefix(f, "pair:") {
			m = 15.0
			minN = 20
		}
		cond, n := ct.condGiven(f, m, base)
		if n < minN {
			continue
		}
		bestC := ""
		bestDelta := -1.0
		for _, c := range ct.classes {
			d := 100 * (cond[c] - base[c])
			if d > bestDelta {
				bestDelta = d
				bestC = c
			}
		}
		if bestC == "" || math.Abs(bestDelta) < 0.5 {
			continue
		}
		out = append(out, FeatureShift{
			Feature:   featureLabel(f),
			SampleN:   n,
			TopChoice: WhyLabel(bestC),
			DeltaPct:  bestDelta,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return math.Abs(out[i].DeltaPct) > math.Abs(out[j].DeltaPct)
	})
	return out
}

func countMatchingTurns(turns []storage.BehaviourTurn, workType, failed, tool string) int {
	n := 0
	for _, t := range turns {
		if workType != "" && t.PrevIntent != workType {
			continue
		}
		if failed == "failed" && t.PrevFailed <= 0 {
			continue
		}
		if failed == "clean" && t.PrevFailed > 0 {
			continue
		}
		if tool != "" && t.Tool != tool {
			continue
		}
		n++
	}
	return n
}

func retrieveEvidence(
	store *storage.Store,
	turns []storage.BehaviourTurn,
	workType, failed, tool, phase, scenario, excludeSess string,
	limit int,
) []EvidenceTurn {
	return retrieveEvidenceCached(store, turns, workType, failed, tool, phase, scenario, excludeSess, limit, nil)
}

func retrieveEvidenceCached(
	store *storage.Store,
	turns []storage.BehaviourTurn,
	workType, failed, tool, phase, scenario, excludeSess string,
	limit int,
	stepCache map[string]cachedSessionSteps,
) []EvidenceTurn {
	type scored struct {
		turn  storage.BehaviourTurn
		score int
	}
	var cands []scored
	for _, t := range turns {
		if t.DType == "" || t.DType == "none" || t.Why == "" || t.Why == "unclear" {
			continue
		}
		if excludeSess != "" && (t.Tool+"\x00"+t.SessionID) == excludeSess {
			continue
		}
		s := 0
		if workType != "" && t.PrevIntent == workType {
			s += 4
		}
		if failed == "failed" && t.PrevFailed > 0 {
			s += 3
		} else if failed == "clean" && t.PrevFailed == 0 {
			s += 2
		}
		if tool != "" && t.Tool == tool {
			s += 2
		}
		if phase != "" && t.Phase == phase {
			s += 1
		}
		cands = append(cands, scored{t, s})
	}
	// Prefer highest context match, then most recent turns.
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].turn.StartedAt > cands[j].turn.StartedAt
	})

	// Pick up to 12 distinct sessions to inspect snippets for lexical relevance.
	seenSess := map[string]bool{}
	var pool []scored
	for _, c := range cands {
		sk := c.turn.Tool + "\x00" + c.turn.SessionID
		if seenSess[sk] {
			continue
		}
		seenSess[sk] = true
		pool = append(pool, c)
		if len(pool) >= 12 {
			break
		}
	}

	scenToks := tokenize(scenario)
	type evScored struct {
		ev  EvidenceTurn
		sim float64
		ctx int
	}
	var loaded []evScored
	for _, c := range pool {
		ev, ok := loadEvidenceTurnCached(store, c.turn, stepCache)
		if !ok {
			continue
		}
		sim := 0.0
		if len(scenToks) > 0 {
			sim = tokenOverlap(scenToks, tokenize(ev.PrevUser+" "+ev.AgentReply))
		}
		loaded = append(loaded, evScored{ev: ev, sim: sim, ctx: c.score})
	}
	sort.SliceStable(loaded, func(i, j int) bool {
		si := float64(loaded[i].ctx) + 8.0*loaded[i].sim
		sj := float64(loaded[j].ctx) + 8.0*loaded[j].sim
		return si > sj
	})
	if len(loaded) > limit {
		loaded = loaded[:limit]
	}
	out := make([]EvidenceTurn, len(loaded))
	for i, x := range loaded {
		out[i] = x.ev
	}
	return out
}

func loadEvidenceTurn(store *storage.Store, t storage.BehaviourTurn) (EvidenceTurn, bool) {
	return loadEvidenceTurnCached(store, t, nil)
}

func loadEvidenceTurnCached(store *storage.Store, t storage.BehaviourTurn, stepCache map[string]cachedSessionSteps) (EvidenceTurn, bool) {
	var rowID int64
	var steps []skills.Step
	sk := t.Tool + "\x00" + t.SessionID
	if stepCache != nil {
		if cached, ok := stepCache[sk]; ok {
			rowID = cached.rowID
			steps = cached.steps
		}
	}
	if steps == nil {
		rID, rows, err := store.SessionActivityForBehaviour(t.Tool, t.SessionID)
		if err != nil || len(rows) == 0 {
			if stepCache != nil {
				stepCache[sk] = cachedSessionSteps{rowID: rID, steps: []skills.Step{}}
			}
			return EvidenceTurn{}, false
		}
		rowID = rID
		turnRows := make([]skills.TurnRow, len(rows))
		for i, r := range rows {
			turnRows[i] = skills.TurnRow{
				ID:         r.ID,
				Tool:       r.Tool,
				SessionID:  r.SessionID,
				Kind:       r.Kind,
				Text:       r.Text,
				Seq:        r.Seq,
				ToolName:   r.ToolName,
				ToolCallID: r.ToolCallID,
				IsError:    r.IsError,
				Input:      r.Input,
				ExitCode:   r.ExitCode,
			}
		}
		dialogues := skills.Group(turnRows)
		if len(dialogues) == 0 {
			if stepCache != nil {
				stepCache[sk] = cachedSessionSteps{rowID: rowID, steps: []skills.Step{}}
			}
			return EvidenceTurn{}, false
		}
		steps = skills.Steps(dialogues[0])
		if stepCache != nil {
			stepCache[sk] = cachedSessionSteps{rowID: rowID, steps: steps}
		}
	}
	if t.Idx <= 0 || t.Idx >= len(steps) {
		return EvidenceTurn{}, false
	}
	prev := steps[t.Idx-1]
	cur := steps[t.Idx]
	agentReply := ""
	if n := len(prev.Assistant); n > 0 {
		agentReply = prev.Assistant[n-1]
	}
	if strings.TrimSpace(cur.User) == "" {
		return EvidenceTurn{}, false
	}
	return EvidenceTurn{
		SessionRowID: rowID,
		Tool:         t.Tool,
		ToolLabel:    ToolLabel(t.Tool),
		SessionID:    t.SessionID,
		Idx:          t.Idx,
		WorkType:     IntentLabel(t.PrevIntent),
		Failed:       t.PrevFailed > 0,
		PrevUser:     clipSnippet(prev.User, 220),
		AgentReply:   clipSnippet(agentReply, 260),
		ActualReply:  clipSnippet(cur.User, 260),
		ActualDType:  DTypeLabel(t.DType),
		ActualWhy:    WhyLabel(t.Why),
	}, true
}

func clipSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func inferWorkTypeKeywords(s string) string {
	l := strings.ToLower(s)
	switch {
	case hasAny(l, "commit", "push", "merge", "pull request", "deploy", "release", "tag"):
		return "ship"
	case hasAny(l, "test", "verify", "check", "confirm", "run ", "go test", "pytest", "npm test"):
		return "verify"
	case hasAny(l, "review", "pr comment", "diff", "audit"):
		return "review"
	case hasAny(l, "bug", "crash", "broken", "panic", "exception", "500", "402", "fix ", "debug", "flaky", "timeout"):
		return "debug"
	case hasAny(l, "plan", "design", "spec", "architecture", "proposal", "approach"):
		return "plan"
	case hasAny(l, "server", "docker", "kubernetes", "ci/cd", "database", "migration", "prod", "deploy"):
		return "ops"
	case hasAny(l, "explain", "why ", "how does", "investigate", "research", "compare", "look up"):
		return "research"
	case hasAny(l, "readme", "docs", "document", "email", "blog", "post"):
		return "write"
	case hasAny(l, "implement", "add ", "build", "refactor", "edit", "feature", "wire up"):
		return "build"
	default:
		return ""
	}
}

func inferFailedKeywords(s string) bool {
	l := strings.ToLower(s)
	return hasAny(l, "failed", "failure", "error", "broken", "timeout", "timed out", "crash", "panic", "exception", "exit code", "non-zero", "failing")
}

func hasAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	var cur []rune
	flush := func() {
		if len(cur) >= 3 {
			w := strings.ToLower(string(cur))
			if !stopWords[w] {
				out[w] = true
			}
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func tokenOverlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

var stopWords = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "this": true, "with": true,
	"from": true, "have": true, "was": true, "are": true, "but": true, "not": true,
	"you": true, "your": true, "they": true, "their": true, "what": true, "when": true,
	"about": true, "into": true, "then": true, "just": true, "should": true, "would": true,
}

func splitChronological(turns []storage.BehaviourTurn) (train, test []storage.BehaviourTurn, trainSess, testSess int) {
	type sessMeta struct {
		key     string
		started string
	}
	seen := map[string]string{}
	for _, t := range turns {
		sk := t.Tool + "\x00" + t.SessionID
		if cur, ok := seen[sk]; !ok || (cur == "" && t.StartedAt != "") {
			seen[sk] = t.StartedAt
		}
	}
	var all []sessMeta
	for k, st := range seen {
		all = append(all, sessMeta{k, st})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].started != all[j].started {
			return all[i].started < all[j].started
		}
		return all[i].key < all[j].key
	})
	if len(all) < 4 {
		return turns, nil, len(all), 0
	}
	cut := int(math.Round(0.75 * float64(len(all))))
	if cut < 1 {
		cut = 1
	}
	if cut >= len(all) {
		cut = len(all) - 1
	}
	isTrain := map[string]bool{}
	for i := 0; i < cut; i++ {
		isTrain[all[i].key] = true
	}
	for _, t := range turns {
		sk := t.Tool + "\x00" + t.SessionID
		if isTrain[sk] {
			train = append(train, t)
		} else {
			test = append(test, t)
		}
	}
	return train, test, cut, len(all) - cut
}

// EvaluateHoldout measures how accurately the learned empirical associations
// predict steering moves and drivers on the chronological last 25% of sessions.
func EvaluateHoldout(turns []storage.BehaviourTurn) HoldoutMetrics {
	train, test, trainSess, testSess := splitChronological(turns)
	if len(train) == 0 || len(test) == 0 {
		return HoldoutMetrics{TrainSessions: trainSess, TestSessions: testSess}
	}
	model := NewAssociationModel(train)
	majD := majorityClass(model.dtype)
	majW := majorityClass(model.why)

	m := HoldoutMetrics{
		TrainSessions: trainSess,
		TestSessions:  testSess,
	}
	var dN, dTop1, dTop3, dMaj int
	var wN, wTop1, wTop3, wMaj int
	var dBrier, wBrier float64

	prevWhyBySess := map[string]string{}
	for _, t := range test {
		sk := t.Tool + "\x00" + t.SessionID
		pw := prevWhyBySess[sk]
		feats := turnFeatures(t.PrevIntent, failedState(t.PrevFailed > 0), t.Phase, t.Tool, pw)
		if t.DType != "" {
			dist, _ := model.dtype.predict(feats)
			dN++
			if hitTopK(dist, dtypeClasses, t.DType, 1) {
				dTop1++
			}
			if hitTopK(dist, dtypeClasses, t.DType, 3) {
				dTop3++
			}
			if t.DType == majD {
				dMaj++
			}
			dBrier += brierScore(dist, dtypeClasses, t.DType)
		}
		if t.DType != "" && t.DType != "none" && t.Why != "" && t.Why != "unclear" {
			dist, _ := model.why.predict(feats)
			wN++
			if hitTopK(dist, whyClasses, t.Why, 1) {
				wTop1++
			}
			if hitTopK(dist, whyClasses, t.Why, 3) {
				wTop3++
			}
			if t.Why == majW {
				wMaj++
			}
			wBrier += brierScore(dist, whyClasses, t.Why)
			prevWhyBySess[sk] = t.Why
		}
	}
	m.TestTurns = dN
	if dN > 0 {
		m.DTypeTop1 = 100 * float64(dTop1) / float64(dN)
		m.DTypeTop3 = 100 * float64(dTop3) / float64(dN)
		m.DTypeMajority = 100 * float64(dMaj) / float64(dN)
		m.DTypeBrier = dBrier / float64(dN)
	}
	if wN > 0 {
		m.WhyTop1 = 100 * float64(wTop1) / float64(wN)
		m.WhyTop3 = 100 * float64(wTop3) / float64(wN)
		m.WhyMajority = 100 * float64(wMaj) / float64(wN)
		m.WhyBrier = wBrier / float64(wN)
	}
	return m
}

func majorityClass(ct *condTable) string {
	best := ""
	bestN := -1.0
	for _, c := range ct.classes {
		if ct.counts[c] > bestN {
			bestN = ct.counts[c]
			best = c
		}
	}
	return best
}

func hitTopK(dist map[string]float64, classes []string, truth string, k int) bool {
	type kv struct {
		c string
		p float64
	}
	var all []kv
	for _, c := range classes {
		all = append(all, kv{c, dist[c]})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].p != all[j].p {
			return all[i].p > all[j].p
		}
		return all[i].c < all[j].c
	})
	if len(all) > k {
		all = all[:k]
	}
	for _, x := range all {
		if x.c == truth {
			return true
		}
	}
	return false
}

func brierScore(dist map[string]float64, classes []string, truth string) float64 {
	s := 0.0
	for _, c := range classes {
		y := 0.0
		if c == truth {
			y = 1.0
		}
		d := dist[c] - y
		s += d * d
	}
	return s
}

// SampleReplay loads one real turn from the chronological holdout (last 25% of
// sessions) and predicts it using only the train-split model (no leakage).
func SampleReplay(ctx context.Context, store *storage.Store, client inference.ChoiceClient, mode string, index int) (ReplayCase, error) {
	return SampleReplayFor(ctx, store, client, "", mode, index)
}

// SampleReplayFor is SampleReplay over one person's turns only, so it shows
// how well their own history predicts them. An empty person uses everyone.
func SampleReplayFor(ctx context.Context, store *storage.Store, client inference.ChoiceClient, person, mode string, index int) (ReplayCase, error) {
	all, err := store.ListBehaviourTurns()
	if err != nil {
		return ReplayCase{}, err
	}
	turns := TurnsFor(all, person)
	train, test, _, _ := splitChronological(turns)
	if len(train) == 0 || len(test) == 0 {
		return ReplayCase{}, fmt.Errorf("not enough sessions yet for a holdout replay")
	}

	// Build a pool of substantive holdout turns with their preceding why.
	type poolItem struct {
		turn    storage.BehaviourTurn
		prevWhy string
	}
	prevWhyBySess := map[string]string{}
	var pool []poolItem
	for _, t := range test {
		sk := t.Tool + "\x00" + t.SessionID
		pw := prevWhyBySess[sk]
		if t.DType != "" && t.DType != "none" && t.Why != "" && t.Why != "unclear" {
			pool = append(pool, poolItem{turn: t, prevWhy: pw})
			prevWhyBySess[sk] = t.Why
		}
	}
	if len(pool) == 0 {
		return ReplayCase{}, fmt.Errorf("no substantive holdout turns available to replay")
	}
	if index < 0 {
		index = 0
	}
	model := NewAssociationModel(train)

	// Walk up to 10 items from index to find one whose messages are still loadable.
	for attempt := 0; attempt < min(10, len(pool)); attempt++ {
		idx := (index + attempt) % len(pool)
		item := pool[idx]
		ev, ok := loadEvidenceTurn(store, item.turn)
		if !ok || strings.TrimSpace(ev.AgentReply) == "" {
			continue
		}
		scen := fmt.Sprintf("Earlier I asked: %s\nAgent replied: %s", ev.PrevUser, ev.AgentReply)
		req := ScenarioRequest{
			Scenario: scen,
			WorkType: item.turn.PrevIntent,
			Failed:   failedState(item.turn.PrevFailed > 0),
			Phase:    item.turn.Phase,
			Tool:     item.turn.Tool,
			PrevWhy:  item.prevWhy,
			Mode:     mode,
			TopK:     4,
		}
		sk := item.turn.Tool + "\x00" + item.turn.SessionID
		pred, err := predictWithModel(ctx, store, client, model, train, req, sk)
		if err != nil {
			return ReplayCase{}, err
		}
		return ReplayCase{
			Index:        idx,
			TotalPool:    len(pool),
			SessionRowID: ev.SessionRowID,
			Tool:         item.turn.Tool,
			ToolLabel:    ToolLabel(item.turn.Tool),
			SessionID:    item.turn.SessionID,
			Idx:          item.turn.Idx,
			WorkType:     IntentLabel(item.turn.PrevIntent),
			Failed:       item.turn.PrevFailed > 0,
			Phase:        item.turn.Phase,
			PrevWhy:      WhyLabel(item.prevWhy),
			PrevUser:     ev.PrevUser,
			AgentReply:   ev.AgentReply,
			ActualReply:  ev.ActualReply,
			ActualDType:  ev.ActualDType,
			ActualWhy:    ev.ActualWhy,
			Prediction:   pred,
			HitDTypeTop1: hitChoices(pred.SteeringChoices, item.turn.DType, 1),
			HitDTypeTop3: hitChoices(pred.SteeringChoices, item.turn.DType, 3),
			HitWhyTop1:   hitChoices(pred.WhyChoices, item.turn.Why, 1),
			HitWhyTop3:   hitChoices(pred.WhyChoices, item.turn.Why, 3),
		}, nil
	}
	return ReplayCase{}, fmt.Errorf("could not load a holdout turn with transcript messages")
}

func hitChoices(choices []ChoiceProb, key string, k int) bool {
	if len(choices) < k {
		k = len(choices)
	}
	for i := 0; i < k; i++ {
		if choices[i].Key == key {
			return true
		}
	}
	return false
}

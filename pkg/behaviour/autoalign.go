package behaviour

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const (
	autoAlignTopK        = 3
	autoAlignWorkerCount = 2
	autoAlignQueueSize   = 256
	autoAlignLiveTimeout = 15 * time.Second
	autoAlignCycleLimit  = 50
	autoAlignSourceTurn  = "behaviour_turn"
	autoAlignSourceCache = "behaviour_cache"
	autoAlignSourceLLM   = "llm"
	autoAlignSourceHeur  = "heuristic"
)

// EvaluateResult summarizes an AutoAlign session or current-cycle evaluation pass.
type EvaluateResult struct {
	CycleID           int64
	SessionsProcessed int
	TurnsEvaluated    int
	TurnsPending      int
}

type autoAlignJob struct {
	tool      string
	sessionID string
}

// AutoAlignWorker runs shadow-mode AutoAlign evaluations asynchronously in the
// background so realtime session ingestion is never blocked or slowed down.
type AutoAlignWorker struct {
	store  *storage.Store
	logger *slog.Logger
	queue  chan autoAlignJob
	mu     sync.Mutex
	queued map[string]struct{}
}

// NewAutoAlignWorker builds an asynchronous AutoAlign worker pool backed by store.
func NewAutoAlignWorker(store *storage.Store, logger *slog.Logger) *AutoAlignWorker {
	if logger == nil {
		logger = slog.Default()
	}
	return &AutoAlignWorker{
		store:  store,
		logger: logger,
		queue:  make(chan autoAlignJob, autoAlignQueueSize),
		queued: map[string]struct{}{},
	}
}

// Enqueue schedules a session for shadow-mode AutoAlign evaluation without blocking.
// Duplicate enqueues for the same session while already pending are coalesced.
func (w *AutoAlignWorker) Enqueue(tool, sessionID string) {
	if w == nil || w.store == nil || tool == "" || sessionID == "" {
		return
	}
	key := tool + "\x00" + sessionID
	w.mu.Lock()
	if _, exists := w.queued[key]; exists {
		w.mu.Unlock()
		return
	}
	w.queued[key] = struct{}{}
	w.mu.Unlock()

	select {
	case w.queue <- autoAlignJob{tool: tool, sessionID: sessionID}:
	default:
		w.mu.Lock()
		delete(w.queued, key)
		w.mu.Unlock()
	}
}

// Run processes queued AutoAlign jobs until ctx is canceled.
func (w *AutoAlignWorker) Run(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	var wg sync.WaitGroup
	for i := 0; i < autoAlignWorkerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job := <-w.queue:
					w.runJob(ctx, job)
				}
			}
		}()
	}
	<-ctx.Done()
	wg.Wait()
}

func (w *AutoAlignWorker) runJob(ctx context.Context, job autoAlignJob) {
	key := job.tool + "\x00" + job.sessionID
	w.mu.Lock()
	delete(w.queued, key)
	w.mu.Unlock()

	defer func() {
		if r := recover(); r != nil {
			w.logger.Error("autoalign: panic recovered", "tool", job.tool, "session_id", job.sessionID, "panic", r)
		}
	}()

	res, err := AutoAlignSession(ctx, w.store, job.tool, job.sessionID)
	if err != nil {
		w.logger.Debug("autoalign: session evaluation skipped", "tool", job.tool, "session_id", job.sessionID, "error", err)
		return
	}
	if res.TurnsEvaluated > 0 || res.TurnsPending > 0 {
		w.logger.Debug("autoalign: session updated",
			"cycle_id", res.CycleID,
			"tool", job.tool,
			"session_id", job.sessionID,
			"evaluated", res.TurnsEvaluated,
			"pending", res.TurnsPending,
		)
	}
}

// AutoAlignSession runs shadow-mode prediction and evaluation for one ingested
// session strictly within the current active behaviour-analysis cycle [T, T+c).
//
// If no behaviour analysis run has finished yet, or if the session's turns all
// occurred before T (the active cycle's started_at), this is a clean no-op.
func AutoAlignSession(ctx context.Context, store *storage.Store, tool, sessionID string) (EvaluateResult, error) {
	if store == nil || tool == "" || sessionID == "" {
		return EvaluateResult{}, nil
	}

	cycle, err := store.ActiveAutoAlignCycle()
	if err != nil {
		return EvaluateResult{}, err
	}
	if cycle == nil || cycle.ID <= 0 || cycle.StartedAt == "" {
		// No behaviour run has completed yet; never process pre-model chats.
		return EvaluateResult{}, nil
	}
	cycleStart, ok := parseAutoAlignTime(cycle.StartedAt)
	if !ok {
		return EvaluateResult{}, nil
	}

	allTurns, err := store.ListBehaviourTurns()
	if err != nil {
		return EvaluateResult{}, err
	}
	if len(allTurns) == 0 {
		// Behaviour model not yet populated; never fail or block ingestion.
		return EvaluateResult{}, nil
	}

	sess, _ := store.GetSession(tool, sessionID)
	sessionFallback := sessionActivityTime(sess)

	rowID, rows, err := store.SessionActivityForBehaviour(tool, sessionID)
	if err != nil || len(rows) == 0 {
		return EvaluateResult{}, err
	}
	if rowID == 0 && sess != nil {
		rowID = sess.ID
	}

	steps, userMsgIDs, agentMsgIDs, userTimes, agentTimes := buildStepsWithMeta(rows)
	if len(steps) == 0 {
		return EvaluateResult{}, nil
	}

	// Fast exit: if neither any message timestamp nor the session's activity timestamp
	// is at or after T, ignore this pre-T session completely.
	if !sessionHasPostCycleActivity(sessionFallback, userTimes, agentTimes, cycleStart) {
		return EvaluateResult{}, nil
	}

	sessKey := tool + "\x00" + sessionID
	trainTurns, behByIdx := splitSessionTurns(allTurns, sessKey)
	if len(trainTurns) == 0 {
		trainTurns = allTurns
	}
	person := sessionPerson(store, tool, sessionID)
	trainTurns, _ = ModelTurns(trainTurns, person.Key)
	model := NewAssociationModel(trainTurns)

	existingRows, err := store.ListAutoAlignTurnsBySession(cycle.ID, tool, sessionID)
	if err != nil {
		return EvaluateResult{}, err
	}
	existingByIdx := map[int]storage.AutoAlignTurn{}
	for _, r := range existingRows {
		existingByIdx[r.TurnIdx] = r
	}

	stepCache := map[string]cachedSessionSteps{}
	res := EvaluateResult{CycleID: cycle.ID}

	prevWhy := ""
	for i := 1; i < len(steps); i++ {
		cur := steps[i]
		prev := steps[i-1]
		if strings.TrimSpace(cur.User) == "" {
			continue
		}

		existing, hasExisting := existingByIdx[i]
		if hasExisting && existing.Status == storage.AutoAlignStatusEvaluated && existing.ActualSource != autoAlignSourceHeur {
			if existing.ActualWhy != "" && existing.ActualWhy != "unclear" {
				prevWhy = existing.ActualWhy
			}
			continue
		}

		behTurn, hasBeh := behByIdx[i]

		// Strictly gate to turns belonging to the current active cycle [T, T+c):
		//  1) An already-logged pending shadow turn in this cycle now answered by the human, OR
		//  2) An already-logged heuristic turn in this cycle that can be upgraded, OR
		//  3) A new turn whose timestamps arrived at or after T (never backfill pre-T turns).
		var shouldEval bool
		switch {
		case hasExisting && existing.Status == storage.AutoAlignStatusPending:
			shouldEval = true
		case hasExisting && existing.ActualSource == autoAlignSourceHeur && hasBeh:
			shouldEval = true
		case !hasExisting:
			shouldEval = turnArrivedInCycle(agentTimes[i-1], userTimes[i], sessionFallback, cycleStart, i == len(steps)-1)
		}

		if !shouldEval {
			if hasExisting && existing.ActualWhy != "" && existing.ActualWhy != "unclear" {
				prevWhy = existing.ActualWhy
			} else if hasBeh && behTurn.Why != "" && behTurn.Why != "unclear" {
				prevWhy = behTurn.Why
			}
			continue
		}

		var steeringChoices, whyChoices []ChoiceProb
		var rec storage.AutoAlignTurn

		if hasExisting && strings.TrimSpace(existing.SteeringJSON) != "" && existing.SteeringJSON != "[]" {
			// Preserve the exact shadow prediction logged before the human replied.
			rec = existing
			steeringChoices = DecodeChoicesJSON(existing.SteeringJSON)
			whyChoices = DecodeChoicesJSON(existing.WhyJSON)
		} else {
			pred, workType, agentReply := predictForStep(ctx, store, model, trainTurns, tool, prev, i, prevWhy, sessKey, stepCache)
			steeringChoices = pred.SteeringChoices
			whyChoices = pred.WhyChoices
			rec = buildAutoAlignRecord(cycle, rowID, tool, sessionID, i, agentMsgIDs[i-1], userMsgIDs[i], workType, prev, agentReply, prevWhy, pred)
		}

		actualDType, actualWhy, actualSource := resolveActualOutcome(ctx, store, behTurn, hasBeh, prev, cur, true)
		rec.CycleID = cycle.ID
		rec.CycleStartedAt = cycle.StartedAt
		rec.SessionRowID = rowID
		rec.HumanMessageID = userMsgIDs[i]
		rec.ActualReplyExcerpt = clipSnippet(cur.User, 320)
		rec.ActualDType = actualDType
		rec.ActualWhy = actualWhy
		rec.ActualSource = actualSource
		rec.HitDTypeTop1 = actualDType != "" && hitChoices(steeringChoices, actualDType, 1)
		rec.HitDTypeTop3 = actualDType != "" && hitChoices(steeringChoices, actualDType, 3)
		rec.HitWhyTop1 = actualWhy != "" && actualWhy != "unclear" && hitChoices(whyChoices, actualWhy, 1)
		rec.HitWhyTop3 = actualWhy != "" && actualWhy != "unclear" && hitChoices(whyChoices, actualWhy, 3)
		rec.Status = storage.AutoAlignStatusEvaluated
		rec.Person = person.Key
		now := time.Now().UTC().Format(time.RFC3339)
		rec.EvaluatedAt = now
		rec.UpdatedAt = now

		if err := store.UpsertAutoAlignEvaluated(rec); err != nil {
			return res, err
		}
		res.TurnsEvaluated++
		if actualWhy != "" && actualWhy != "unclear" {
			prevWhy = actualWhy
		}
	}

	// If the latest step has an assistant reply arriving at or after T awaiting a
	// human response, log a pending shadow prediction in the active cycle.
	lastIdx := len(steps) - 1
	if lastIdx >= 0 && len(steps[lastIdx].Assistant) > 0 && pendingArrivedInCycle(agentTimes[lastIdx], sessionFallback, cycleStart) {
		nextTurnIdx := lastIdx + 1
		existing, hasExisting := existingByIdx[nextTurnIdx]
		alreadyEvaluated := hasExisting && existing.Status == storage.AutoAlignStatusEvaluated
		samePendingMsg := hasExisting && existing.Status == storage.AutoAlignStatusPending &&
			existing.AgentMessageID == agentMsgIDs[lastIdx] && agentMsgIDs[lastIdx] > 0 &&
			existing.SteeringJSON != "" && existing.SteeringJSON != "[]"

		if !alreadyEvaluated && !samePendingMsg {
			prev := steps[lastIdx]
			pred, workType, agentReply := predictForStep(ctx, store, model, trainTurns, tool, prev, nextTurnIdx, prevWhy, sessKey, stepCache)
			rec := buildAutoAlignRecord(cycle, rowID, tool, sessionID, nextTurnIdx, agentMsgIDs[lastIdx], 0, workType, prev, agentReply, prevWhy, pred)
			rec.Status = storage.AutoAlignStatusPending
			rec.Person = person.Key
			if err := store.UpsertAutoAlignPending(rec); err != nil {
				return res, err
			}
			res.TurnsPending++
		}
	}

	if res.TurnsEvaluated > 0 || res.TurnsPending > 0 {
		res.SessionsProcessed = 1
	}
	return res, nil
}

// EvaluateCurrentCycleSessions evaluates any sessions active since the current
// active cycle's started_at T. Pre-T historical sessions are never touched.
func EvaluateCurrentCycleSessions(ctx context.Context, store *storage.Store, limit int) (EvaluateResult, error) {
	if store == nil {
		return EvaluateResult{}, nil
	}
	cycle, err := store.ActiveAutoAlignCycle()
	if err != nil || cycle == nil || cycle.ID <= 0 || cycle.StartedAt == "" {
		return EvaluateResult{}, err
	}
	if limit <= 0 {
		limit = autoAlignCycleLimit
	}
	keys, err := store.ListSessionsActiveSince(cycle.StartedAt, limit)
	if err != nil {
		return EvaluateResult{}, err
	}
	total := EvaluateResult{CycleID: cycle.ID}
	for _, sk := range keys {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		res, err := AutoAlignSession(ctx, store, sk.Tool, sk.SessionID)
		if err != nil {
			return total, err
		}
		total.SessionsProcessed += res.SessionsProcessed
		total.TurnsEvaluated += res.TurnsEvaluated
		total.TurnsPending += res.TurnsPending
	}
	return total, nil
}

var autoAlignSyncMu sync.Mutex

// FinalizeAutoAlignCycle reconciles any remaining pending or heuristic AutoAlign
// turns from a closing cycle [T, T+c) using the freshly built authoritative
// behaviour_turns labels at T+c.
//
// It runs asynchronously with its own lock so it never slows down or breaks
// behaviour DB rebuilds, and it never touches the newly opened active cycle.
func FinalizeAutoAlignCycle(ctx context.Context, store *storage.Store, closingCycleID int64, logger *slog.Logger) {
	if store == nil || closingCycleID <= 0 {
		return
	}
	if !autoAlignSyncMu.TryLock() {
		return
	}
	defer autoAlignSyncMu.Unlock()
	if logger == nil {
		logger = slog.Default()
	}

	allTurns, err := store.ListBehaviourTurns()
	if err != nil || len(allTurns) == 0 {
		return
	}
	byKey := map[string]storage.BehaviourTurn{}
	for _, bt := range allTurns {
		byKey[fmt.Sprintf("%s\x00%s\x00%d", bt.Tool, bt.SessionID, bt.Idx)] = bt
	}

	pending, err := store.ListAutoAlignPendingOrHeuristic(closingCycleID)
	if err != nil || len(pending) == 0 {
		return
	}

	upgraded := 0
	for _, rec := range pending {
		if ctx.Err() != nil {
			return
		}
		bt, ok := byKey[fmt.Sprintf("%s\x00%s\x00%d", rec.Tool, rec.SessionID, rec.TurnIdx)]
		if !ok || bt.DType == "" {
			continue
		}
		steeringChoices := DecodeChoicesJSON(rec.SteeringJSON)
		whyChoices := DecodeChoicesJSON(rec.WhyJSON)

		if rec.ActualReplyExcerpt == "" {
			if _, rows, err := store.SessionActivityForBehaviour(rec.Tool, rec.SessionID); err == nil && len(rows) > 0 {
				steps, userMsgIDs, _, _, _ := buildStepsWithMeta(rows)
				if rec.TurnIdx > 0 && rec.TurnIdx < len(steps) {
					rec.ActualReplyExcerpt = clipSnippet(steps[rec.TurnIdx].User, 320)
					if rec.HumanMessageID == 0 {
						rec.HumanMessageID = userMsgIDs[rec.TurnIdx]
					}
				}
			}
		}

		rec.ActualDType = bt.DType
		rec.ActualWhy = bt.Why
		rec.ActualSource = autoAlignSourceTurn
		if rec.Person == "" {
			rec.Person = bt.Person
		}
		rec.HitDTypeTop1 = hitChoices(steeringChoices, bt.DType, 1)
		rec.HitDTypeTop3 = hitChoices(steeringChoices, bt.DType, 3)
		rec.HitWhyTop1 = bt.Why != "" && bt.Why != "unclear" && hitChoices(whyChoices, bt.Why, 1)
		rec.HitWhyTop3 = bt.Why != "" && bt.Why != "unclear" && hitChoices(whyChoices, bt.Why, 3)
		rec.Status = storage.AutoAlignStatusEvaluated
		now := time.Now().UTC().Format(time.RFC3339)
		rec.EvaluatedAt = now
		rec.UpdatedAt = now
		if err := store.UpsertAutoAlignEvaluated(rec); err == nil {
			upgraded++
		}
	}
	if upgraded > 0 {
		logger.Info("autoalign: finalized closing cycle",
			"cycle_id", closingCycleID,
			"upgraded", upgraded,
		)
	}
}

func sessionActivityTime(sess *storage.Session) time.Time {
	if sess == nil {
		return time.Time{}
	}
	// Intentionally exclude LastSyncedAt so re-syncing an old pre-T session
	// never makes it appear active after T.
	for _, raw := range []string{sess.LastUpdatedAt, sess.IngestedAt, sess.CreatedAt} {
		if t, ok := parseAutoAlignTime(raw); ok {
			return t
		}
	}
	return time.Time{}
}

func sessionHasPostCycleActivity(sessionFallback time.Time, userTimes, agentTimes []time.Time, cycleStart time.Time) bool {
	hasAnyMsgTime := false
	for _, t := range userTimes {
		if !t.IsZero() {
			hasAnyMsgTime = true
			if !t.Before(cycleStart) {
				return true
			}
		}
	}
	for _, t := range agentTimes {
		if !t.IsZero() {
			hasAnyMsgTime = true
			if !t.Before(cycleStart) {
				return true
			}
		}
	}
	if hasAnyMsgTime {
		// All recorded message timestamps are strictly before T.
		return false
	}
	return !sessionFallback.IsZero() && !sessionFallback.Before(cycleStart)
}

func turnArrivedInCycle(agentTime, userTime, sessionFallback, cycleStart time.Time, isLastStep bool) bool {
	switch {
	case !userTime.IsZero() && !agentTime.IsZero():
		// Both agent prompt and human reply have timestamps: both must be >= T.
		return !userTime.Before(cycleStart) && !agentTime.Before(cycleStart)
	case !userTime.IsZero():
		return !userTime.Before(cycleStart) && isLastStep
	case !agentTime.IsZero():
		return !agentTime.Before(cycleStart) && isLastStep
	default:
		return !sessionFallback.IsZero() && !sessionFallback.Before(cycleStart) && isLastStep
	}
}

func pendingArrivedInCycle(agentTime, sessionFallback, cycleStart time.Time) bool {
	if !agentTime.IsZero() {
		return !agentTime.Before(cycleStart)
	}
	return !sessionFallback.IsZero() && !sessionFallback.Before(cycleStart)
}

func parseAutoAlignTime(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	if t, err := time.Parse("2006-01-02 15:04:05", raw); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func splitSessionTurns(all []storage.BehaviourTurn, targetSessKey string) (train []storage.BehaviourTurn, byIdx map[int]storage.BehaviourTurn) {
	train = make([]storage.BehaviourTurn, 0, len(all))
	byIdx = map[int]storage.BehaviourTurn{}
	for _, t := range all {
		if t.Tool+"\x00"+t.SessionID == targetSessKey {
			byIdx[t.Idx] = t
			continue
		}
		train = append(train, t)
	}
	return train, byIdx
}

func predictForStep(
	ctx context.Context,
	store *storage.Store,
	model *AssociationModel,
	trainTurns []storage.BehaviourTurn,
	tool string,
	prev skills.Step,
	turnIdx int,
	prevWhy string,
	excludeSess string,
	stepCache map[string]cachedSessionSteps,
) (Prediction, string, string) {
	workType := ""
	if strings.TrimSpace(prev.User) != "" {
		workType = lookupCached(store, intentQ, "[Person]\n"+tailRunes(prev.User, 3000), intentInstr)
	}
	return predictForStepWithIntent(ctx, store, model, trainTurns, tool, prev, turnIdx, workType, prevWhy, excludeSess, stepCache)
}

func predictForStepWithIntent(
	ctx context.Context,
	store *storage.Store,
	model *AssociationModel,
	trainTurns []storage.BehaviourTurn,
	tool string,
	prev skills.Step,
	turnIdx int,
	workType string,
	prevWhy string,
	excludeSess string,
	stepCache map[string]cachedSessionSteps,
) (Prediction, string, string) {
	agentReply := ""
	if n := len(prev.Assistant); n > 0 {
		agentReply = prev.Assistant[n-1]
	}
	scen := fmt.Sprintf("Earlier I asked: %s\nAgent replied: %s", clipSnippet(prev.User, 300), clipSnippet(agentReply, 400))
	if workType == "" {
		workType = inferWorkTypeKeywords(prev.User + " " + agentReply)
	}
	req := ScenarioRequest{
		Scenario: scen,
		WorkType: workType,
		Failed:   failedState(prev.Failed > 0),
		Phase:    phaseOf(turnIdx),
		Tool:     tool,
		PrevWhy:  prevWhy,
		Mode:     ModeEmpirical,
		TopK:     autoAlignTopK,
	}
	pred, _ := predictWithModelCached(ctx, store, nil, model, trainTurns, req, excludeSess, stepCache)
	if workType == "" && pred.InferredWorkType != "" {
		workType = strings.ToLower(pred.InferredWorkType)
	}
	return pred, workType, agentReply
}

func buildAutoAlignRecord(
	cycle *storage.AutoAlignCycle,
	sessionRowID int64,
	tool, sessionID string,
	turnIdx int,
	agentMsgID, humanMsgID int64,
	workType string,
	prev skills.Step,
	agentReply string,
	prevWhy string,
	pred Prediction,
) storage.AutoAlignTurn {
	now := time.Now().UTC().Format(time.RFC3339)
	modelName := "associations"
	if pred.UsedJev {
		modelName = "associations+jev"
	}
	var cycleID int64
	var cycleStartedAt string
	if cycle != nil {
		cycleID = cycle.ID
		cycleStartedAt = cycle.StartedAt
	}
	return storage.AutoAlignTurn{
		CycleID:          cycleID,
		CycleStartedAt:   cycleStartedAt,
		SessionRowID:     sessionRowID,
		Tool:             tool,
		SessionID:        sessionID,
		TurnIdx:          turnIdx,
		AgentMessageID:   agentMsgID,
		HumanMessageID:   humanMsgID,
		Mode:             pred.Mode,
		Model:            modelName,
		WorkType:         workType,
		PrevFailed:       prev.Failed,
		Phase:            phaseOf(turnIdx),
		PrevWhy:          prevWhy,
		PrevUserExcerpt:  clipSnippet(prev.User, 260),
		AgentExcerpt:     clipSnippet(agentReply, 320),
		SteeringJSON:     mustMarshalJSON(pred.SteeringChoices, "[]"),
		WhyJSON:          mustMarshalJSON(pred.WhyChoices, "[]"),
		AttributionsJSON: mustMarshalJSON(pred.Attributions, "[]"),
		EvidenceJSON:     mustMarshalJSON(pred.Evidence, "[]"),
		MatchedTurns:     pred.MatchedTurns,
		TotalTurns:       pred.TotalTurns,
		PredictedAt:      now,
		UpdatedAt:        now,
	}
}

func resolveActualOutcome(
	ctx context.Context,
	store *storage.Store,
	behTurn storage.BehaviourTurn,
	hasBeh bool,
	prev, cur skills.Step,
	allowLLM bool,
) (dtype, why, source string) {
	if hasBeh && behTurn.DType != "" {
		return behTurn.DType, behTurn.Why, autoAlignSourceTurn
	}
	st := fullTurnState(prev, cur)
	if dt := lookupCached(store, dtypeQ, st, dtypeInstr); dt != "" {
		w := ""
		if dt != "none" {
			w = lookupCached(store, whyQ, st, whyInstr)
		}
		return dt, w, autoAlignSourceCache
	}
	if allowLLM {
		if client, _, _, err := currentClient(); err == nil && client != nil {
			redacted := inference.RedactSecrets(st)
			dJob := makeJob(dtypeQ, redacted, dtypeInstr, dtypeCriteria)
			callCtx, cancel := context.WithTimeout(ctx, autoAlignLiveTimeout)
			ansD, errD := client.Choice(callCtx, dJob.state, dJob.instr, dJob.criteria)
			cancel()
			if errD == nil && ansD.Choice != "" {
				_ = store.PutBehaviourLabel(dJob.q, dJob.key, ansD.Choice, ansD.Confidence)
				wChoice := ""
				if ansD.Choice != "none" {
					wJob := makeJob(whyQ, redacted, whyInstr, whyCriteria)
					wCtx, wCancel := context.WithTimeout(ctx, autoAlignLiveTimeout)
					ansW, errW := client.Choice(wCtx, wJob.state, wJob.instr, wJob.criteria)
					wCancel()
					if errW == nil && ansW.Choice != "" {
						_ = store.PutBehaviourLabel(wJob.q, wJob.key, ansW.Choice, ansW.Confidence)
						wChoice = ansW.Choice
					}
				}
				return ansD.Choice, wChoice, autoAlignSourceLLM
			}
		}
	}
	dt, w := classifyActualHeuristic(prev, cur)
	return dt, w, autoAlignSourceHeur
}

// classifyActualHeuristic provides a fast, deterministic fallback classification
// when a live human reply arrives before behaviour analysis has labelled it.
// Records labelled this way are tagged "heuristic" and upgraded automatically
// when the cycle closes at the next behaviour analysis run.
func classifyActualHeuristic(prev, cur skills.Step) (dtype, why string) {
	msg := strings.TrimSpace(cur.User)
	lower := strings.ToLower(msg)
	outcome := skills.Classify(msg)

	if outcome == skills.OutcomeCorrected || hasAny(lower, "revert", "undo", "wrong", "broken", "still fail", "doesn't work", "don't do", "not what i", "fix the") {
		if hasAny(lower, "only ", "just ", "minimal", "too much", "scope", "skip ", "don't touch") {
			return "narrow_scope", "scope_or_focus"
		}
		return "correct_reject", "distrust_or_error"
	}
	if hasAny(lower, "commit", "push", "open pr", "create pr", "merge", "deploy", "ship it", "release") {
		return "approve_ship", "ready_to_advance"
	}
	if hasAny(lower, "test", "verify", "run ", "check ", "inspect", "logs", "confirm", "double check", "make sure") {
		if prev.Failed > 0 {
			return "verify_first", "distrust_or_error"
		}
		return "verify_first", "risk_or_safety"
	}
	if strings.Contains(msg, "?") || hasAny(lower, "why ", "how does", "explain", "what is", "clarify", "can you check") {
		if hasAny(lower, "explain", "understand", "confused", "mean") {
			return "seek_clarity", "did_not_understand"
		}
		return "seek_clarity", "needs_research"
	}
	if hasAny(lower, "instead", "prefer", "use ", "let's go with", "architecture", "option ", "rather than") {
		return "choose_approach", "different_pov"
	}
	if hasAny(lower, "only ", "minimal", "keep it simple", "narrow", "defer", "leave out") {
		return "narrow_scope", "scope_or_focus"
	}
	if outcome == skills.OutcomeSuccess || len([]rune(msg)) <= 24 && hasAny(lower, "yes", "ok", "okay", "sure", "continue", "go ahead", "looks good", "lgtm", "thanks", "do it") {
		return "none", ""
	}
	return "pivot", "ready_to_advance"
}

func buildStepsWithMeta(rows []storage.SpokenRow) ([]skills.Step, []int64, []int64, []time.Time, []time.Time) {
	turnRows := make([]skills.TurnRow, len(rows))
	for i, r := range rows {
		turnRows[i] = skills.TurnRow{
			ID:         r.ID,
			Tool:       r.Tool,
			SessionID:  r.SessionID,
			Kind:       r.Kind,
			Text:       r.Text,
			Seq:        r.Seq,
			CreatedAt:  r.CreatedAt,
			ToolName:   r.ToolName,
			ToolCallID: r.ToolCallID,
			IsError:    r.IsError,
			Input:      r.Input,
			ExitCode:   r.ExitCode,
		}
	}
	dialogues := skills.Group(turnRows)
	if len(dialogues) == 0 {
		return nil, nil, nil, nil, nil
	}
	steps := skills.Steps(dialogues[0])
	userIDs := make([]int64, len(steps))
	agentIDs := make([]int64, len(steps))
	userTimes := make([]time.Time, len(steps))
	agentTimes := make([]time.Time, len(steps))

	// Walk dialogues[0].Turns using the exact same grouping rule as skills.Steps so
	// step indices stay aligned even when Group strips wrappers or deduplicates turns.
	stepIdx := -1
	for _, turn := range dialogues[0].Turns {
		if turn.Role == "user" || stepIdx < 0 {
			stepIdx++
			if turn.Role == "user" {
				if stepIdx < len(userIDs) {
					userIDs[stepIdx] = turn.RowID
					if t, ok := parseAutoAlignTime(turn.CreatedAt); ok {
						userTimes[stepIdx] = t
					}
				}
				continue
			}
		}
		if strings.TrimSpace(turn.Text) != "" && stepIdx < len(agentIDs) {
			agentIDs[stepIdx] = turn.RowID
			if t, ok := parseAutoAlignTime(turn.CreatedAt); ok {
				agentTimes[stepIdx] = t
			}
		}
	}
	return steps, userIDs, agentIDs, userTimes, agentTimes
}

// DecodeChoicesJSON unmarshals a stored JSON slice of ChoiceProb safely.
func DecodeChoicesJSON(raw string) []ChoiceProb {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []ChoiceProb
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// DecodeAttributionsJSON unmarshals a stored JSON slice of FeatureShift safely.
func DecodeAttributionsJSON(raw string) []FeatureShift {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []FeatureShift
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

// DecodeEvidenceJSON unmarshals a stored JSON slice of EvidenceTurn safely.
func DecodeEvidenceJSON(raw string) []EvidenceTurn {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []EvidenceTurn
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func mustMarshalJSON(v any, fallback string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return fallback
	}
	return string(b)
}

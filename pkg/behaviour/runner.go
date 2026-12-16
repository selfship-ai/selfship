package behaviour

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const runInterval = 6 * time.Hour

// RunInterval returns the scheduled interval between automatic behaviour analysis passes.
func RunInterval() time.Duration {
	return runInterval
}

// ErrUnconfigured is returned when no decision provider API key is configured.
var ErrUnconfigured = errors.New("behaviour: no decision provider configured")

// ClientFactory resolves the current decision provider client, provider ID, and model ID.
type ClientFactory func() (inference.ChoiceClient, string, string, error)

var (
	wake          = make(chan struct{}, 1)
	runMu         sync.Mutex
	clientMu      sync.RWMutex
	clientFactory ClientFactory
)

// SetClient sets the factory used at the start of every behaviour pass to
// pick the configured decision provider (TypeSafe or OpenRouter).
func SetClient(f ClientFactory) {
	clientMu.Lock()
	clientFactory = f
	clientMu.Unlock()
}

func currentClient() (inference.ChoiceClient, string, string, error) {
	clientMu.RLock()
	f := clientFactory
	clientMu.RUnlock()
	if f == nil {
		return nil, "", "", ErrUnconfigured
	}
	return f()
}

// Wake asks Loop to check whether a behaviour pass is due now.
func Wake() {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Loop checks once a minute, once on start, and whenever Wake is called.
func Loop(ctx context.Context, store *storage.Store, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	runOnce(ctx, store, logger)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce(ctx, store, logger)
		case <-wake:
			runOnce(ctx, store, logger)
		}
	}
}

func runOnce(ctx context.Context, store *storage.Store, logger *slog.Logger) {
	if !runMu.TryLock() {
		return
	}
	defer runMu.Unlock()

	state, err := store.BehaviourRunState()
	if err != nil {
		logger.Warn("behaviour: read state", "error", err)
		return
	}
	now := time.Now().UTC()
	firstRun := state.LastSuccess.IsZero() && state.FinishedAt.IsZero()
	intervalDue := !state.FinishedAt.IsZero() && now.Sub(state.FinishedAt) >= runInterval
	due := state.Requested || firstRun || intervalDue
	if !due {
		return
	}

	client, provider, model, err := currentClient()
	if err != nil {
		_ = store.FinishBehaviourRun(now, state.RequestSeq, "unconfigured", err.Error(), 0, 0, "")
		return
	}

	if err := store.StartBehaviourRun(now); err != nil {
		logger.Warn("behaviour: start run", "error", err)
		return
	}
	if _, err := currentPeople(); err != nil {
		logger.Warn("behaviour: people list unreadable; each email or account id is its own person", "error", err)
	}

	result, newCalls, err := AnalysePeople(ctx, store, client, provider, model)
	summary := result.All
	doneAt := time.Now().UTC()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			_ = store.FinishBehaviourRun(doneAt, state.RequestSeq, "canceled", "", 0, 0, "")
			return
		}
		logger.Warn("behaviour analysis failed", "provider", provider, "error", err)
		_ = store.FinishBehaviourRun(doneAt, state.RequestSeq, "error", err.Error(), 0, 0, "")
		return
	}

	raw, err := json.Marshal(summary)
	if err != nil {
		logger.Warn("behaviour: encode summary", "error", err)
		_ = store.FinishBehaviourRun(doneAt, state.RequestSeq, "error", err.Error(), 0, 0, "")
		return
	}

	people := make([]storage.BehaviourPerson, 0, len(result.People))
	for _, p := range result.People {
		b, err := json.Marshal(p.Summary)
		if err != nil {
			logger.Warn("behaviour: encode person summary", "person", p.Person.Key, "error", err)
			continue
		}
		people = append(people, storage.BehaviourPerson{
			Person:      p.Person.Key,
			Name:        p.Person.Name,
			Listed:      p.Person.Listed,
			Sessions:    p.Summary.Sessions,
			Turns:       p.Summary.DecisionTurns,
			SummaryJSON: string(b),
		})
	}
	if err := store.ReplaceBehaviourPeople(people); err != nil {
		logger.Warn("behaviour: store per-person summaries", "error", err)
	}
	dir, _ := currentPeople()
	if n, err := fillAutoAlignPeople(store, dir); err != nil {
		logger.Warn("behaviour: fill autoalign people", "error", err)
	} else if n > 0 {
		logger.Info("behaviour: gave earlier autoalign sessions a person", "sessions", n)
	}

	// Capture the closing AutoAlign cycle before FinishBehaviourRun closes it
	// and opens the fresh active cycle anchored at doneAt.
	closingCycle, _ := store.ActiveAutoAlignCycle()

	if err := store.FinishBehaviourRun(doneAt, state.RequestSeq, "ok", "", summary.Sessions, summary.DecisionTurns, string(raw)); err != nil {
		logger.Warn("behaviour: finish run", "error", err)
		return
	}
	logger.Info("behaviour analysis complete",
		"provider", provider,
		"model", model,
		"sessions", summary.Sessions,
		"decisions", summary.DecisionTurns,
		"workflows", len(summary.Workflows),
		"people", len(result.People),
		"new_calls", newCalls,
		"duration", doneAt.Sub(now).Round(time.Millisecond).String(),
	)

	// Finalize any pending/heuristic AutoAlign turns from the closing cycle
	// asynchronously so AutoAlign never blocks or slows behaviour DB rebuilds.
	// The newly opened active cycle starts clean at 0 for sessions arriving after doneAt.
	if closingCycle != nil && closingCycle.ID > 0 {
		go FinalizeAutoAlignCycle(ctx, store, closingCycle.ID, logger)
	}
}

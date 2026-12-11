package skills

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/storage"
)

const sessionPage = 200

var wake = make(chan struct{}, 1)

// Wake asks Loop to look at chats now. A request that arrives during a pass
// stays queued and runs when that pass finishes.
func Wake() {
	select {
	case wake <- struct{}{}:
	default:
	}
}

// Loop checks once a minute, once immediately, and whenever Wake is called, until ctx is canceled.
func Loop(ctx context.Context, store *storage.Store, model inference.Client, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	runOnce(ctx, store, model, logger, time.Now())
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runOnce(ctx, store, model, logger, time.Now())
		case <-wake:
			runOnce(ctx, store, model, logger, time.Now())
		}
	}
}

var runMu sync.Mutex

// clock stamps when a pass writes its result. Tests replace it.
var clock = time.Now

// onPassComplete runs after a skill discovery pass finishes.
var onPassComplete func()

// SetOnPassComplete registers a callback invoked whenever a skill discovery
// pass completes.
func SetOnPassComplete(f func()) {
	onPassComplete = f
}

// outcomeLabeller picks the step labeller for a pass; nil means the word
// lists. SetLabeller and tests replace it.
var outcomeLabeller = LabellerFromEnv

// SetLabeller sets how each pass picks its step labeller. f is called at the
// start of every pass, so a changed setting applies to the next one; it
// returns nil for the word lists. Without it, passes use LabellerFromEnv.
func SetLabeller(f func() Labeller) {
	if f == nil {
		f = LabellerFromEnv
	}
	outcomeLabeller = f
}

// installed lists the person's installed skills. Tests replace it.
var installed = func() []InstalledSkill {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return Installed(home)
}

func runOnce(ctx context.Context, store *storage.Store, model inference.Client, logger *slog.Logger, now time.Time) {
	if !runMu.TryLock() {
		return
	}
	defer runMu.Unlock()
	rep, err := pass(ctx, store, model, now)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, ErrModelUnconfigured) {
			logger.Warn("skill discovery", "error", err)
		}
		return
	}
	if l := rep.labels; l.Labelled > 0 || l.Fallback > 0 {
		logger.Info("step labels", "labeller", "jev", "labelled", l.Labelled, "fallback", l.Fallback)
		if l.LastErr != nil {
			logger.Warn("step labels fell back to word lists", "steps", l.Fallback, "error", l.LastErr)
		}
	}
	if rep.judged > 0 {
		logger.Info("skill review complete", "reviewed", rep.judged, "removed", rep.removed)
	}
	if v := rep.verify; v.Checked > 0 || v.Dropped > 0 {
		logger.Info("skill verification complete",
			"checked", v.Checked, "kept", v.Kept, "edited", v.Edited, "dropped", v.Dropped)
	}
	if rep.ran {
		logger.Info("skill discovery complete",
			"status", rep.status,
			"mode", rep.mode,
			"sessions", rep.sessions,
			"created", rep.created,
			"updated", rep.updated,
			"duration", clock().Sub(now).Round(time.Millisecond).String())
		if onPassComplete != nil {
			onPassComplete()
		}
	}
}

// report says what one pass did, for the log.
type report struct {
	labels   LabelStats
	ran      bool
	status   string // "ok" or "partial"
	mode     string // "full" or "incremental"
	sessions int    // sessions sent to the model
	created  int
	updated  int
	judged   int // open proposals reviewed against a new prompt version
	removed  int // open proposals that review dropped
	verify   VerifyStats
}

// Pass runs one discovery check when one is due.
func Pass(ctx context.Context, store *storage.Store, model inference.Client, now time.Time) error {
	_, err := pass(ctx, store, model, now)
	return err
}

func pass(ctx context.Context, store *storage.Store, model inference.Client, now time.Time) (report, error) {
	var rep report
	run, err := store.SkillRun()
	if err != nil {
		return rep, err
	}
	if !ShouldRun(now, State{
		Requested:   run.Requested,
		LastSuccess: run.LastSuccess,
		NextAttempt: run.NextAttempt,
		Armed:       run.Armed,
	}) {
		return rep, nil
	}
	seenSeq := run.RequestSeq
	if model == nil || !model.Available() {
		if reason := blockedReason(model); reason != "" {
			return rep, fail(store, run, seenSeq, now, errors.New(reason))
		}
		return rep, ErrModelUnconfigured
	}
	have := installed()
	judged, removed, err := review(ctx, store, model, have)
	rep.judged, rep.removed = judged, removed
	if err != nil {
		if errors.Is(err, ErrModelUnconfigured) {
			return rep, err
		}
		return rep, fail(store, run, seenSeq, now, err)
	}
	if run.SnapshotID == 0 {
		snap, err := store.MessageSnapshot()
		if err != nil {
			return rep, err
		}
		run.SnapshotID = snap
		if run.Cursor == 0 {
			run.Mode = "full"
		} else {
			run.Mode = "incremental"
		}
	}
	page, err := store.ActivityForSkills(storage.SkillQuery{
		SnapshotID:   run.SnapshotID,
		AfterTool:    run.ResumeTool,
		AfterSession: run.ResumeSession,
		ChangedOnly:  run.Mode == "incremental",
		AfterID:      run.Cursor,
		Limit:        sessionPage,
	})
	if err != nil {
		return rep, fail(store, run, seenSeq, now, err)
	}
	dialogues := groupStored(page.Rows)
	rep.mode = run.Mode
	if len(dialogues) == 0 {
		return finished(rep, finish(store, run, seenSeq, now))
	}
	taken, rest := TakeBatches(dialogues, maxBatches)
	existing, err := storedProposals(store)
	if err != nil {
		return rep, fail(store, run, seenSeq, now, err)
	}
	if err := store.MarkSkillRunStarted(clock()); err != nil {
		return rep, fail(store, run, seenSeq, now, err)
	}
	if l := outcomeLabeller(); l != nil {
		var st LabelStats
		taken, st, err = labelTaken(ctx, l, dialogues, taken, rest)
		rep.labels = st
		if err != nil {
			return rep, err
		}
	}
	in := Input{
		Dialogues: taken,
		Digest:    digestOf(page.Digest),
		Existing:  existing,
		Installed: have,
	}
	found, err := Discover(ctx, model, in)
	if err == nil {
		var vs VerifyStats
		found, vs, err = Verify(ctx, model, in, found)
		rep.verify = vs
	}
	if err != nil {
		if errors.Is(err, ErrModelUnconfigured) {
			return rep, err
		}
		return rep, fail(store, run, seenSeq, now, err)
	}
	if err := store.UpsertProposedSkills(toStored(found.Upserts)); err != nil {
		return rep, fail(store, run, seenSeq, now, err)
	}
	rep.sessions = len(taken)
	rep.created, rep.updated = countUpserts(existing, found.Upserts)
	if len(taken) > 0 && (len(rest) > 0 || page.Sessions >= sessionPage) {
		last := taken[len(taken)-1]
		run.ResumeTool = last.Tool
		run.ResumeSession = last.SessionID
		run.Requested = true
		run.NextAttempt = time.Time{}
		run.Status = "partial"
		run.Error = ""
		run.FinishedAt = clock().UTC()
		rep.status = run.Status
		if err := store.SaveSkillRun(run, seenSeq); err != nil {
			return rep, err
		}
		rep.ran = true
		return rep, nil
	}
	return finished(rep, finish(store, run, seenSeq, now))
}

// review runs once per prompt version. It judges open proposals against the
// current bar and deletes the ones that fail. Accepted, ignored, and edited
// proposals are not touched.
func review(ctx context.Context, store *storage.Store, model inference.Client, have []InstalledSkill) (judged, removed int, err error) {
	version, err := store.SkillsJudgedVersion()
	if err != nil {
		return 0, 0, err
	}
	if version == promptVersion {
		return 0, 0, nil
	}
	if err := store.MarkSkillRunStarted(clock()); err != nil {
		return 0, 0, err
	}
	existing, err := storedProposals(store)
	if err != nil {
		return 0, 0, err
	}
	verdicts, err := Judge(ctx, model, existing, have)
	if err != nil {
		return 0, 0, err
	}
	var drop []string
	for _, v := range verdicts {
		if !v.Keep {
			drop = append(drop, v.Key)
		}
	}
	removed, err = store.DeleteOpenSkills(drop)
	if err != nil {
		return 0, 0, err
	}
	if err := store.SetSkillsJudgedVersion(promptVersion); err != nil {
		return 0, 0, err
	}
	return len(verdicts), removed, nil
}

// finished marks rep as a completed "ok" pass when finish saved the run.
func finished(rep report, err error) (report, error) {
	if err != nil {
		return rep, err
	}
	rep.ran = true
	rep.status = "ok"
	return rep, nil
}

// countUpserts splits upserts into new keys and keys that already existed.
func countUpserts(existing, upserts []Proposal) (created, updated int) {
	known := make(map[string]bool, len(existing))
	for _, p := range existing {
		known[p.Key] = true
	}
	for _, p := range upserts {
		if known[p.Key] {
			updated++
		} else {
			created++
		}
	}
	return created, updated
}

func finish(store *storage.Store, run storage.SkillRun, seenSeq int64, now time.Time) error {
	run.Cursor = run.SnapshotID
	run.SnapshotID = 0
	run.ResumeTool = ""
	run.ResumeSession = ""
	run.Mode = ""
	run.Requested = false
	run.Status = "ok"
	run.Error = ""
	run.LastSuccess = now.UTC()
	run.NextAttempt = time.Time{}
	run.FinishedAt = clock().UTC()
	return store.SaveSkillRun(run, seenSeq)
}

type credentialBlocker interface {
	BlockedReason() string
}

func blockedReason(model inference.Client) string {
	if model == nil {
		return ""
	}
	blocker, ok := model.(credentialBlocker)
	if !ok {
		return ""
	}
	return strings.TrimSpace(blocker.BlockedReason())
}

func fail(store *storage.Store, run storage.SkillRun, seenSeq int64, now time.Time, cause error) error {
	run.Status = "error"
	run.Error = cause.Error()
	run.NextAttempt = now.UTC().Add(RetryAfter)
	run.FinishedAt = clock().UTC()
	_ = store.SaveSkillRun(run, seenSeq)
	return cause
}

func groupStored(rows []storage.SpokenRow) []Dialogue {
	in := make([]TurnRow, len(rows))
	for i, row := range rows {
		in[i] = TurnRow{
			ID: row.ID, Tool: row.Tool, SessionID: row.SessionID,
			Kind: row.Kind, Text: row.Text, Seq: row.Seq,
			ToolName: row.ToolName, ToolCallID: row.ToolCallID, IsError: row.IsError,
			Input: row.Input, ExitCode: row.ExitCode,
		}
	}
	return Group(in)
}

func digestOf(rows []storage.SpokenRow) []DigestLine {
	out := make([]DigestLine, 0, len(rows))
	for _, row := range rows {
		out = append(out, DigestLine{Tool: row.Tool, SessionID: row.SessionID, Text: row.Text})
	}
	return ClipDigest(out)
}

func storedProposals(store *storage.Store) ([]Proposal, error) {
	rows, err := store.ListSkillProposals()
	if err != nil {
		return nil, err
	}
	out := make([]Proposal, len(rows))
	for i, row := range rows {
		out[i] = Proposal{
			Key: row.Key, Title: row.Title, Body: row.Body, Evidence: row.Evidence,
			Status: row.Status, Edited: row.Edited,
			Succeeded: row.Succeeded, Corrected: row.Corrected,
			Verdict: row.Verdict, VerdictReason: row.VerdictReason, Sessions: row.Sessions,
		}
	}
	return out, nil
}

func toStored(items []Proposal) []storage.SkillProposal {
	out := make([]storage.SkillProposal, len(items))
	for i, item := range items {
		out[i] = storage.SkillProposal{
			Key: item.Key, Title: item.Title, Body: item.Body, Evidence: item.Evidence,
			Status: item.Status, Edited: item.Edited,
			Succeeded: item.Succeeded, Corrected: item.Corrected,
			Verdict: item.Verdict, VerdictReason: item.VerdictReason, Sessions: item.Sessions,
		}
	}
	return out
}

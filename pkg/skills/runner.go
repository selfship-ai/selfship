package skills

import (
	"context"
	"errors"
	"log/slog"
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

func runOnce(ctx context.Context, store *storage.Store, model inference.Client, logger *slog.Logger, now time.Time) {
	if !runMu.TryLock() {
		return
	}
	defer runMu.Unlock()
	if err := Pass(ctx, store, model, now); err != nil &&
		!errors.Is(err, context.Canceled) && !errors.Is(err, ErrModelUnconfigured) {
		logger.Warn("skill discovery", "error", err)
	}
}

// Pass runs one discovery check when one is due.
func Pass(ctx context.Context, store *storage.Store, model inference.Client, now time.Time) error {
	run, err := store.SkillRun()
	if err != nil {
		return err
	}
	if !ShouldRun(now, State{
		Requested:   run.Requested,
		LastSuccess: run.LastSuccess,
		NextAttempt: run.NextAttempt,
		Armed:       run.Armed,
	}) {
		return nil
	}
	seenSeq := run.RequestSeq
	if model == nil || !model.Available() {
		if reason := blockedReason(model); reason != "" {
			return fail(store, run, seenSeq, now, errors.New(reason))
		}
		return ErrModelUnconfigured
	}
	if run.SnapshotID == 0 {
		snap, err := store.MessageSnapshot()
		if err != nil {
			return err
		}
		run.SnapshotID = snap
		if run.Cursor == 0 {
			run.Mode = "full"
		} else {
			run.Mode = "incremental"
		}
	}
	page, err := store.SpokenForSkills(storage.SkillQuery{
		SnapshotID:   run.SnapshotID,
		AfterTool:    run.ResumeTool,
		AfterSession: run.ResumeSession,
		ChangedOnly:  run.Mode == "incremental",
		AfterID:      run.Cursor,
		Limit:        sessionPage,
	})
	if err != nil {
		return fail(store, run, seenSeq, now, err)
	}
	dialogues := groupStored(page.Rows)
	if len(dialogues) == 0 {
		return finish(store, run, seenSeq, now)
	}
	taken, rest := TakeBatches(dialogues, maxBatches)
	existing, err := storedProposals(store)
	if err != nil {
		return fail(store, run, seenSeq, now, err)
	}
	if err := store.MarkSkillRunStarted(clock()); err != nil {
		return fail(store, run, seenSeq, now, err)
	}
	found, err := Discover(ctx, model, Input{
		Dialogues: taken,
		Digest:    digestOf(page.Digest),
		Existing:  existing,
	})
	if err != nil {
		if errors.Is(err, ErrModelUnconfigured) {
			return err
		}
		return fail(store, run, seenSeq, now, err)
	}
	if err := store.UpsertProposedSkills(toStored(found.Upserts)); err != nil {
		return fail(store, run, seenSeq, now, err)
	}
	if len(taken) > 0 && (len(rest) > 0 || page.Sessions >= sessionPage) {
		last := taken[len(taken)-1]
		run.ResumeTool = last.Tool
		run.ResumeSession = last.SessionID
		run.Requested = true
		run.NextAttempt = time.Time{}
		run.Status = "partial"
		run.Error = ""
		run.FinishedAt = clock().UTC()
		return store.SaveSkillRun(run, seenSeq)
	}
	return finish(store, run, seenSeq, now)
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
		}
	}
	return out
}

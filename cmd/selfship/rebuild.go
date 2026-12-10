package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/selfship-ai/selfship/pkg/extract"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func rebuildSessions(store *storage.Store, toolFilter string) int {
	sessions, err := store.ListSessions(100000)
	if err != nil {
		fmt.Fprintf(os.Stderr, "list sessions: %v\n", err)
		return 1
	}
	rebuilt, skipped, failed := 0, 0, 0
	for _, sess := range sessions {
		if toolFilter != "" && sess.Tool != toolFilter {
			continue
		}
		if extract.GetExtractor(sess.Tool) == nil {
			fmt.Printf("skip %s %s: no extractor\n", sess.Tool, sess.SessionID)
			skipped++
			continue
		}
		n, err := rebuildOne(store, sess)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				// A cloud session posted to /api/v1/ingest has its transcript on another machine.
				fmt.Printf("kept %s %s: its transcript is not on this machine\n", sess.Tool, sess.SessionID)
				skipped++
				continue
			}
			fmt.Fprintf(os.Stderr, "rebuild %s %s: %v\n", sess.Tool, sess.SessionID, err)
			failed++
			continue
		}
		if n == 0 {
			fmt.Printf("kept %s %s: the tool store returned no messages\n", sess.Tool, sess.SessionID)
			skipped++
			continue
		}
		fmt.Printf("rebuilt %s %s: %d messages\n", sess.Tool, sess.SessionID, n)
		rebuilt++
	}
	fmt.Printf("rebuild complete: %d rebuilt, %d kept, %d failed\n", rebuilt, skipped, failed)
	requestSkillDiscovery(store)
	if failed > 0 {
		return 1
	}
	return 0
}

func rebuildOne(store *storage.Store, sess storage.Session) (int, error) {
	ext := extract.GetExtractor(sess.Tool)
	result, err := ext.Extract(&sess, nil)
	if err != nil {
		return 0, err
	}
	if result == nil || len(result.Messages) == 0 {
		return 0, nil
	}
	nextSeq := 1
	for i := range result.Messages {
		result.Messages[i].SessionRowID = sess.ID
		if result.Messages[i].Seq == 0 {
			result.Messages[i].Seq = nextSeq
			nextSeq++
		} else if result.Messages[i].Seq >= nextSeq {
			nextSeq = result.Messages[i].Seq + 1
		}
		if result.Messages[i].SourceMessageID == "" {
			result.Messages[i].SourceMessageID = storage.FallbackSourceMessageID(result.Messages[i])
		}
	}
	wm := result.Watermark
	if wm.Tool == "" {
		wm.Tool = sess.Tool
	}
	if wm.SessionID == "" {
		wm.SessionID = sess.SessionID
	}
	n, err := store.ReplaceSessionCapture(sess.ID, sess.Tool, sess.SessionID, result.Messages, wm, result.Artifacts)
	if err != nil {
		return 0, err
	}
	status := result.Status
	if status == "" {
		status = "ok"
	}
	if result.PartialFailure {
		status = "partial"
	}
	_ = store.UpdateExtractionStatus(sess.ID, status)
	return n, nil
}

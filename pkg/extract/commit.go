package extract

import (
	"fmt"

	"github.com/selfship-ai/selfship/pkg/storage"
)

// Commit upserts a session and stores any message blocks the extractor has not
// seen yet. Zero inserted means the watermark already covered this chat.
func Commit(store *storage.Store, sess storage.Session) (int, error) {
	if sess.Tool == "" || sess.SessionID == "" {
		return 0, nil
	}
	if sess.ExtractionStatus == "" {
		sess.ExtractionStatus = "ok"
	}
	rowid, err := store.UpsertSession(sess)
	if err != nil {
		return 0, err
	}
	sess.ID = rowid

	ext := GetExtractor(sess.Tool)
	if ext == nil {
		_ = store.UpdateExtractionStatus(rowid, "unsupported")
		return 0, fmt.Errorf("extract: no extractor for %s", sess.Tool)
	}
	wm, err := store.GetWatermark(sess.Tool, sess.SessionID)
	if err != nil {
		return 0, err
	}
	result, err := ext.Extract(&sess, wm)
	if err != nil {
		_ = store.UpdateExtractionStatus(rowid, "failed")
		return 0, err
	}
	if result == nil {
		_ = store.UpdateExtractionStatus(rowid, "ok")
		return 0, nil
	}
	if len(result.Messages) == 0 && wm != nil && wm.SeenIDs == result.Watermark.SeenIDs {
		return 0, nil
	}

	nextSeq, err := store.NextMessageSeq(rowid)
	if err != nil {
		return 0, err
	}
	for i := range result.Messages {
		result.Messages[i].SessionRowID = rowid
		if result.Messages[i].Seq == 0 {
			result.Messages[i].Seq = nextSeq
			nextSeq++
		}
		if result.Messages[i].SourceMessageID == "" {
			result.Messages[i].SourceMessageID = storage.FallbackSourceMessageID(result.Messages[i])
		}
	}
	wmOut := result.Watermark
	if wmOut.Tool == "" {
		wmOut.Tool = sess.Tool
		wmOut.SessionID = sess.SessionID
	}
	inserted, err := store.CommitExtraction(rowid, result.Messages, wmOut)
	if err != nil {
		_ = store.UpdateExtractionStatus(rowid, "failed")
		return 0, err
	}
	status := result.Status
	if status == "" {
		status = "ok"
	}
	if result.PartialFailure {
		status = "partial"
	}
	if err := store.UpdateExtractionStatus(rowid, status); err != nil {
		return inserted, err
	}
	return inserted, nil
}

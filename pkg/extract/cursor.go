package extract

import (
	"encoding/json"
	"fmt"

	"github.com/selfship-ai/selfship/pkg/storage"
	"github.com/selfship-ai/selfship/pkg/sync/cursor"
)

// CursorExtractor reads Cursor chat data from state.vscdb, with transcript fallback.
// TranscriptOnly skips the local composer store; the cloud parse service has none.
type CursorExtractor struct {
	TranscriptOnly bool
}

func (e *CursorExtractor) Extract(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	if e.TranscriptOnly {
		return e.fromTranscript(sess, wm)
	}
	paths, err := cursor.DefaultPaths()
	if err != nil {
		return nil, err
	}
	db, err := cursor.OpenDB(paths.GlobalDB)
	if err != nil {
		return e.fromTranscript(sess, wm)
	}
	defer db.Close()

	meta, err := cursor.FetchComposerData(db, sess.SessionID)
	if err != nil {
		return e.fromTranscript(sess, wm)
	}

	var seen []string
	if wm != nil && wm.SeenIDs != "" {
		seen = storage.SeenIDs(wm.SeenIDs)
	}
	seenSet := make(map[string]bool, len(seen))
	for _, id := range seen {
		seenSet[id] = true
	}

	var msgs []storage.Message
	partial := false
	for _, h := range meta.Headers {
		if seenSet[h.BubbleID] {
			continue
		}
		blocks, err := cursor.FetchBubbleBlocks(db, sess.SessionID, h)
		if err != nil {
			partial = true
			continue
		}
		for _, b := range blocks {
			msgs = append(msgs, cursorBlockMessage(sess.SessionID, b))
		}
		seen = append(seen, h.BubbleID)
	}

	status := "ok"
	if partial {
		status = "partial"
	}

	if len(meta.Headers) == 0 {
		if tr, err := e.fromTranscript(sess, wm); err == nil && tr != nil && len(tr.Messages) > 0 {
			return tr, nil
		}
	}

	return &Result{
		Messages:       msgs,
		PartialFailure: partial,
		Status:         status,
		Watermark: storage.Watermark{
			Tool:      "cursor",
			SessionID: sess.SessionID,
			SeenIDs:   storage.EncodeSeenIDs(seen),
		},
	}, nil
}

func (e *CursorExtractor) fromTranscript(sess *storage.Session, wm *storage.Watermark) (*Result, error) {
	path := sess.TranscriptPath
	if path == "" && sess.Workspace != "" && !e.TranscriptOnly {
		paths, err := cursor.DefaultPaths()
		if err != nil {
			return nil, err
		}
		path = cursor.FindTranscriptPath(paths, sess.Workspace, sess.SessionID)
	}
	if path == "" {
		return &Result{Status: "ok"}, nil
	}

	state := &cursor.TranscriptFileState{Path: path}
	if wm != nil {
		state.LineOffset = wm.TranscriptOffset
		state.FileSize = wm.TranscriptFileSize
	}
	lines, newState, err := cursor.ReadTranscript(path, state, cursor.FetchOptions{})
	if err != nil {
		return nil, fmt.Errorf("cursor transcript: %w", err)
	}

	var msgs []storage.Message
	for _, line := range lines {
		msgs = append(msgs, cursorBlockMessage(sess.SessionID, line))
	}

	offset := 0
	var fileSize int64
	if newState != nil {
		offset = newState.LineOffset
		fileSize = newState.FileSize
	}

	return &Result{
		Messages: msgs,
		Status:   "ok",
		Watermark: storage.Watermark{
			Tool:               "cursor",
			SessionID:          sess.SessionID,
			TranscriptOffset:   offset,
			TranscriptFileSize: fileSize,
		},
	}, nil
}

func cursorBlockMessage(sessionID string, b cursor.Message) storage.Message {
	kind := b.Kind
	if kind == "" {
		switch b.Role {
		case cursor.RoleUser:
			kind = storage.KindUserText
		case cursor.RoleTool:
			kind = storage.KindToolResult
		case cursor.RoleSystem:
			kind = storage.KindSystem
		default:
			kind = storage.KindAssistantText
		}
	}
	created := ""
	if !b.CreatedAt.IsZero() {
		created = b.CreatedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	sourceID := b.ID
	if sourceID == "" {
		sourceID = lineSourceID("cursor", sessionID, 0, b.Text)
	}
	raw, _ := json.Marshal(b)
	return newBlock("cursor", sessionID, b.Source, sourceID, created, storage.BlockPayload{
		Kind:       kind,
		Role:       string(b.Role),
		Text:       b.Text,
		ToolName:   b.ToolName,
		ToolCallID: b.ToolCallID,
		IsError:    b.IsError,
		Input:      b.Input,
		Output:     b.Output,
	}, raw)
}

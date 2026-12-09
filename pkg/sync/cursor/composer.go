package cursor

import (
	"encoding/json"
	"fmt"
	"time"
)

// BubbleHeader is a lightweight message reference from composerData.
type BubbleHeader struct {
	BubbleID  string
	Type      int
	CreatedAt time.Time
	Grouping  map[string]any
}

// ComposerDataMeta is parsed metadata from composerData:{id}.
type ComposerDataMeta struct {
	ComposerID  string
	Name        string
	Workspace   string
	CreatedAt   time.Time
	UnifiedMode string
	Headers     []BubbleHeader
}

type composerDataJSON struct {
	ComposerID                  string `json:"composerId"`
	Name                        string `json:"name"`
	CreatedAt                   int64  `json:"createdAt"`
	UnifiedMode                 string `json:"unifiedMode"`
	FullConversationHeadersOnly []struct {
		BubbleID  string         `json:"bubbleId"`
		Type      int            `json:"type"`
		CreatedAt string         `json:"createdAt"`
		Grouping  map[string]any `json:"grouping"`
	} `json:"fullConversationHeadersOnly"`
}

// FetchComposerData loads and parses composerData:{id} from the global DB.
func FetchComposerData(db *DB, composerID string) (*ComposerDataMeta, error) {
	raw, err := db.GetKV("composerData:" + composerID)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("cursor composer: not found %q", composerID)
	}
	return parseComposerDataMeta(raw)
}

func parseComposerDataMeta(raw []byte) (*ComposerDataMeta, error) {
	var doc composerDataJSON
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("cursor composer: parse: %w", err)
	}

	meta := &ComposerDataMeta{
		ComposerID:  doc.ComposerID,
		Name:        doc.Name,
		UnifiedMode: doc.UnifiedMode,
	}
	if doc.CreatedAt > 0 {
		meta.CreatedAt = time.UnixMilli(doc.CreatedAt)
	}

	for _, h := range doc.FullConversationHeadersOnly {
		header := BubbleHeader{
			BubbleID: h.BubbleID,
			Type:     h.Type,
			Grouping: h.Grouping,
		}
		if h.CreatedAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, h.CreatedAt); err == nil {
				header.CreatedAt = t
			} else if t, err := time.Parse(time.RFC3339, h.CreatedAt); err == nil {
				header.CreatedAt = t
			}
		}
		meta.Headers = append(meta.Headers, header)
	}
	return meta, nil
}

// FetchMessages loads normalized messages for a composer from SQLite.
func FetchMessages(db *DB, composerID string, opts FetchOptions, wm *ComposerWatermark) ([]Message, *ComposerWatermark, error) {
	meta, err := FetchComposerData(db, composerID)
	if err != nil {
		return nil, wm, err
	}

	if wm == nil {
		wm = &ComposerWatermark{ComposerID: composerID}
	}

	var messages []Message
	seen := make(map[string]bool, len(wm.SeenBubbleIDs))
	for _, id := range wm.SeenBubbleIDs {
		seen[id] = true
	}

	for _, h := range meta.Headers {
		if !opts.Since.IsZero() && !h.CreatedAt.IsZero() && h.CreatedAt.Before(opts.Since) {
			continue
		}
		if !opts.Until.IsZero() && !h.CreatedAt.IsZero() && h.CreatedAt.After(opts.Until) {
			continue
		}
		if seen[h.BubbleID] {
			continue
		}

		blocks, err := FetchBubbleBlocks(db, composerID, h)
		if err != nil {
			return nil, wm, err
		}
		if len(blocks) == 0 {
			continue
		}
		messages = append(messages, blocks...)
		seen[h.BubbleID] = true
		wm.SeenBubbleIDs = append(wm.SeenBubbleIDs, h.BubbleID)
		if !h.CreatedAt.IsZero() {
			wm.LastBubbleCreatedAt = h.CreatedAt
		}
		wm.LastBubbleID = h.BubbleID
	}

	wm.HeaderCount = len(meta.Headers)
	wm.Name = meta.Name
	return messages, wm, nil
}

// DumpSession returns a full session dump from SQLite.
func DumpSession(db *DB, composerID string, opts FetchOptions) (*SessionDump, error) {
	meta, err := FetchComposerData(db, composerID)
	if err != nil {
		return nil, err
	}

	var messages []Message
	for _, h := range meta.Headers {
		if !opts.Since.IsZero() && !h.CreatedAt.IsZero() && h.CreatedAt.Before(opts.Since) {
			continue
		}
		if !opts.Until.IsZero() && !h.CreatedAt.IsZero() && h.CreatedAt.After(opts.Until) {
			continue
		}
		blocks, err := FetchBubbleBlocks(db, composerID, h)
		if err != nil {
			return nil, err
		}
		messages = append(messages, blocks...)
	}

	return &SessionDump{
		ComposerID: composerID,
		Name:       meta.Name,
		Source:     "sqlite",
		Messages:   messages,
	}, nil
}

package cursor

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
)

// ComposerWatermark tracks incremental sync state for one composer.
type ComposerWatermark struct {
	ComposerID          string    `json:"composerId"`
	Name                string    `json:"name,omitempty"`
	HeaderCount         int       `json:"headerCount"`
	LastBubbleID        string    `json:"lastBubbleId,omitempty"`
	LastBubbleCreatedAt time.Time `json:"lastBubbleCreatedAt,omitempty"`
	SeenBubbleIDs       []string  `json:"seenBubbleIds,omitempty"`
}

// WatermarkStore persists sync cursors.
type WatermarkStore struct {
	Path        string                          `json:"-"`
	GlobalSince time.Time                       `json:"globalSince,omitempty"`
	Composers   map[string]*ComposerWatermark   `json:"composers"`
	Transcripts map[string]*TranscriptFileState `json:"transcripts"`
}

// DefaultWatermarkPath returns ~/.selfship/sship-oss/cursor-watermark.json
func DefaultWatermarkPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return apphome.In(home, "cursor-watermark.json"), nil
}

// LoadWatermark reads the watermark file or returns an empty store.
func LoadWatermark(path string) (*WatermarkStore, error) {
	store := &WatermarkStore{
		Path:        path,
		Composers:   make(map[string]*ComposerWatermark),
		Transcripts: make(map[string]*TranscriptFileState),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, fmt.Errorf("cursor watermark: read: %w", err)
	}
	if err := json.Unmarshal(data, store); err != nil {
		return nil, fmt.Errorf("cursor watermark: parse: %w", err)
	}
	if store.Composers == nil {
		store.Composers = make(map[string]*ComposerWatermark)
	}
	if store.Transcripts == nil {
		store.Transcripts = make(map[string]*TranscriptFileState)
	}
	store.Path = path
	return store, nil
}

// Save writes the watermark file.
func (s *WatermarkStore) Save() error {
	if s.Path == "" {
		return fmt.Errorf("cursor watermark: no path set")
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(s.Path, data, 0o644)
}

// GetComposer returns the watermark for a composer, creating if needed.
func (s *WatermarkStore) GetComposer(id string) *ComposerWatermark {
	if wm, ok := s.Composers[id]; ok {
		return wm
	}
	wm := &ComposerWatermark{ComposerID: id}
	s.Composers[id] = wm
	return wm
}

// GetTranscript returns transcript state for a file path.
func (s *WatermarkStore) GetTranscript(path string) *TranscriptFileState {
	if st, ok := s.Transcripts[path]; ok {
		return st
	}
	st := &TranscriptFileState{Path: path}
	s.Transcripts[path] = st
	return st
}

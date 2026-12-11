package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// TypeSafe's System One API serves Jev, a decision model that answers typed
// questions (yes/no, a choice, a score) about a piece of state instead of
// generating text. See https://docs.typesafe.ai.
const (
	JevURL   = "https://api.typesafe.ai/v1/systemone"
	JevModel = "jev-latest"
)

// Jev calls TypeSafe's System One API. Zero URL, Model and HTTP fields use
// JevURL, JevModel and a client with a 30 second timeout.
type Jev struct {
	APIKey string
	URL    string
	Model  string
	HTTP   *http.Client
	// Retries is how many times a 429 or 529 answer is retried. Zero means 3.
	Retries int
}

// ChoiceAnswer is Jev's answer to a choice question.
type ChoiceAnswer struct {
	Choice        string             `json:"choice"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

const jevQuestion = "label"

// Choice asks Jev to pick one key of criteria for state. criteria maps each
// option name to its description.
func (j Jev) Choice(ctx context.Context, state any, instructions string, criteria map[string]string) (ChoiceAnswer, error) {
	if strings.TrimSpace(j.APIKey) == "" {
		return ChoiceAnswer{}, fmt.Errorf("inference: jev: no API key")
	}
	body, err := json.Marshal(map[string]any{
		"model": firstNonEmpty(j.Model, JevModel),
		"state": state,
		"questions": map[string]any{
			jevQuestion: map[string]any{
				"type":         "choice",
				"instructions": instructions,
				"criteria":     criteria,
			},
		},
	})
	if err != nil {
		return ChoiceAnswer{}, fmt.Errorf("inference: jev: encode: %w", err)
	}
	raw, err := j.post(ctx, body)
	if err != nil {
		return ChoiceAnswer{}, err
	}
	var out struct {
		Answers map[string]struct {
			Type string `json:"type"`
			ChoiceAnswer
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ChoiceAnswer{}, fmt.Errorf("inference: jev: decode: %w", err)
	}
	ans, ok := out.Answers[jevQuestion]
	if !ok || ans.Type != "choice" {
		return ChoiceAnswer{}, fmt.Errorf("inference: jev: no choice answer")
	}
	if _, known := criteria[ans.Choice]; !known {
		return ChoiceAnswer{}, fmt.Errorf("inference: jev: unknown choice %q", ans.Choice)
	}
	return ans.ChoiceAnswer, nil
}

func (j Jev) post(ctx context.Context, body []byte) ([]byte, error) {
	client := j.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	retries := j.Retries
	if retries <= 0 {
		retries = 3
	}
	wait := time.Second
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, firstNonEmpty(j.URL, JevURL), bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("inference: jev: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(j.APIKey))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("inference: jev: %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("inference: jev: read: %w", err)
		}
		if resp.StatusCode/100 == 2 {
			return raw, nil
		}
		busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 529
		if !busy || attempt >= retries {
			return nil, fmt.Errorf("inference: jev: status %d: %s", resp.StatusCode, clipBody(raw))
		}
		delay := wait
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 60 {
			delay = time.Duration(s) * time.Second
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		wait *= 2
	}
}

func clipBody(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

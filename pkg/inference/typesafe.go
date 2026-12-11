package inference

import (
	"context"
	"net/http"
	"strings"
)

// TypeSafe's System One API serves Jev, a decision model that answers typed
// questions (yes/no, a choice, a score) about a piece of state instead of
// generating text. See https://docs.typesafe.ai.
const (
	JevURL   = "https://api.typesafe.ai/v1/systemone"
	JevModel = "jev-1.14.0"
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
	return systemOneClient{
		ProviderName: "jev",
		APIKey:       j.APIKey,
		URL:          j.URL,
		Model:        j.Model,
		DefaultURL:   JevURL,
		DefaultModel: JevModel,
		HTTP:         j.HTTP,
		Retries:      j.Retries,
	}.choice(ctx, state, instructions, criteria)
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

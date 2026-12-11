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

// Provider IDs for structured decision (System One) models.
const (
	ProviderTypesafe   = "typesafe"
	ProviderOpenRouter = "openrouter"

	OpenRouterDecisionsURL = "https://openrouter.ai/api/alpha/decisions"
	OpenRouterJevModel     = "typesafe/jev-1.14"
)

// ChoiceClient answers typed choice questions about a piece of state.
type ChoiceClient interface {
	Choice(ctx context.Context, state any, instructions string, criteria map[string]string) (ChoiceAnswer, error)
}

// DecisionModel describes one model supported by a DecisionProvider.
type DecisionModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// DecisionProvider describes a provider of structured decision models and
// builds ChoiceClients for it. New providers embed baseDecisionProvider and
// register themselves in decisionProviders.
type DecisionProvider interface {
	ID() string
	Name() string
	DefaultURL() string
	DefaultModel() string
	Models() []DecisionModel
	EnvKey() string
	SupportsModel(model string) bool
	NewClient(apiKey, model string) ChoiceClient
}

// baseDecisionProvider is the shared base implementation embedded by concrete
// System One / Decisions API providers.
type baseDecisionProvider struct {
	id         string
	name       string
	defaultURL string
	envKey     string
	models     []DecisionModel
}

func (p baseDecisionProvider) ID() string          { return p.id }
func (p baseDecisionProvider) Name() string        { return p.name }
func (p baseDecisionProvider) DefaultURL() string  { return p.defaultURL }
func (p baseDecisionProvider) EnvKey() string      { return p.envKey }
func (p baseDecisionProvider) DefaultModel() string {
	if len(p.models) == 0 {
		return ""
	}
	return p.models[0].ID
}

func (p baseDecisionProvider) Models() []DecisionModel {
	out := make([]DecisionModel, len(p.models))
	copy(out, p.models)
	return out
}

func (p baseDecisionProvider) SupportsModel(model string) bool {
	model = strings.TrimSpace(model)
	for _, m := range p.models {
		if m.ID == model {
			return true
		}
	}
	return false
}

func (p baseDecisionProvider) resolveModel(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return p.DefaultModel()
	}
	return model
}

// TypesafeProvider calls TypeSafe's System One API directly.
type TypesafeProvider struct {
	baseDecisionProvider
}

// NewTypesafeProvider returns the built-in TypeSafe decision provider.
func NewTypesafeProvider() TypesafeProvider {
	return TypesafeProvider{
		baseDecisionProvider: baseDecisionProvider{
			id:         ProviderTypesafe,
			name:       "TypeSafe",
			defaultURL: JevURL,
			envKey:     "TYPESAFE_API_KEY",
			models: []DecisionModel{
				{ID: JevModel, Name: "Jev 1.14"},
			},
		},
	}
}

func (p TypesafeProvider) NewClient(apiKey, model string) ChoiceClient {
	return Jev{
		APIKey: apiKey,
		URL:    p.defaultURL,
		Model:  p.resolveModel(model),
	}
}

// OpenRouterProvider routes Jev decision calls through OpenRouter's Decisions API.
type OpenRouterProvider struct {
	baseDecisionProvider
}

// NewOpenRouterProvider returns the built-in OpenRouter decision provider.
func NewOpenRouterProvider() OpenRouterProvider {
	return OpenRouterProvider{
		baseDecisionProvider: baseDecisionProvider{
			id:         ProviderOpenRouter,
			name:       "OpenRouter",
			defaultURL: OpenRouterDecisionsURL,
			envKey:     "OPENROUTER_API_KEY",
			models: []DecisionModel{
				{ID: OpenRouterJevModel, Name: "Jev 1.14"},
			},
		},
	}
}

func (p OpenRouterProvider) NewClient(apiKey, model string) ChoiceClient {
	return OpenRouterDecision{
		systemOneClient: systemOneClient{
			ProviderName: p.id,
			APIKey:       apiKey,
			URL:          p.defaultURL,
			Model:        p.resolveModel(model),
			DefaultURL:   p.defaultURL,
			DefaultModel: p.DefaultModel(),
		},
	}
}

// OpenRouterDecision calls OpenRouter's Decisions API for structured choice
// questions.
type OpenRouterDecision struct {
	systemOneClient
}

// Choice asks the configured OpenRouter decision model to pick one key of
// criteria for state.
func (c OpenRouterDecision) Choice(ctx context.Context, state any, instructions string, criteria map[string]string) (ChoiceAnswer, error) {
	if c.ProviderName == "" {
		c.ProviderName = ProviderOpenRouter
	}
	if c.DefaultURL == "" {
		c.DefaultURL = OpenRouterDecisionsURL
	}
	if c.DefaultModel == "" {
		c.DefaultModel = OpenRouterJevModel
	}
	return c.systemOneClient.choice(ctx, state, instructions, criteria)
}

var decisionProviders = []DecisionProvider{
	NewTypesafeProvider(),
	NewOpenRouterProvider(),
}

// DecisionProviders returns all registered decision providers in display order.
func DecisionProviders() []DecisionProvider {
	out := make([]DecisionProvider, len(decisionProviders))
	copy(out, decisionProviders)
	return out
}

// LookupDecisionProvider finds a registered decision provider by ID.
func LookupDecisionProvider(id string) (DecisionProvider, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range decisionProviders {
		if p.ID() == id {
			return p, true
		}
	}
	return nil, false
}

// NewChoiceClient constructs a ChoiceClient for the named provider.
func NewChoiceClient(providerID, apiKey, model string) (ChoiceClient, error) {
	if strings.TrimSpace(providerID) == "" {
		providerID = ProviderTypesafe
	}
	p, ok := LookupDecisionProvider(providerID)
	if !ok {
		return nil, fmt.Errorf("inference: unknown decision provider %q", providerID)
	}
	if model != "" && !p.SupportsModel(model) {
		return nil, fmt.Errorf("inference: provider %q does not support model %q", p.ID(), model)
	}
	return p.NewClient(apiKey, model), nil
}

// systemOneClient is the shared HTTP transport for System One / Decisions API
// providers (TypeSafe direct, OpenRouter Decisions, and future compatible providers).
type systemOneClient struct {
	ProviderName string
	APIKey       string
	URL          string
	Model        string
	DefaultURL   string
	DefaultModel string
	HTTP         *http.Client
	Retries      int
}

func (c systemOneClient) errPrefix() string {
	if c.ProviderName != "" {
		return "inference: " + c.ProviderName
	}
	return "inference: jev"
}

func (c systemOneClient) choice(ctx context.Context, state any, instructions string, criteria map[string]string) (ChoiceAnswer, error) {
	prefix := c.errPrefix()
	if strings.TrimSpace(c.APIKey) == "" {
		return ChoiceAnswer{}, fmt.Errorf("%s: no API key", prefix)
	}
	body, err := json.Marshal(map[string]any{
		"model": firstNonEmpty(c.Model, c.DefaultModel),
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
		return ChoiceAnswer{}, fmt.Errorf("%s: encode: %w", prefix, err)
	}
	raw, err := c.post(ctx, body)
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
		return ChoiceAnswer{}, fmt.Errorf("%s: decode: %w", prefix, err)
	}
	ans, ok := out.Answers[jevQuestion]
	if !ok || ans.Type != "choice" {
		return ChoiceAnswer{}, fmt.Errorf("%s: no choice answer", prefix)
	}
	if _, known := criteria[ans.Choice]; !known {
		return ChoiceAnswer{}, fmt.Errorf("%s: unknown choice %q", prefix, ans.Choice)
	}
	return ans.ChoiceAnswer, nil
}

func (c systemOneClient) post(ctx context.Context, body []byte) ([]byte, error) {
	prefix := c.errPrefix()
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	retries := c.Retries
	if retries <= 0 {
		retries = 3
	}
	wait := time.Second
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, firstNonEmpty(c.URL, c.DefaultURL), bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(c.APIKey))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: read: %w", prefix, err)
		}
		if resp.StatusCode/100 == 2 {
			return raw, nil
		}
		busy := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 529
		if !busy || attempt >= retries {
			return nil, fmt.Errorf("%s: status %d: %s", prefix, resp.StatusCode, clipBody(raw))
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

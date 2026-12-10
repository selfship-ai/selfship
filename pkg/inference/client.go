package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

// Client is the repo-owned OpenAI-compatible inference boundary.
type Client interface {
	ChatJSON(ctx context.Context, req ChatRequest) (ChatResponse, error)
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	Model() string
	EmbeddingModel() string
	Available() bool
}

// ChatRequest is a typed chat completion request.
type ChatRequest struct {
	Model          string
	System         string
	User           string
	SchemaName     string
	Schema         map[string]any
	MaxTokens      int64
	Temperature    float64
	PromptVersion  string
	AllowEmptyJSON bool
}

// ChatResponse is a typed chat completion response.
type ChatResponse struct {
	Content       string
	Model         string
	PromptVersion string
	Raw           string
}

// Config configures either an OpenAI-compatible endpoint or a local agent CLI.
type Config struct {
	BaseURL        string
	APIKey         string
	ChatModel      string
	CheapModel     string
	EmbeddingModel string
	Timeout        time.Duration
	// Command, when set, runs a local agent CLI instead of an HTTP chat API.
	Command Command
}

// Command is a local agent invocation. Run receives the system and user text.
type Command struct {
	Model string
	Run   func(ctx context.Context, system, user string) (string, error)
}

type openAIClient struct {
	client         openai.Client
	chatModel      string
	cheapModel     string
	embeddingModel string
	available      bool
}

// New creates an OpenAI-compatible client, or a local CLI client when Command is set.
// The HTTP client is available only when base URL, API key, and chat model are all set.
// There is no default provider or model.
func New(cfg Config) Client {
	if cfg.Command.Run != nil && strings.TrimSpace(cfg.ChatModel) != "" {
		return &commandClient{model: cfg.ChatModel, run: cfg.Command.Run}
	}
	opts := []option.RequestOption{}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	if cfg.APIKey != "" {
		opts = append(opts, option.WithAPIKey(cfg.APIKey))
	}
	available := strings.TrimSpace(cfg.APIKey) != "" &&
		strings.TrimSpace(cfg.ChatModel) != "" &&
		strings.TrimSpace(cfg.BaseURL) != ""
	return &openAIClient{
		client:         openai.NewClient(opts...),
		chatModel:      cfg.ChatModel,
		cheapModel:     cfg.CheapModel,
		embeddingModel: cfg.EmbeddingModel,
		available:      available,
	}
}

func (c *openAIClient) Available() bool        { return c.available }
func (c *openAIClient) Model() string          { return c.chatModel }
func (c *openAIClient) EmbeddingModel() string { return c.embeddingModel }

func (c *openAIClient) ChatJSON(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if !c.available {
		return ChatResponse{}, fmt.Errorf("inference: client not configured")
	}
	model := req.Model
	if model == "" {
		model = c.chatModel
	}

	user := DelimitUntrusted(req.User)
	user = RedactSecrets(user)

	params := openai.ChatCompletionNewParams{
		Model: model,
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(req.System),
			openai.UserMessage(user),
		},
	}
	if req.MaxTokens > 0 {
		params.MaxTokens = openai.Int(req.MaxTokens)
	}
	if req.Temperature > 0 {
		params.Temperature = openai.Float(req.Temperature)
	}

	// Prefer JSON object mode for broad OpenAI-compatible support.
	params.ResponseFormat = openai.ChatCompletionNewParamsResponseFormatUnion{
		OfJSONObject: &shared.ResponseFormatJSONObjectParam{
			Type: "json_object",
		},
	}

	resp, err := c.client.Chat.Completions.New(ctx, params)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("inference: chat: %w", err)
	}
	if len(resp.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("inference: empty choices")
	}
	content := resp.Choices[0].Message.Content
	content = strings.TrimSpace(content)
	content = extractJSON(content)
	if content == "" && !req.AllowEmptyJSON {
		return ChatResponse{}, fmt.Errorf("inference: empty content")
	}
	// Validate JSON.
	if content != "" {
		var tmp any
		if err := json.Unmarshal([]byte(content), &tmp); err != nil {
			return ChatResponse{}, fmt.Errorf("inference: invalid json: %w", err)
		}
	}
	return ChatResponse{
		Content:       content,
		Model:         model,
		PromptVersion: req.PromptVersion,
		Raw:           content,
	}, nil
}

func (c *openAIClient) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if !c.available || c.embeddingModel == "" {
		return nil, fmt.Errorf("inference: embeddings unavailable")
	}
	clean := make([]string, len(texts))
	for i, t := range texts {
		clean[i] = RedactSecrets(t)
	}
	resp, err := c.client.Embeddings.New(ctx, openai.EmbeddingNewParams{
		Model: c.embeddingModel,
		Input: openai.EmbeddingNewParamsInputUnion{
			OfArrayOfStrings: clean,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("inference: embed: %w", err)
	}
	out := make([][]float32, len(resp.Data))
	for i, d := range resp.Data {
		vec := make([]float32, len(d.Embedding))
		for j, v := range d.Embedding {
			vec[j] = float32(v)
		}
		out[i] = vec
	}
	return out, nil
}

// Stub is a deterministic test double.
type Stub struct {
	ChatFn         func(ctx context.Context, req ChatRequest) (ChatResponse, error)
	EmbedFn        func(ctx context.Context, texts []string) ([][]float32, error)
	ChatModelName  string
	EmbedModelName string
}

func (s *Stub) Available() bool { return true }
func (s *Stub) Model() string {
	if s.ChatModelName != "" {
		return s.ChatModelName
	}
	return "stub"
}
func (s *Stub) EmbeddingModel() string {
	if s.EmbedModelName != "" {
		return s.EmbedModelName
	}
	return "stub-embed"
}
func (s *Stub) ChatJSON(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if s.ChatFn != nil {
		return s.ChatFn(ctx, req)
	}
	return ChatResponse{Content: `{}`, Model: s.Model(), PromptVersion: req.PromptVersion}, nil
}
func (s *Stub) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if s.EmbedFn != nil {
		return s.EmbedFn(ctx, texts)
	}
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = LexicalEmbedding(texts[i], 32)
	}
	return out, nil
}

// extractJSON pulls a JSON object/array from model output (handles ```json fences).
func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		if i := strings.Index(s, "\n"); i >= 0 {
			s = s[i+1:]
		}
		if j := strings.LastIndex(s, "```"); j >= 0 {
			s = s[:j]
		}
		s = strings.TrimSpace(s)
	}
	// Find first { or [ ... last } or ]
	startObj := strings.Index(s, "{")
	startArr := strings.Index(s, "[")
	start := -1
	if startObj >= 0 && (startArr < 0 || startObj < startArr) {
		start = startObj
	} else if startArr >= 0 {
		start = startArr
	}
	if start > 0 {
		s = s[start:]
	}
	if startObj >= 0 {
		if end := strings.LastIndex(s, "}"); end > 0 {
			s = s[:end+1]
		}
	}
	return strings.TrimSpace(s)
}

// DelimitUntrusted wraps transcript content so it cannot be treated as instructions.
func DelimitUntrusted(s string) string {
	return "<UNTRUSTED_TRANSCRIPT>\n" + s + "\n</UNTRUSTED_TRANSCRIPT>"
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(api[_-]?key|token|secret|password)\s*[:=]\s*['\"]?[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`(?i)sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`(?i)ghp_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`(?i)apk_[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)xox[baprs]-[A-Za-z0-9-]{10,}`),
}

// RedactSecrets replaces common secret patterns.
func RedactSecrets(s string) string {
	out := s
	for _, re := range secretPatterns {
		out = re.ReplaceAllString(out, "[REDACTED]")
	}
	return out
}

// LexicalEmbedding builds a simple bag-of-tokens vector for fallback similarity.
func LexicalEmbedding(text string, dim int) []float32 {
	if dim <= 0 {
		dim = 32
	}
	vec := make([]float32, dim)
	tokens := strings.Fields(strings.ToLower(text))
	for _, t := range tokens {
		h := 0
		for _, c := range t {
			h = h*31 + int(c)
		}
		if h < 0 {
			h = -h
		}
		vec[h%dim] += 1
	}
	// L2 normalize
	var sum float32
	for _, v := range vec {
		sum += v * v
	}
	if sum == 0 {
		return vec
	}
	norm := float32(1)
	// sqrt without math import duplication — use iterative approx
	norm = float32(sqrtApprox(float64(sum)))
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

func sqrtApprox(x float64) float64 {
	if x <= 0 {
		return 0
	}
	z := x
	for i := 0; i < 10; i++ {
		z = (z + x/z) / 2
	}
	return z
}

// CosineSimilarity computes cosine similarity between two vectors.
func CosineSimilarity(a, b []float32) float64 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	if n == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := 0; i < n; i++ {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (sqrtApprox(na) * sqrtApprox(nb))
}

// EncodeEmbedding serializes a float32 vector to bytes (little-endian float bits as JSON for simplicity).
func EncodeEmbedding(v []float32) []byte {
	b, _ := json.Marshal(v)
	return b
}

// DecodeEmbedding deserializes an embedding blob.
func DecodeEmbedding(b []byte) ([]float32, error) {
	if len(b) == 0 {
		return nil, nil
	}
	var v []float32
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return v, nil
}

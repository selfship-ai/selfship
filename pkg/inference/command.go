package inference

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type commandClient struct {
	model string
	run   func(ctx context.Context, system, user string) (string, error)
}

func (c *commandClient) Available() bool        { return c.run != nil && c.model != "" }
func (c *commandClient) Model() string          { return c.model }
func (c *commandClient) EmbeddingModel() string { return "" }

func (c *commandClient) Embed(context.Context, []string) ([][]float32, error) {
	return nil, fmt.Errorf("inference: embeddings unavailable")
}

func (c *commandClient) ChatJSON(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if !c.Available() {
		return ChatResponse{}, fmt.Errorf("inference: client not configured")
	}
	system := strings.TrimSpace(req.System)
	if system == "" {
		system = "Reply with one JSON object and no other text."
	}
	user := RedactSecrets(DelimitUntrusted(req.User))
	raw, err := c.run(ctx, system, user)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("inference: %w", err)
	}
	content := extractJSON(strings.TrimSpace(raw))
	if content == "" && !req.AllowEmptyJSON {
		return ChatResponse{}, fmt.Errorf("inference: empty content")
	}
	if content != "" {
		var tmp any
		if err := json.Unmarshal([]byte(content), &tmp); err != nil {
			return ChatResponse{}, fmt.Errorf("inference: invalid json: %w", err)
		}
	}
	return ChatResponse{
		Content:       content,
		Model:         c.model,
		PromptVersion: req.PromptVersion,
		Raw:           content,
	}, nil
}

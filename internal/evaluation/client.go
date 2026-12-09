package evaluation

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/selfship-ai/selfship/pkg/inference"
)

// Client reloads ~/.selfship/sship-oss/config.yml when it changes, so the UI and init
// apply on the next call without a daemon restart.
type Client struct {
	mu    sync.Mutex
	inner inference.Client
	stamp string
}

// NewClient returns a client bound to the current evaluation settings.
func NewClient() *Client {
	c := &Client{}
	c.current()
	return c
}

func (c *Client) current() inference.Client {
	c.mu.Lock()
	defer c.mu.Unlock()
	stamp := configStamp()
	if c.inner != nil && stamp == c.stamp {
		return c.inner
	}
	c.stamp = stamp
	settings, err := Load()
	if err != nil {
		c.inner = inference.New(inference.Config{})
		return c.inner
	}
	cfg, err := Resolve(settings)
	if err != nil {
		c.inner = inference.New(inference.Config{})
		return c.inner
	}
	c.inner = inference.New(cfg)
	return c.inner
}

func (c *Client) ChatJSON(ctx context.Context, req inference.ChatRequest) (inference.ChatResponse, error) {
	return c.current().ChatJSON(ctx, req)
}

func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return c.current().Embed(ctx, texts)
}

func (c *Client) Model() string          { return c.current().Model() }
func (c *Client) EmbeddingModel() string { return c.current().EmbeddingModel() }
func (c *Client) Available() bool        { return c.current().Available() }

// BlockedReason explains a chosen Cursor or Claude runtime that has no stored key.
func (c *Client) BlockedReason() string {
	settings, err := Load()
	if err != nil {
		return ""
	}
	return BlockedReason(settings)
}

func configStamp() string {
	paths := []string{ConfigPath(), DefaultKeyFile()}
	if settings, err := Load(); err == nil && settings.Mode == ModeTool {
		home := agentHome(settings.Tool)
		switch settings.Tool {
		case "hermes":
			paths = append(paths, filepath.Join(home, "config.yaml"), filepath.Join(home, ".env"))
		case "codex":
			paths = append(paths, filepath.Join(home, "config.toml"), filepath.Join(home, "auth.json"))
		case "goose", "openhands":
			paths = append(paths, configFile(settings.Tool, home))
		}
		if file := AgentKeyFile(settings.Tool); file != "" {
			paths = append(paths, file)
		}
		if bin, _, _, ok := acpCommand(settings.Tool); ok {
			paths = append(paths, bin)
		} else if bin, err := cliBinary(settings.Tool); err == nil {
			paths = append(paths, bin)
		}
		if settings.Tool == "custom" && settings.Command != "" {
			paths = append(paths, settings.Command)
		}
	}
	var b strings.Builder
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			b.WriteString(path + ":missing;")
			continue
		}
		b.WriteString(path + ":" + info.ModTime().UTC().Format(time.RFC3339Nano) + ";")
	}
	return b.String()
}

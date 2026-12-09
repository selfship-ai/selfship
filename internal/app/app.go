package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/selfship-ai/selfship/internal/apphome"

	"golang.org/x/sync/errgroup"

	"github.com/selfship-ai/selfship/internal/auth"
	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/mcp"
	"github.com/selfship-ai/selfship/internal/service"
	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// Run starts the webserver and MCP server in a single OS process.
func Run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	store, err := storage.Open(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	defer store.Close()

	eventBus := webserver.NewEventBus()

	ws := webserver.New(cfg.WebServerAddr, store, eventBus, logger.With("component", "webserver"))
	ws.SetAuthToken(cfg.AuthToken)
	ws.SetAllowRemote(cfg.AllowRemote)

	mcpServer := mcp.New(cfg.MCPAddr, logger.With("component", "mcp"))
	mcpServer.SetStore(store)
	mcpServer.SetAuthToken(cfg.AuthToken)
	mcpServer.SetAllowRemote(cfg.AllowRemote)

	services := []service.Runner{ws, mcpServer}

	eventBus.Subscribe("session.ingested", func(ctx context.Context, evt webserver.Event) {
		logger.Debug("session.ingested event", "payload", fmt.Sprintf("%T", evt.Payload))
	})

	// Ensure spool dir exists
	home, _ := os.UserHomeDir()
	_ = os.MkdirAll(apphome.In(home, "spool"), 0o755)

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		skills.Loop(ctx, store, evaluation.NewClient(), logger.With("component", "skills"))
		return nil
	})
	g.Go(func() error {
		auth.Maintain(ctx, home, auth.Endpoints{
			Issuer:   cfg.AccountIssuer,
			API:      cfg.AccountAPI,
			ClientID: cfg.CLIClientID,
		}, logger)
		return nil
	})
	for _, svc := range services {
		svc := svc
		g.Go(func() error {
			logger.Info("service starting", "service", svc.Name())
			if err := svc.Run(ctx); err != nil && ctx.Err() == nil {
				return fmt.Errorf("%s: %w", svc.Name(), err)
			}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return err
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil
	}
	return ctx.Err()
}

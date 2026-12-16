package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	"github.com/selfship-ai/selfship/internal/apphome"

	"golang.org/x/sync/errgroup"

	"github.com/selfship-ai/selfship/internal/config"
	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/internal/mcp"
	"github.com/selfship-ai/selfship/internal/service"
	"github.com/selfship-ai/selfship/internal/webserver"
	"github.com/selfship-ai/selfship/pkg/behaviour"
	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/people"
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

	autoAlign := behaviour.NewAutoAlignWorker(store, logger.With("component", "autoalign"))

	eventBus.Subscribe("session.ingested", func(ctx context.Context, evt webserver.Event) {
		logger.Debug("session.ingested event", "payload", fmt.Sprintf("%T", evt.Payload))
		if sess, ok := evt.Payload.(storage.Session); ok {
			autoAlign.Enqueue(sess.Tool, sess.SessionID)
		}
	})

	// Ensure spool dir exists
	home, _ := os.UserHomeDir()
	_ = os.MkdirAll(apphome.In(home, "spool"), 0o755)

	g, ctx := errgroup.WithContext(ctx)
	// Step labels follow Settings (config.yml and the provider key file); the
	// boot service does not see shell variables.
	skills.SetLabeller(evaluation.StepLabeller)
	behaviour.SetClient(func() (inference.ChoiceClient, string, string, error) {
		client, choice, err := evaluation.DecisionClient(evaluation.ConfigPath())
		return client, choice.Provider, choice.Model, err
	})
	// People follow the people: list in config.yml, read again for every pass.
	behaviour.SetPeople(func() (*people.Directory, error) {
		return config.LoadPeople(evaluation.ConfigPath())
	})
	skills.SetOnPassComplete(func() {
		_ = store.RequestBehaviourAnalysis()
		behaviour.Wake()
	})
	g.Go(func() error {
		skills.Loop(ctx, store, evaluation.NewClient(), logger.With("component", "skills"))
		return nil
	})
	g.Go(func() error {
		behaviour.Loop(ctx, store, logger.With("component", "behaviour"))
		return nil
	})
	g.Go(func() error {
		autoAlign.Run(ctx)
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

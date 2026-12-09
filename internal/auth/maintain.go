package auth

import (
	"context"
	"log/slog"
	"time"
)

// Maintain refreshes the access token when less than 12 hours remain.
// A rejected refresh marks the account signed out. Network errors are retried.
// The function returns when ctx is cancelled and never stops the caller from capturing.
func Maintain(ctx context.Context, home string, ep Endpoints, logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := maintainOnce(ctx, home, ep, logger); err != nil && ctx.Err() == nil {
			logger.Info("account refresh skipped", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func maintainOnce(ctx context.Context, home string, ep Endpoints, logger *slog.Logger) error {
	current, err := Load(home)
	if err != nil {
		return nil
	}
	if !current.SignedOutAt.IsZero() || current.RefreshToken == "" {
		return nil
	}
	refreshed := false
	if !current.ExpiresAt.After(now().Add(12 * time.Hour)) {
		updated, err := Refresh(ctx, home, ep)
		if err == ErrSignedOut {
			logger.Info("signed out: run selfship login")
			return nil
		}
		if err != nil {
			return err
		}
		current = updated
		refreshed = true
	}
	due := current.CheckedAt.IsZero() || !current.CheckedAt.After(now().Add(-24*time.Hour))
	if !refreshed && !due {
		return nil
	}
	updated, err := SyncAccount(ctx, home, ep)
	if err != nil {
		return err
	}
	if updated.AccountStatus == "suspended" || updated.AccountStatus == "not_enrolled" {
		logger.Info("account is not active", "status", updated.AccountStatus, "email", updated.Email)
	}
	return nil
}

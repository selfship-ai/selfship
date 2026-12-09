package hermes

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

const reconcileInterval = 15 * time.Second

// Watch reconciles immediately, then again whenever profiles/ changes and on
// a timer. The timer is what catches a create or delete that happened while
// the daemon was down, and a state.db write the directory watch did not see.
func Watch(ctx context.Context, cfg Config) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if _, err := Reconcile(cfg); err != nil {
		logger.Warn("hermes reconcile", "error", err)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logger.Warn("hermes watch disabled", "error", err)
		poll(ctx, cfg)
		return
	}
	defer watcher.Close()
	watchPaths(watcher, cfg.Root)

	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	var debounce <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := Reconcile(cfg); err != nil {
				logger.Warn("hermes reconcile", "error", err)
			}
			watchPaths(watcher, cfg.Root)
		case <-debounce:
			if _, err := Reconcile(cfg); err != nil {
				logger.Warn("hermes reconcile", "error", err)
			}
			watchPaths(watcher, cfg.Root)
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) || event.Has(fsnotify.Write) {
				debounce = time.After(time.Second)
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			logger.Warn("hermes watch", "error", err)
		}
	}
}

func poll(ctx context.Context, cfg Config) {
	ticker := time.NewTicker(reconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := Reconcile(cfg); err != nil && cfg.Logger != nil {
				cfg.Logger.Warn("hermes reconcile", "error", err)
			}
		}
	}
}

func watchPaths(watcher *fsnotify.Watcher, root string) {
	add := func(path string) {
		if path == "" {
			return
		}
		if st, err := os.Stat(path); err != nil || !st.IsDir() {
			return
		}
		_ = watcher.Add(path)
	}
	add(root)
	add(filepath.Join(root, "profiles"))
	for _, h := range Discover(root) {
		add(h.Path)
	}
}

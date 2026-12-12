package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
	"github.com/selfship-ai/selfship/internal/config"
	initpkg "github.com/selfship-ai/selfship/internal/init"
	"github.com/selfship-ai/selfship/internal/update"
	"github.com/selfship-ai/selfship/internal/version"
)

// runUpdate is selfship update: install the latest release now. It works
// whatever update.mode says, and uses sudo when the selfship command lives in
// a folder this user cannot write.
func runUpdate() int {
	checkOnly := false
	for _, arg := range os.Args[2:] {
		switch arg {
		case "--check", "-check":
			checkOnly = true
		default:
			fmt.Fprintf(os.Stderr, "selfship update: unknown option %q\n", arg)
			return 2
		}
	}
	if !update.IsRelease(version.Version) {
		fmt.Fprintf(os.Stderr, "selfship %s was built from source and does not update itself. Pull and rebuild instead.\n", version.Version)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	statePath := update.StatePath()
	rel, err := update.Latest(ctx, nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	_ = update.Mutate(statePath, func(st *update.State) {
		st.CheckedAt = time.Now().UTC()
		st.Latest = rel.Version
		st.Error = ""
		if !update.Newer(version.Version, rel.Version) {
			st.Note = ""
		}
	})
	if !update.Newer(version.Version, rel.Version) {
		fmt.Printf("selfship %s is the latest version.\n", version.Version)
		return 0
	}
	if checkOnly {
		fmt.Printf("selfship %s is available (this is %s). Install it with: selfship update\n", rel.Version, version.Version)
		return 0
	}

	exe, err := executablePath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	bridges := update.BridgeTargets(initpkg.BridgePath())

	// A selfship command in a folder this user cannot write, such as
	// /usr/local/bin, moves to ~/.selfship/sship-oss/bin and the old path
	// becomes a link to it. The daemon runs as this user and can then
	// install later releases itself.
	daemon, link := exe, ""
	if update.Writable(exe) != nil {
		if runtime.GOOS == "windows" {
			fmt.Fprintf(os.Stderr, "selfship: %s is not writable by this user. Reinstall with install.ps1.\n", filepath.Dir(exe))
			return 1
		}
		daemon = filepath.Join(update.BinDir(), filepath.Base(exe))
		link = exe
		if err := seedBinDir(exe, daemon); err != nil {
			fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
			return 1
		}
	}

	fmt.Printf("Updating selfship %s to %s...\n", version.Version, rel.Version)
	if err := update.Install(ctx, nil, rel, version.Version, daemon, bridges, statePath); err != nil {
		fmt.Fprintf(os.Stderr, "selfship: %v\n", err)
		return 1
	}
	if link != "" {
		fmt.Printf("Moving the selfship command to %s and linking %s to it. This uses sudo once.\n", daemon, link)
		if err := sudo("ln", "-sfn", daemon, link); err != nil {
			_ = update.Mutate(statePath, func(st *update.State) { st.Pending = nil })
			fmt.Fprintf(os.Stderr, "selfship: %v\nThe new version is in %s, but %s still runs %s.\n", err, daemon, link, version.Version)
			return 1
		}
	}
	fmt.Printf("Installed selfship %s.\n", rel.Version)

	logOffset := logLenOfService()
	restarted, err := restartService()
	switch {
	case err != nil:
		fmt.Fprintf(os.Stderr, "selfship: restarting the daemon: %v\nRestart it with: selfship start\n", err)
		return 1
	case restarted:
		if err := waitServices(nil, "", logOffset); err != nil {
			fmt.Fprintf(os.Stderr, "selfship: the daemon did not come back: %v\n", err)
			return 1
		}
		fmt.Printf("Selfship is updated to the latest version %s.\n", rel.Version)
	case daemonAnswers():
		fmt.Println("A daemon outside the boot service is running the old version. Restart it to use the new one.")
	default:
		fmt.Println("The daemon was not running. Start it with: selfship start")
	}
	return 0
}

// seedBinDir copies the running binary into the user bin folder, so the
// update there keeps it as selfship.prev for a rollback.
func seedBinDir(exe, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	in, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, in, 0o755)
}

func daemonAnswers() bool {
	web, _ := serviceAddrs(nil)
	resp, err := healthClient.Get("http://" + web + "/health")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return true
}

func logLenOfService() int64 {
	_, logPath := readServiceMode()
	return logLen(logPath)
}

// daemonUpdater runs inside the background service. It installs releases
// according to update.mode and update.interval in config.yml, and calls
// restart once a new version is in place.
type daemonUpdater struct {
	exe       string
	statePath string
	logger    *slog.Logger
}

func newDaemonUpdater(logger *slog.Logger) (*daemonUpdater, error) {
	exe, err := executablePath()
	if err != nil {
		return nil, err
	}
	return &daemonUpdater{exe: exe, statePath: update.StatePath(), logger: logger.With("component", "update")}, nil
}

// started counts this start against a pending install. It returns true when
// the previous version was put back and should be run instead.
func (u *daemonUpdater) started() bool {
	rolledBack, err := update.Started(u.statePath, version.Version)
	if err != nil {
		u.logger.Warn("update state", "error", err)
	}
	if rolledBack {
		st, _ := update.LoadState(u.statePath)
		u.logger.Error("update rolled back", "error", st.Error)
	}
	return rolledBack
}

// confirmWhenHealthy clears a pending install once this daemon answers.
func (u *daemonUpdater) confirmWhenHealthy(ctx context.Context, addr string) {
	st, _ := update.LoadState(u.statePath)
	if st.Pending == nil || st.Pending.To != version.Version {
		return
	}
	if !pollHealth(ctx, addr, serviceReadyTimeout) {
		return
	}
	if err := update.Healthy(u.statePath, version.Version); err != nil {
		u.logger.Warn("update state", "error", err)
		return
	}
	u.logger.Info("update complete", "from", st.Pending.From, "to", version.Version)
}

// failed puts the previous version back when this one is a pending install
// that stopped with an error. It returns true when it did.
func (u *daemonUpdater) failed(cause error) bool {
	rolledBack, err := update.Failed(u.statePath, version.Version, cause)
	if err != nil {
		u.logger.Warn("update state", "error", err)
	}
	if rolledBack {
		st, _ := update.LoadState(u.statePath)
		u.logger.Error("update rolled back", "error", st.Error)
	}
	return rolledBack
}

func (u *daemonUpdater) loop(ctx context.Context, restart func()) {
	update.Loop(ctx, update.Options{
		Current:   version.Version,
		Daemon:    u.exe,
		Bridges:   update.BridgeTargets(initpkg.BridgePath()),
		StatePath: u.statePath,
		Settings:  updateSettings,
		Restart:   restart,
		Logger:    u.logger,
	})
}

func updateSettings() update.Settings {
	cfg := config.Default()
	if doc, err := config.LoadDocument(apphome.Dir("config.yml")); err == nil {
		cfg = doc.Config()
	}
	return update.Settings{Auto: cfg.UpdateMode != config.UpdateOff, Every: cfg.UpdateEvery()}
}

func pollHealth(ctx context.Context, addr string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
		if resp, err := healthClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return true
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(500 * time.Millisecond):
		}
	}
	return false
}

// relaunchPath is the program the service manager started. It may be a link
// to ~/.selfship/sship-oss/bin/selfship, which now holds the new binary.
func relaunchPath(exe string) string {
	if len(os.Args) > 0 && filepath.IsAbs(os.Args[0]) {
		return os.Args[0]
	}
	return exe
}

func printUpdateStatus() {
	cfg := updateSettings()
	st, err := update.LoadState(update.StatePath())
	mode := "automatic"
	if !cfg.Auto {
		mode = "off"
	}
	every := "every 24 hours"
	if cfg.Every == time.Hour {
		every = "every hour"
	}
	line := fmt.Sprintf("updates:   %s, %s; this is %s", mode, every, version.Version)
	switch {
	case err != nil:
		line += fmt.Sprintf(" (%v)", err)
	case st.Pending != nil:
		line += fmt.Sprintf("; %s installed, waiting for it to start", st.Pending.To)
	case update.Newer(version.Version, st.Latest) && st.Note == "":
		line += fmt.Sprintf("; %s is available (selfship update)", st.Latest)
	case !st.CheckedAt.IsZero():
		line += fmt.Sprintf("; up to date as of %s", st.CheckedAt.Local().Format("2006-01-02 15:04"))
	}
	fmt.Println(line)
	if st.Note != "" {
		fmt.Printf("           %s\n", st.Note)
	}
	if st.Error != "" {
		fmt.Printf("           %s\n", st.Error)
	}
}

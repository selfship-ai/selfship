package update

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/selfship-ai/selfship/internal/apphome"
)

// StatePath is ~/.selfship/sship-oss/update.json.
func StatePath() string { return apphome.Dir("update.json") }

// BinDir is ~/.selfship/sship-oss/bin, where the installer puts selfship so
// the daemon, which runs as the user, can replace it.
func BinDir() string { return apphome.Dir("bin") }

// BridgeTargets returns the installed hook bridge files. Windows keeps a copy
// with and without .exe, because hook commands name it without one.
func BridgeTargets(bridgePath string) []string {
	var out []string
	for _, p := range []string{bridgePath, bridgePath + ".exe"} {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// Install downloads rel, checks it, and replaces daemon and each bridge. It
// records the install as pending in statePath; the new daemon confirms it
// once it answers /health.
func Install(ctx context.Context, c *http.Client, rel Release, current, daemon string, bridges []string, statePath string) error {
	unlock, err := lock(filepath.Join(filepath.Dir(statePath), "update.lock"))
	if err != nil {
		return err
	}
	defer unlock()

	dir, err := os.MkdirTemp("", "selfship-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	staged, err := Fetch(ctx, c, rel, runtime.GOOS, runtime.GOARCH, dir)
	if err != nil {
		return err
	}
	if err := Preflight(ctx, staged.Daemon, rel.Version); err != nil {
		return err
	}
	targets := []Target{{Src: staged.Daemon, Dst: daemon}}
	for _, b := range bridges {
		targets = append(targets, Target{Src: staged.Bridge, Dst: b})
	}
	backups, err := Swap(targets)
	if err != nil {
		return err
	}
	return Mutate(statePath, func(st *State) {
		st.Pending = &Pending{From: current, To: rel.Version, At: time.Now().UTC(), Backups: backups}
		st.Latest = rel.Version
		st.Error = ""
		st.Note = ""
		st.Skip = slices.DeleteFunc(st.Skip, func(v string) bool { return v == rel.Version })
	})
}

// Settings is the part of config.yml the loop reads before each check.
type Settings struct {
	Auto  bool
	Every time.Duration
}

// Options configures Loop.
type Options struct {
	Current   string // the running version
	Daemon    string // the running selfship binary, symlinks resolved
	Bridges   []string
	StatePath string
	Client    *http.Client
	// Settings is read before each check, so a change in config.yml applies
	// without a restart.
	Settings func() Settings
	// Restart is called after a new version is installed. The daemon stops
	// and runs the new binary.
	Restart func()
	Logger  *slog.Logger
}

// pollEvery is how often the loop looks at the clock and config.yml. A check
// itself runs only when Settings().Every has passed since the last one.
const pollEvery = time.Minute

// Loop checks for releases until ctx ends. In auto mode it installs a newer
// release and calls Restart; otherwise it records the release for selfship
// status and the settings page.
func Loop(ctx context.Context, o Options) {
	if !IsRelease(o.Current) {
		o.Logger.Info("automatic updates are off for builds from source", "version", o.Current)
		return
	}
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if o.Tick(ctx) {
			o.Restart()
			return
		}
	}
}

// Tick runs one check when one is due. It returns true when a new version was
// installed and the daemon should restart.
func (o Options) Tick(ctx context.Context) bool {
	settings := o.Settings()
	st, _ := LoadState(o.StatePath)
	due := settings.Every
	if st.Error != "" && due > time.Hour {
		// A failed check or install is tried again within the hour.
		due = time.Hour
	}
	if !st.CheckedAt.IsZero() && time.Since(st.CheckedAt) < due {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	rel, err := Latest(ctx, o.Client)
	if err != nil {
		o.Logger.Warn("update check failed", "error", err)
		o.record(func(st *State) { st.Error = err.Error() })
		return false
	}
	if !Newer(o.Current, rel.Version) {
		o.record(func(st *State) {
			st.Latest = rel.Version
			st.Error = ""
			st.Note = ""
		})
		return false
	}

	if st.Pending != nil && st.Pending.To == rel.Version {
		// selfship update installed it but could not restart this daemon.
		// Installing again would overwrite the .prev copies with it.
		o.Logger.Info("update already installed; restarting", "version", rel.Version)
		o.record(func(st *State) { st.Latest = rel.Version })
		return true
	}

	note := ""
	switch {
	case !settings.Auto:
		note = fmt.Sprintf("Version %s is available. Automatic updates are off; run selfship update.", rel.Version)
	case slices.Contains(st.Skip, rel.Version):
		note = fmt.Sprintf("Version %s did not start here before, so it was not installed again. Run selfship update to try it.", rel.Version)
	default:
		if err := Writable(o.Daemon); err != nil {
			note = fmt.Sprintf("Version %s is available, but %s is not writable by this user. Run selfship update once; later updates install themselves.", rel.Version, filepath.Dir(o.Daemon))
		}
		for _, b := range o.Bridges {
			if note == "" && Writable(b) != nil {
				note = fmt.Sprintf("Version %s is available, but %s is not writable by this user. Run selfship update.", rel.Version, filepath.Dir(b))
			}
		}
	}
	if note != "" {
		o.Logger.Info("update available", "version", rel.Version, "note", note)
		o.record(func(st *State) {
			st.Latest = rel.Version
			st.Error = ""
			st.Note = note
		})
		return false
	}

	o.Logger.Info("installing update", "from", o.Current, "to", rel.Version)
	o.record(func(st *State) { st.Latest = rel.Version })
	if err := Install(ctx, o.Client, rel, o.Current, o.Daemon, o.Bridges, o.StatePath); err != nil {
		o.Logger.Warn("update install failed", "version", rel.Version, "error", err)
		o.record(func(st *State) { st.Error = fmt.Sprintf("installing %s: %v", rel.Version, err) })
		return false
	}
	o.Logger.Info("update installed; restarting", "version", rel.Version)
	return true
}

// record stamps the check time and applies fn.
func (o Options) record(fn func(*State)) {
	if err := Mutate(o.StatePath, func(st *State) {
		st.CheckedAt = time.Now().UTC()
		fn(st)
	}); err != nil {
		o.Logger.Warn("update state", "error", err)
	}
}

package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// State is ~/.selfship/sship-oss/update.json: what the last check found and
// an install that has not yet proved it starts.
type State struct {
	CheckedAt time.Time `json:"checked_at,omitzero"`
	Latest    string    `json:"latest,omitempty"`
	// Error is why the last check or install failed.
	Error string `json:"error,omitempty"`
	// Note says why a newer release was found but not installed.
	Note string `json:"note,omitempty"`
	// Skip lists versions that were installed here and did not start. The
	// daemon does not install them again; selfship update still can.
	Skip []string `json:"skip,omitempty"`
	// Pending is an install the new daemon has not yet confirmed.
	Pending *Pending `json:"pending,omitempty"`
	// UpdatedAt and UpdatedFrom describe the last install that started.
	UpdatedAt   time.Time `json:"updated_at,omitzero"`
	UpdatedFrom string    `json:"updated_from,omitempty"`
}

// Pending is an installed version that has not yet answered /health.
type Pending struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	At       time.Time `json:"at"`
	Attempts int       `json:"attempts"`
	Backups  []Backup  `json:"backups"`
}

// maxStarts is how many times a new version may start without becoming
// healthy before the previous binaries are put back.
const maxStarts = 2

var stateMu sync.Mutex

// LoadState reads path. A missing file is an empty State.
func LoadState(path string) (State, error) {
	var st State
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return State{}, fmt.Errorf("%s: %w", path, err)
	}
	return st, nil
}

// Mutate loads path, applies fn, and writes the result.
func Mutate(path string, fn func(*State)) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := LoadState(path)
	if err != nil {
		// A damaged file only holds check results; start again.
		st = State{}
	}
	fn(&st)
	return saveState(path, st)
}

func saveState(path string, st State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Started is called as the daemon starts. When an install of this version is
// pending it counts the start. After maxStarts starts without a healthy
// daemon it puts the previous binaries back and returns true: the caller
// should run the restored binary.
func Started(path, running string) (rolledBack bool, err error) {
	err = Mutate(path, func(st *State) {
		p := st.Pending
		if p == nil {
			return
		}
		if p.To != running {
			// The previous binary is running: restored by hand, or this
			// install was never started. Nothing is left to confirm.
			st.Pending = nil
			return
		}
		p.Attempts++
		if p.Attempts <= maxStarts {
			return
		}
		rolledBack = true
		rollback(st, fmt.Sprintf("it did not answer /health after %d starts", maxStarts))
	})
	return rolledBack, err
}

// Healthy confirms a pending install of running.
func Healthy(path, running string) error {
	return Mutate(path, func(st *State) {
		if st.Pending == nil || st.Pending.To != running {
			return
		}
		st.UpdatedFrom = st.Pending.From
		st.UpdatedAt = time.Now().UTC()
		st.Pending = nil
		st.Error = ""
		st.Note = ""
	})
}

// Failed is called when the daemon stops with an error. When running is a
// pending install it puts the previous binaries back and returns true.
func Failed(path, running string, cause error) (rolledBack bool, err error) {
	err = Mutate(path, func(st *State) {
		if st.Pending == nil || st.Pending.To != running {
			return
		}
		rolledBack = true
		rollback(st, cause.Error())
	})
	return rolledBack, err
}

func rollback(st *State, why string) {
	p := st.Pending
	st.Pending = nil
	if !slices.Contains(st.Skip, p.To) {
		st.Skip = append(st.Skip, p.To)
	}
	if err := Restore(p.Backups); err != nil {
		st.Error = fmt.Sprintf("version %s did not start (%s), and restoring %s failed: %v", p.To, why, p.From, err)
		return
	}
	st.Error = fmt.Sprintf("version %s did not start (%s). Restored %s. It will not be installed automatically again.", p.To, why, p.From)
}

// lock keeps the daemon and selfship update from installing at once.
func lock(path string) (func(), error) {
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d\n", os.Getpid())
			f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		// A lock older than any install is left from a process that died.
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > 30*time.Minute {
			_ = os.Remove(path)
			continue
		}
		return nil, errors.New("another update is in progress")
	}
	return nil, errors.New("another update is in progress")
}

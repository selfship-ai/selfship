// Package hermes discovers Hermes profiles and keeps their chats flowing into Selfship.
// Each profile is its own home: ~/.hermes is "default", and named profiles live in
// ~/.hermes/profiles/<name> with a separate config.yaml and state.db.
package hermes

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Home is one Hermes profile directory that can receive hooks and be read.
type Home struct {
	Path    string
	Name    string
	StateDB string
	Config  string
}

// DefaultRoot is the Hermes installation root, ~/.hermes.
// Named profiles hang off this directory. HERMES_HOME is not the scan root:
// that variable points at whichever profile a single process is using.
func DefaultRoot() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hermes")
}

// Discover returns homes that have both config.yaml and state.db.
// Directories under profiles/ whose name starts with "." are skipped, including
// profiles/.deleted, where Hermes moves a profile it has removed.
func Discover(root string) []Home {
	var out []Home
	if ready(root) {
		out = append(out, homeAt(root, "default"))
	}
	entries, err := os.ReadDir(filepath.Join(root, "profiles"))
	if err != nil {
		sortHomes(out)
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		dir := filepath.Join(root, "profiles", name)
		if ready(dir) {
			out = append(out, homeAt(dir, name))
		}
	}
	sortHomes(out)
	return out
}

// ConfigHomes returns every home directory that has a config.yaml, including
// ones whose state.db is already gone. Uninstall uses this so a removed
// database does not leave an Selfship hook behind.
func ConfigHomes(root string) []Home {
	var out []Home
	if _, err := os.Stat(filepath.Join(root, "config.yaml")); err == nil {
		out = append(out, homeAt(root, "default"))
	}
	entries, err := os.ReadDir(filepath.Join(root, "profiles"))
	if err != nil {
		sortHomes(out)
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		dir := filepath.Join(root, "profiles", name)
		if _, err := os.Stat(filepath.Join(dir, "config.yaml")); err == nil {
			out = append(out, homeAt(dir, name))
		}
	}
	sortHomes(out)
	return out
}

// StateDBForProfile maps a hook's profile field to that profile's state.db.
// "custom" is a Hermes fallback for a home that is not under the profiles
// directory; the caller supplies hermes_home for that case.
func StateDBForProfile(root, profile string) string {
	switch profile {
	case "", "default":
		return filepath.Join(root, "state.db")
	case "custom":
		return ""
	default:
		return filepath.Join(root, "profiles", profile, "state.db")
	}
}

// BridgeCommand is the shell command Hermes runs for one home.
// The home path is an argument so the bridge still knows which profile fired
// when HERMES_HOME is unset in that process.
func BridgeCommand(bridgePath, home string) string {
	return bridgePath + " hermes " + home
}

func ready(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); err != nil {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "state.db"))
	return err == nil && !st.IsDir()
}

func homeAt(dir, name string) Home {
	return Home{
		Path:    dir,
		Name:    name,
		StateDB: filepath.Join(dir, "state.db"),
		Config:  filepath.Join(dir, "config.yaml"),
	}
}

func sortHomes(homes []Home) {
	sort.Slice(homes, func(i, j int) bool { return homes[i].Path < homes[j].Path })
}

// Stamp is the newest mtime of state.db and its WAL, in Unix nanoseconds.
// A chat write often lands in the WAL before the main file is checkpointed.
func Stamp(stateDB string) int64 {
	stamp := fileStamp(stateDB)
	if wal := fileStamp(stateDB + "-wal"); wal > stamp {
		return wal
	}
	return stamp
}

func fileStamp(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

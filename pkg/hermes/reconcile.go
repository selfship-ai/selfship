package hermes

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
)

// Record is one home the reconciler has registered.
// A home that disappears is dropped from this list. Chats already stored in
// Selfship are left in place.
type Record struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	StateDB string `json:"state_db"`
	DBStamp int64  `json:"db_stamp"`
}

// Registry is the last set of homes written to disk.
type Registry struct {
	Homes []Record `json:"homes"`
}

// IngestFunc stores one Hermes chat. A nil return means the sweep can advance
// the database stamp. An error leaves the stamp unchanged so the next pass retries.
type IngestFunc func(SourceSession, Home) error

// Config controls one reconcile pass.
type Config struct {
	Root         string
	BridgePath   string
	RegistryPath string
	Logger       *slog.Logger
	Ingest       IngestFunc
}

// Result reports homes that appeared, homes that disappeared, and how many
// chats were offered to Ingest.
type Result struct {
	Added   []string
	Removed []string
	Swept   int
}

// Reconcile installs hooks for every ready home, sweeps databases that changed,
// and forgets homes whose directories are gone.
func Reconcile(cfg Config) (Result, error) {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	homes := Discover(cfg.Root)
	reg, err := LoadRegistry(cfg.RegistryPath)
	if err != nil {
		return Result{}, err
	}
	prev := map[string]Record{}
	for _, rec := range reg.Homes {
		prev[rec.Path] = rec
	}

	var result Result
	seen := map[string]bool{}
	next := make([]Record, 0, len(homes))
	for _, h := range homes {
		seen[h.Path] = true
		if err := InstallHome(h, cfg.BridgePath); err != nil {
			logger.Warn("hermes hook install", "profile", h.Name, "error", err)
		}
		old, known := prev[h.Path]
		stamp := Stamp(h.StateDB)
		rec := Record{Path: h.Path, Name: h.Name, StateDB: h.StateDB, DBStamp: old.DBStamp}
		if !known {
			result.Added = append(result.Added, h.Name)
			logger.Info("hermes profile registered", "profile", h.Name, "path", h.Path)
		}
		if cfg.Ingest != nil && (!known || old.DBStamp != stamp) {
			n, sweepErr := sweepHome(cfg, h)
			result.Swept += n
			if sweepErr != nil {
				logger.Warn("hermes sweep", "profile", h.Name, "error", sweepErr)
			} else {
				rec.DBStamp = stamp
			}
		}
		next = append(next, rec)
	}
	for path, rec := range prev {
		if seen[path] {
			continue
		}
		result.Removed = append(result.Removed, rec.Name)
		logger.Info("hermes profile removed", "profile", rec.Name, "path", path)
	}
	sort.Strings(result.Added)
	sort.Strings(result.Removed)
	if err := SaveRegistry(cfg.RegistryPath, Registry{Homes: next}); err != nil {
		return result, err
	}
	return result, nil
}

func sweepHome(cfg Config, h Home) (int, error) {
	sessions, err := ListSessions(h.StateDB)
	if err != nil {
		return 0, err
	}
	var failed error
	n := 0
	for _, src := range sessions {
		if src.ID == "" {
			continue
		}
		if err := cfg.Ingest(src, h); err != nil {
			failed = err
			if cfg.Logger != nil {
				cfg.Logger.Warn("hermes ingest", "profile", h.Name, "session_id", src.ID, "error", err)
			}
			continue
		}
		n++
	}
	return n, failed
}

// LoadRegistry reads the last reconcile result. A missing file is an empty set.
func LoadRegistry(path string) (Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Registry{}, nil
		}
		return Registry{}, fmt.Errorf("hermes: read registry: %w", err)
	}
	var reg Registry
	if err := json.Unmarshal(data, &reg); err != nil {
		return Registry{}, fmt.Errorf("hermes: parse registry: %w", err)
	}
	return reg, nil
}

// SaveRegistry writes the home list atomically.
func SaveRegistry(path string, reg Registry) error {
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Package ingestkey manages the key that lets selfship-bridge --cloud post a
// cloud session's messages to this daemon's /api/v1/ingest. The key lives in
// a 0600 file under ~/.selfship/sship-oss. Without it the endpoint is off.
package ingestkey

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"
)

// FileName is the key file under ~/.selfship/sship-oss.
const FileName = "ingest_key"

// Path is ~/.selfship/sship-oss/ingest_key.
func Path() string { return apphome.Dir(FileName) }

// Load returns the saved key, or "" when none is saved.
func Load() string { return LoadFrom(Path()) }

// LoadFrom reads a key file. A missing or unreadable file is no key.
func LoadFrom(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Ensure returns the saved key, creating one when none exists.
func Ensure() (string, error) { return EnsureAt(Path(), false) }

// Rotate replaces the saved key with a new one.
func Rotate() (string, error) { return EnsureAt(Path(), true) }

// EnsureAt returns the key at path, writing a new one when the file has no
// key or rotate is set.
func EnsureAt(path string, rotate bool) (string, error) {
	if !rotate {
		if key := LoadFrom(path); key != "" {
			return key, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	key := "sship_ingest_" + hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(key+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", fmt.Errorf("ingest key: %w", err)
	}
	return key, nil
}

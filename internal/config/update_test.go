package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/selfship-ai/selfship/internal/config"
)

func TestUpdateDefaultsToAutoDaily(t *testing.T) {
	cfg := config.Default()
	if cfg.UpdateMode != config.UpdateAuto || cfg.UpdateInterval != config.UpdateDaily || cfg.UpdateEvery() != 24*time.Hour {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestUpdateReadsModeAndInterval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	os.WriteFile(path, []byte("update:\n  mode: off\n  interval: 1h\n"), 0o644)
	doc, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := doc.Config()
	if cfg.UpdateMode != config.UpdateOff || cfg.UpdateEvery() != time.Hour {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestUpdateUnknownValuesFallBackAndFailValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	os.WriteFile(path, []byte("update:\n  mode: sometimes\n  interval: 6h\n"), 0o644)
	doc, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := doc.Config()
	if cfg.UpdateMode != config.UpdateAuto || cfg.UpdateEvery() != 24*time.Hour {
		t.Fatalf("cfg = %+v", cfg)
	}
	if err := doc.Validate(); err == nil || !strings.Contains(err.Error(), "update mode") {
		t.Fatalf("Validate = %v", err)
	}
	doc.UpdateMode = config.UpdateOff
	if err := doc.Validate(); err == nil || !strings.Contains(err.Error(), "update interval") {
		t.Fatalf("Validate = %v", err)
	}
}

func TestUpdateSaveWritesSection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	doc := config.DefaultDocument()
	doc.UpdateMode = config.UpdateOff
	doc.UpdateInterval = config.UpdateHourly
	if err := config.SaveDocument(path, doc, nil); err != nil {
		t.Fatal(err)
	}
	again, err := config.LoadDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	if again.UpdateMode != config.UpdateOff || again.UpdateInterval != config.UpdateHourly {
		t.Fatalf("doc = %+v", again)
	}
}

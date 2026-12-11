package webserver

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/skills"
	"github.com/selfship-ai/selfship/pkg/storage"
)

func postSettings(t *testing.T, h http.Handler, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/settings", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:9"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func withEndpoint(extra url.Values) url.Values {
	form := url.Values{"mode": {"openai"}, "base_url": {"https://example.test/v1"}, "openai_model": {"demo"}, "api_key": {"sk-endpoint"}}
	for k, v := range extra {
		form[k] = v
	}
	return form
}

func TestSettingsSavesStepLabels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(skills.DirectionClassifierEnv, "")
	t.Setenv(skills.TypesafeKeyEnv, "")
	var checked []string
	prev := checkTypesafeKey
	checkTypesafeKey = func(_ context.Context, key string) error {
		checked = append(checked, key)
		if key == "ts-bad" {
			return errString("TypeSafe rejected this API key.")
		}
		return nil
	}
	t.Cleanup(func() { checkTypesafeKey = prev })
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	if rec := postSettings(t, h, withEndpoint(url.Values{"labels_classifier": {"llm"}})); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "Add a TypeSafe API key") {
		t.Fatalf("jev without a key: status %d", rec.Code)
	}
	if rec := postSettings(t, h, withEndpoint(url.Values{"labels_classifier": {"llm"}, "typesafe_key": {"ts-bad"}})); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "TypeSafe rejected") {
		t.Fatalf("rejected key: status %d", rec.Code)
	}
	if _, err := os.Stat(evaluation.TypesafeKeyFile()); !os.IsNotExist(err) {
		t.Fatal("a rejected key was written")
	}
	if skills.Labeller(evaluation.StepLabeller()) != nil {
		t.Fatal("jev on before a key was saved")
	}

	if rec := postSettings(t, h, withEndpoint(url.Values{"labels_classifier": {"llm"}, "typesafe_key": {" ts-good \n"}})); rec.Code != http.StatusSeeOther {
		t.Fatalf("save status %d: %s", rec.Code, rec.Body.String())
	}
	info, err := os.Stat(evaluation.TypesafeKeyFile())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v err %v, want mode 0600", info, err)
	}
	cfg, _ := os.ReadFile(evaluation.ConfigPath())
	if strings.Contains(string(cfg), "ts-good") || !strings.Contains(string(cfg), "classifier: llm") {
		t.Fatalf("config.yml = %s", cfg)
	}
	jev, ok := evaluation.StepLabeller().(skills.JevLabeller)
	if !ok || jev.Client.APIKey != "ts-good" {
		t.Fatalf("daemon labeller = %#v, want Jev with the saved key", evaluation.StepLabeller())
	}

	// A later save that leaves the key blank keeps it; word lists turn Jev off.
	if rec := postSettings(t, h, withEndpoint(url.Values{"labels_classifier": {"llm"}, "typesafe_key": {""}})); rec.Code != http.StatusSeeOther {
		t.Fatalf("blank key save status %d", rec.Code)
	}
	if evaluation.StepLabeller() == nil {
		t.Fatal("blank key dropped the saved key")
	}
	if rec := postSettings(t, h, withEndpoint(url.Values{"labels_classifier": {"words"}})); rec.Code != http.StatusSeeOther {
		t.Fatalf("words save status %d", rec.Code)
	}
	if evaluation.StepLabeller() != nil {
		t.Fatal("word lists left Jev on")
	}
	if len(checked) != 2 {
		t.Fatalf("checked keys %v, want only the two posted", checked)
	}

	page := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.RemoteAddr = "127.0.0.1:9"
	h.ServeHTTP(page, req)
	body := page.Body.String()
	if !strings.Contains(body, "Step labels") || !strings.Contains(body, "Using word lists.") || !strings.Contains(body, "Saved · leave blank to keep") || strings.Contains(body, "ts-good") {
		t.Fatal("settings page does not show step labels correctly")
	}
}

func TestSettingsSavesOpenRouterStepLabels(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(skills.DirectionClassifierEnv, "")
	t.Setenv(skills.DirectionProviderEnv, "")
	t.Setenv(skills.TypesafeKeyEnv, "")
	t.Setenv(skills.OpenRouterKeyEnv, "")
	prev := checkLabelKey
	checkLabelKey = func(_ context.Context, providerID, key, model string) error {
		if providerID != "openrouter" || model != "typesafe/jev-1.14" {
			t.Errorf("unexpected checkLabelKey(%q, %q, %q)", providerID, key, model)
		}
		if key == "or-bad" {
			return errString("OpenRouter rejected this API key.")
		}
		return nil
	}
	t.Cleanup(func() { checkLabelKey = prev })
	store, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := New("127.0.0.1:0", store, nil, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	if rec := postSettings(t, h, withEndpoint(url.Values{
		"labels_classifier": {"llm"},
		"labels_provider":   {"openrouter"},
		"labels_model":      {"typesafe/jev-1.14"},
		"labels_key":        {"or-bad"},
	})); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "OpenRouter rejected") {
		t.Fatalf("bad openrouter key: status %d", rec.Code)
	}
	if rec := postSettings(t, h, withEndpoint(url.Values{
		"labels_classifier": {"llm"},
		"labels_provider":   {"openrouter"},
		"labels_model":      {"typesafe/jev-1.14"},
		"labels_key":        {"sk-or-good"},
	})); rec.Code != http.StatusSeeOther {
		t.Fatalf("good openrouter key: status %d: %s", rec.Code, rec.Body.String())
	}
	info, err := os.Stat(evaluation.OpenRouterKeyFile())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("openrouter key file %v err %v, want 0600", info, err)
	}
	cfg, _ := os.ReadFile(evaluation.ConfigPath())
	if strings.Contains(string(cfg), "sk-or-good") || !strings.Contains(string(cfg), "provider: openrouter") || !strings.Contains(string(cfg), "model: typesafe/jev-1.14") {
		t.Fatalf("config.yml = %s", cfg)
	}
	if evaluation.StepLabeller() == nil {
		t.Fatal("expected StepLabeller for openrouter")
	}

	page := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings", nil)
	req.RemoteAddr = "127.0.0.1:9"
	h.ServeHTTP(page, req)
	body := page.Body.String()
	if !strings.Contains(body, "OpenRouter") || !strings.Contains(body, "typesafe/jev-1.14") || !strings.Contains(body, "Using Jev via OpenRouter") {
		t.Fatalf("settings page missing OpenRouter UI state")
	}
}

package webserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/inference"
)

// checkTypesafeKey asks TypeSafe's Jev one small question so a rejected key is
// caught on save, not on the next pass. Kept as a package var for tests.
var checkTypesafeKey = func(ctx context.Context, key string) error {
	return checkDecisionKey(ctx, inference.ProviderTypesafe, key, "")
}

// checkLabelKey verifies an API key against the chosen decision provider.
// Any non-auth failure is not the key's fault, so the key is kept. Tests may replace it.
var checkLabelKey = func(ctx context.Context, providerID, key, model string) error {
	if providerID == inference.ProviderTypesafe {
		return checkTypesafeKey(ctx, key)
	}
	return checkDecisionKey(ctx, providerID, key, model)
}

func checkDecisionKey(ctx context.Context, providerID, key, model string) error {
	p, ok := inference.LookupDecisionProvider(providerID)
	if !ok {
		return errString("Choose a supported step label provider.")
	}
	client, err := inference.NewChoiceClient(p.ID(), key, model)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err = client.Choice(ctx, "[Person (last message, the one to label)]\nthanks, that works",
		"Is the person happy?", map[string]string{"yes": "They are happy.", "no": "They are not."})
	if err != nil && (strings.Contains(err.Error(), "status 401") || strings.Contains(err.Error(), "status 403")) {
		return errString(fmt.Sprintf("%s rejected this API key.", p.Name()))
	}
	return nil
}

type settingsLabelProvider struct {
	ID         string                    `json:"id"`
	Name       string                    `json:"name"`
	Models     []inference.DecisionModel `json:"models"`
	EnvKey     string                    `json:"envKey"`
	KeyFile    string                    `json:"keyFile"`
	KeySaved   bool                      `json:"keySaved"`
	KeyFromEnv bool                      `json:"keyFromEnv"`
}

func labelProvidersView(c evaluation.LabelChoice) ([]settingsLabelProvider, string) {
	ps := inference.DecisionProviders()
	out := make([]settingsLabelProvider, 0, len(ps))
	for _, p := range ps {
		out = append(out, settingsLabelProvider{
			ID:         p.ID(),
			Name:       p.Name(),
			Models:     p.Models(),
			EnvKey:     p.EnvKey(),
			KeyFile:    evaluation.LabelKeyFileDisplay(p.ID()),
			KeySaved:   c.SavedKeys[p.ID()],
			KeyFromEnv: c.EnvKeys[p.ID()],
		})
	}
	b, _ := json.Marshal(out)
	return out, string(b)
}

// labelsForm is the step label part of the settings form.
type labelsForm struct {
	present    bool
	classifier string
	provider   string
	model      string
	key        string
}

func labelsFromForm(r *http.Request) (labelsForm, error) {
	v, ok := formValue(r, "labels_classifier")
	if !ok {
		return labelsForm{}, nil
	}
	current, _ := evaluation.CurrentLabels(evaluation.ConfigPath())
	providerID := strings.TrimSpace(r.PostFormValue("labels_provider"))
	if providerID == "" {
		providerID = current.Provider
	}
	p, ok := inference.LookupDecisionProvider(providerID)
	if !ok {
		return labelsForm{}, errString("Choose a supported provider for step labels.")
	}
	model := strings.TrimSpace(r.PostFormValue("labels_model"))
	if model == "" {
		model = p.DefaultModel()
	} else if !p.SupportsModel(model) {
		return labelsForm{}, errString(fmt.Sprintf("%s does not support model %q.", p.Name(), model))
	}
	key := strings.TrimSpace(r.PostFormValue("labels_key"))
	if key == "" {
		key = strings.TrimSpace(r.PostFormValue("typesafe_key"))
	}
	f := labelsForm{
		present:    true,
		classifier: strings.TrimSpace(v),
		provider:   p.ID(),
		model:      model,
		key:        key,
	}
	if f.classifier != evaluation.ClassifierWords && f.classifier != evaluation.ClassifierLLM {
		return f, errString("Choose word lists or Jev for step labels.")
	}
	if f.key != "" {
		if err := checkLabelKey(r.Context(), f.provider, f.key, f.model); err != nil {
			return f, err
		}
	}
	if f.classifier == evaluation.ClassifierLLM && f.key == "" {
		if !current.SavedKeys[f.provider] && !current.EnvKeys[f.provider] {
			return f, errString(fmt.Sprintf("Add a %s API key to label steps with Jev.", p.Name()))
		}
	}
	return f, nil
}

// save writes the key file first, so config.yml never names Jev without a key.
func (f labelsForm) save() error {
	if !f.present {
		return nil
	}
	if f.key != "" {
		if err := evaluation.WriteLabelKey(f.provider, f.key); err != nil {
			return err
		}
	}
	return evaluation.SaveLabels(evaluation.ConfigPath(), evaluation.LabelSettings{
		Classifier: f.classifier,
		Provider:   f.provider,
		Model:      f.model,
	})
}

func labelProviderName(providerID string) string {
	if p, ok := inference.LookupDecisionProvider(providerID); ok {
		return p.Name()
	}
	return "TypeSafe"
}

func labelKeyFile(providerID string) string {
	return evaluation.LabelKeyFileDisplay(providerID)
}

func labelsStatus(c evaluation.LabelChoice) string {
	name := labelProviderName(c.Provider)
	switch {
	case c.Jev() && (c.FromEnv || c.ProviderFromEnv):
		return fmt.Sprintf("Using Jev via %s (%s), overridden by environment.", name, c.Model)
	case c.Jev():
		return fmt.Sprintf("Using Jev via %s (%s).", name, c.Model)
	case c.Classifier == evaluation.ClassifierLLM:
		return fmt.Sprintf("Jev via %s is chosen, but no API key is saved, so word lists are used.", name)
	case c.FromEnv:
		return "Using word lists. DIRECTION_CLASSIFIER in the daemon's environment overrides the choice below."
	default:
		return "Using word lists."
	}
}

func labelKeyPlaceholder(page settingsPage) string {
	p, _ := inference.LookupDecisionProvider(page.Labels.Provider)
	envName := "TYPESAFE_API_KEY"
	if p != nil {
		envName = p.EnvKey()
	}
	switch {
	case page.Labels.KeyFromEnv:
		return "Set by " + envName
	case page.Labels.KeySaved:
		return "Saved · leave blank to keep"
	default:
		return "Needed for Jev"
	}
}

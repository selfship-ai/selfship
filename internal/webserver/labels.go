package webserver

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/selfship-ai/selfship/internal/evaluation"
	"github.com/selfship-ai/selfship/pkg/inference"
)

// checkTypesafeKey asks Jev one small question so a key TypeSafe rejects is
// caught on save, not on the next pass. Any other failure is not the key's
// fault, so the key is kept. Tests replace it.
var checkTypesafeKey = func(ctx context.Context, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := inference.Jev{APIKey: key, Retries: 1}.Choice(ctx, "[Person (last message, the one to label)]\nthanks, that works",
		"Is the person happy?", map[string]string{"yes": "They are happy.", "no": "They are not."})
	if err != nil && (strings.Contains(err.Error(), "status 401") || strings.Contains(err.Error(), "status 403")) {
		return errString("TypeSafe rejected this API key.")
	}
	return nil
}

// labelsForm is the step label part of the settings form.
type labelsForm struct {
	present    bool
	classifier string
	key        string
}

func labelsFromForm(r *http.Request) (labelsForm, error) {
	v, ok := formValue(r, "labels_classifier")
	if !ok {
		return labelsForm{}, nil
	}
	f := labelsForm{present: true, classifier: strings.TrimSpace(v), key: strings.TrimSpace(r.PostFormValue("typesafe_key"))}
	if f.classifier != evaluation.ClassifierWords && f.classifier != evaluation.ClassifierLLM {
		return f, errString("Choose word lists or TypeSafe Jev for step labels.")
	}
	if f.key != "" {
		if err := checkTypesafeKey(r.Context(), f.key); err != nil {
			return f, err
		}
	}
	if f.classifier == evaluation.ClassifierLLM && f.key == "" {
		c, _ := evaluation.CurrentLabels(evaluation.ConfigPath())
		if !c.KeySaved && !c.KeyFromEnv {
			return f, errString("Add a TypeSafe API key to label steps with Jev.")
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
		if err := evaluation.WriteTypesafeKey(f.key); err != nil {
			return err
		}
	}
	return evaluation.SaveLabels(evaluation.ConfigPath(), evaluation.LabelSettings{Classifier: f.classifier})
}

func labelsStatus(c evaluation.LabelChoice) string {
	switch {
	case c.Jev() && c.FromEnv:
		return "Using TypeSafe Jev, set by DIRECTION_CLASSIFIER in the daemon's environment."
	case c.Jev():
		return "Using TypeSafe Jev."
	case c.Classifier == evaluation.ClassifierLLM:
		return "TypeSafe Jev is chosen, but no API key is saved, so word lists are used."
	case c.FromEnv:
		return "Using word lists. DIRECTION_CLASSIFIER in the daemon's environment overrides the choice below."
	default:
		return "Using word lists."
	}
}

func typesafeKeyPlaceholder(page settingsPage) string {
	switch {
	case page.Labels.KeyFromEnv:
		return "Set by TYPESAFE_API_KEY"
	case page.Labels.KeySaved:
		return "Saved · leave blank to keep"
	default:
		return "Needed for Jev"
	}
}

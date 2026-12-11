package evaluation

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"
	"github.com/selfship-ai/selfship/pkg/inference"
	"github.com/selfship-ai/selfship/pkg/skills"

	"gopkg.in/yaml.v3"
)

// Step label classifiers config.yml accepts under labels.classifier.
const (
	ClassifierWords = "words"
	ClassifierLLM   = "llm"

	typesafeKeyFileName   = "typesafe_key"
	openRouterKeyFileName = "openrouter_key"
)

// LabelSettings is the labels: section of config.yml. Provider API keys are
// stored in their own mode-0600 files, never here.
type LabelSettings struct {
	Classifier string `yaml:"classifier,omitempty"`
	Provider   string `yaml:"provider,omitempty"`
	Model      string `yaml:"model,omitempty"`
}

// LabelChoice is what a discovery pass will use, and why.
type LabelChoice struct {
	// Classifier is words or llm, after environment overrides.
	Classifier string
	// Provider is the active decision provider ID (e.g. typesafe, openrouter).
	Provider string
	// Model is the resolved model ID for Provider.
	Model string
	// FromEnv is set when DIRECTION_CLASSIFIER decided the classifier.
	FromEnv bool
	// ProviderFromEnv is set when DIRECTION_PROVIDER decided the provider.
	ProviderFromEnv bool
	// KeyFromEnv is set when the active provider's env var supplies the key.
	KeyFromEnv bool
	// KeySaved reports a non-empty key file for the active provider.
	KeySaved bool
	// SavedKeys reports which providers have a saved key file.
	SavedKeys map[string]bool
	// EnvKeys reports which providers have a key set in the environment.
	EnvKeys map[string]bool
	key     string
}

// Jev reports whether passes label steps with Jev.
func (c LabelChoice) Jev() bool { return c.Classifier == ClassifierLLM && c.key != "" }

// LabelKeyFile returns the key file path for a decision provider.
func LabelKeyFile(providerID string) string {
	home, _ := os.UserHomeDir()
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case inference.ProviderOpenRouter:
		return apphome.In(home, openRouterKeyFileName)
	case "", inference.ProviderTypesafe:
		return apphome.In(home, typesafeKeyFileName)
	default:
		return apphome.In(home, strings.ToLower(strings.TrimSpace(providerID))+"_key")
	}
}

// LabelKeyFileDisplay returns the ~/.selfship/... display path for a provider key file.
func LabelKeyFileDisplay(providerID string) string {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case inference.ProviderOpenRouter:
		return "~/.selfship/sship-oss/" + openRouterKeyFileName
	case "", inference.ProviderTypesafe:
		return "~/.selfship/sship-oss/" + typesafeKeyFileName
	default:
		return "~/.selfship/sship-oss/" + strings.ToLower(strings.TrimSpace(providerID)) + "_key"
	}
}

// TypesafeKeyFile is ~/.selfship/sship-oss/typesafe_key.
func TypesafeKeyFile() string {
	return LabelKeyFile(inference.ProviderTypesafe)
}

// OpenRouterKeyFile is ~/.selfship/sship-oss/openrouter_key.
func OpenRouterKeyFile() string {
	return LabelKeyFile(inference.ProviderOpenRouter)
}

// LoadLabels reads the labels section. A missing file or section is words.
func LoadLabels(path string) (LabelSettings, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return LabelSettings{}, nil
		}
		return LabelSettings{}, err
	}
	var doc struct {
		Labels LabelSettings `yaml:"labels"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return LabelSettings{}, err
	}
	return doc.Labels, nil
}

// SaveLabels merges the labels section into path and leaves every other key alone.
func SaveLabels(path string, s LabelSettings) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var root yaml.Node
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(bytesTrim(b)) > 0 {
		if err := yaml.Unmarshal(b, &root); err != nil {
			return err
		}
	}
	val := yaml.Node{}
	if err := val.Encode(s); err != nil {
		return err
	}
	setMap(mappingDoc(&root), "labels", &val)
	out, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	return writeFile(path, out, 0o644)
}

// WriteLabelKey stores a decision provider API key, readable only by the user.
func WriteLabelKey(providerID, key string) error {
	path := LabelKeyFile(providerID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFile(path, []byte(strings.TrimSpace(key)+"\n"), 0o600)
}

// WriteTypesafeKey stores the TypeSafe key, readable only by the user.
func WriteTypesafeKey(key string) error {
	return WriteLabelKey(inference.ProviderTypesafe, key)
}

// WriteOpenRouterKey stores the OpenRouter key, readable only by the user.
func WriteOpenRouterKey(key string) error {
	return WriteLabelKey(inference.ProviderOpenRouter, key)
}

// CurrentLabels reads config.yml, the key files and the environment. The
// environment wins: DIRECTION_CLASSIFIER picks the classifier,
// DIRECTION_PROVIDER picks the provider, and the provider's env var
// (TYPESAFE_API_KEY or OPENROUTER_API_KEY) supplies the key.
func CurrentLabels(configPath string) (LabelChoice, error) {
	s, err := LoadLabels(configPath)
	c := LabelChoice{
		Classifier: ClassifierWords,
		Provider:   inference.ProviderTypesafe,
		SavedKeys:  map[string]bool{},
		EnvKeys:    map[string]bool{},
	}
	if strings.EqualFold(strings.TrimSpace(s.Classifier), ClassifierLLM) {
		c.Classifier = ClassifierLLM
	}
	if p, ok := inference.LookupDecisionProvider(s.Provider); ok {
		c.Provider = p.ID()
	}
	if v := strings.TrimSpace(os.Getenv(skills.DirectionClassifierEnv)); v != "" {
		c.FromEnv = true
		c.Classifier = ClassifierWords
		if strings.EqualFold(v, ClassifierLLM) {
			c.Classifier = ClassifierLLM
		}
	}
	if v := strings.TrimSpace(os.Getenv(skills.DirectionProviderEnv)); v != "" {
		if p, ok := inference.LookupDecisionProvider(v); ok {
			c.Provider = p.ID()
			c.ProviderFromEnv = true
		}
	}

	var firstKeyErr error
	for _, p := range inference.DecisionProviders() {
		saved, keyErr := ReadAPIKey(LabelKeyFile(p.ID()))
		if keyErr != nil && firstKeyErr == nil {
			firstKeyErr = keyErr
		}
		if keyErr == nil && saved != "" {
			c.SavedKeys[p.ID()] = true
		}
		if strings.TrimSpace(os.Getenv(p.EnvKey())) != "" {
			c.EnvKeys[p.ID()] = true
		}
	}

	p, _ := inference.LookupDecisionProvider(c.Provider)
	if p == nil {
		p = inference.NewTypesafeProvider()
		c.Provider = p.ID()
	}
	c.Model = p.DefaultModel()
	if s.Model != "" && p.SupportsModel(s.Model) {
		c.Model = s.Model
	}

	saved, keyErr := ReadAPIKey(LabelKeyFile(p.ID()))
	c.KeySaved = keyErr == nil && saved != ""
	c.key = saved
	if v := strings.TrimSpace(os.Getenv(p.EnvKey())); v != "" {
		c.KeyFromEnv = true
		c.key = v
	}
	if err == nil {
		err = keyErr
	}
	return c, err
}

// DecisionClient returns a configured ChoiceClient for the current labels
// provider and key (even when classifier is "words", as long as a key is
// available for the selected provider).
func DecisionClient(configPath string) (inference.ChoiceClient, LabelChoice, error) {
	c, err := CurrentLabels(configPath)
	if err != nil {
		return nil, c, err
	}
	if c.key == "" {
		p, _ := inference.LookupDecisionProvider(c.Provider)
		name := c.Provider
		if p != nil {
			name = p.Name()
		}
		return nil, c, fmt.Errorf("no API key configured for %s (%s)", name, LabelKeyFileDisplay(c.Provider))
	}
	client, err := inference.NewChoiceClient(c.Provider, c.key, c.Model)
	return client, c, err
}

// StepLabeller is the labeller a daemon pass uses: Jev when the settings or
// the environment turn it on and a key is available, otherwise nil (the word
// lists). It is read again on every pass.
func StepLabeller() skills.Labeller {
	c, _ := CurrentLabels(ConfigPath())
	if !c.Jev() {
		return nil
	}
	client, err := inference.NewChoiceClient(c.Provider, c.key, c.Model)
	if err != nil {
		return nil
	}
	l := skills.JevLabeller{Provider: client}
	if c.Provider == inference.ProviderTypesafe {
		l.Client = inference.Jev{APIKey: c.key, Model: c.Model}
	}
	return l
}

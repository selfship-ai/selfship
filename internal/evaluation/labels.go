package evaluation

import (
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

	typesafeKeyFileName = "typesafe_key"
)

// LabelSettings is the labels: section of config.yml. The TypeSafe key is
// stored in its own file, never here.
type LabelSettings struct {
	Classifier string `yaml:"classifier,omitempty"`
}

// LabelChoice is what a discovery pass will use, and why.
type LabelChoice struct {
	// Classifier is words or llm, after environment overrides.
	Classifier string
	// FromEnv is set when DIRECTION_CLASSIFIER decided the classifier.
	FromEnv bool
	// KeyFromEnv is set when TYPESAFE_API_KEY supplies the key.
	KeyFromEnv bool
	// KeySaved reports a non-empty key file.
	KeySaved bool
	key      string
}

// Jev reports whether passes label steps with Jev.
func (c LabelChoice) Jev() bool { return c.Classifier == ClassifierLLM && c.key != "" }

// TypesafeKeyFile is ~/.selfship/sship-oss/typesafe_key.
func TypesafeKeyFile() string {
	home, _ := os.UserHomeDir()
	return apphome.In(home, typesafeKeyFileName)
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

// WriteTypesafeKey stores the TypeSafe key, readable only by the user.
func WriteTypesafeKey(key string) error {
	path := TypesafeKeyFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFile(path, []byte(strings.TrimSpace(key)+"\n"), 0o600)
}

// CurrentLabels reads config.yml, the key file and the environment. The
// environment wins: DIRECTION_CLASSIFIER picks the classifier and
// TYPESAFE_API_KEY the key, as they do for the hosted service.
func CurrentLabels(configPath string) (LabelChoice, error) {
	s, err := LoadLabels(configPath)
	c := LabelChoice{Classifier: ClassifierWords}
	if strings.EqualFold(strings.TrimSpace(s.Classifier), ClassifierLLM) {
		c.Classifier = ClassifierLLM
	}
	if v := strings.TrimSpace(os.Getenv(skills.DirectionClassifierEnv)); v != "" {
		c.FromEnv = true
		c.Classifier = ClassifierWords
		if strings.EqualFold(v, ClassifierLLM) {
			c.Classifier = ClassifierLLM
		}
	}
	saved, keyErr := ReadAPIKey(TypesafeKeyFile())
	c.KeySaved = keyErr == nil && saved != ""
	c.key = saved
	if v := strings.TrimSpace(os.Getenv(skills.TypesafeKeyEnv)); v != "" {
		c.KeyFromEnv = true
		c.key = v
	}
	if err == nil {
		err = keyErr
	}
	return c, err
}

// StepLabeller is the labeller a daemon pass uses: Jev when the settings or
// the environment turn it on and a key is available, otherwise nil (the word
// lists). It is read again on every pass.
func StepLabeller() skills.Labeller {
	c, _ := CurrentLabels(ConfigPath())
	if !c.Jev() {
		return nil
	}
	return skills.JevLabeller{Client: inference.Jev{APIKey: c.key}}
}

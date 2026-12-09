package evaluation

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/selfship-ai/selfship/internal/apphome"

	"gopkg.in/yaml.v3"
)

const (
	ModeTool   = "tool"
	ModeOpenAI = "openai"

	keyFileName = "evaluation_api_key"
)

// Settings is the evaluation model choice stored in ~/.selfship/sship-oss/config.yml.
// The API key itself is never written into that file.
type Settings struct {
	Mode    string       `yaml:"mode"`
	Tool    string       `yaml:"tool,omitempty"`
	Model   string       `yaml:"model,omitempty"`
	Command string       `yaml:"command,omitempty"`
	Args    string       `yaml:"args,omitempty"`
	OpenAI  OpenAIConfig `yaml:"openai,omitempty"`
}

// OpenAIConfig is a user-supplied OpenAI-compatible endpoint.
type OpenAIConfig struct {
	BaseURL    string `yaml:"base_url,omitempty"`
	Model      string `yaml:"model,omitempty"`
	APIKeyFile string `yaml:"api_key_file,omitempty"`
}

// Configured reports whether the user picked a mode.
func (s Settings) Configured() bool {
	return s.Mode == ModeTool || s.Mode == ModeOpenAI
}

// ConfigPath is ~/.selfship/sship-oss/config.yml.
func ConfigPath() string {
	home, _ := os.UserHomeDir()
	return apphome.In(home, "config.yml")
}

// DefaultKeyFile is ~/.selfship/sship-oss/evaluation_api_key.
func DefaultKeyFile() string {
	home, _ := os.UserHomeDir()
	return apphome.In(home, keyFileName)
}

// Load reads the evaluation section. A missing file or section is an empty setting.
func Load() (Settings, error) {
	return LoadFile(ConfigPath())
}

// LoadFile reads evaluation settings from a config file.
func LoadFile(path string) (Settings, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Settings{}, nil
		}
		return Settings{}, err
	}
	var doc struct {
		Evaluation Settings `yaml:"evaluation"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return Settings{}, err
	}
	return doc.Evaluation, nil
}

// Save merges evaluation settings into the config file and leaves every other key alone.
func Save(s Settings) error {
	return SaveFile(ConfigPath(), s)
}

// SaveFile merges evaluation settings into path.
func SaveFile(path string, s Settings) error {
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
	doc := mappingDoc(&root)
	val := yaml.Node{}
	if err := val.Encode(s); err != nil {
		return err
	}
	setMap(doc, "evaluation", &val)
	out, err := yaml.Marshal(&root)
	if err != nil {
		return err
	}
	return writeFile(path, out, 0o644)
}

// SwapAPIKey writes the endpoint key and returns a function that puts the previous file back.
func SwapAPIKey(key string) (path string, restore func(), err error) {
	path = DefaultKeyFile()
	prev, readErr := os.ReadFile(path)
	had := readErr == nil
	path, err = WriteAPIKey(key)
	if err != nil {
		return "", nil, err
	}
	restore = func() {
		if !had {
			_ = os.Remove(path)
			return
		}
		_ = writeFile(path, prev, 0o600)
	}
	return path, restore, nil
}

// WriteAPIKey stores the endpoint key outside config.yml.
func WriteAPIKey(key string) (string, error) {
	path := DefaultKeyFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := writeFile(path, []byte(strings.TrimSpace(key)+"\n"), 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// ReadAPIKey reads a key file. A missing file is an empty key.
func ReadAPIKey(path string) (string, error) {
	path = expandHome(path)
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// KeySaved reports whether the saved endpoint key file is non-empty.
func KeySaved(path string) bool {
	k, err := ReadAPIKey(path)
	return err == nil && k != ""
}

func mappingDoc(root *yaml.Node) *yaml.Node {
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 {
		root.Kind = yaml.DocumentNode
		root.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	doc := root.Content[0]
	if doc.Kind != yaml.MappingNode {
		*doc = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	return doc
}

func setMap(mapNode *yaml.Node, key string, val *yaml.Node) {
	for i := 0; i+1 < len(mapNode.Content); i += 2 {
		if mapNode.Content[i].Value == key {
			mapNode.Content[i+1] = val
			return
		}
	}
	mapNode.Content = append(mapNode.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key, Tag: "!!str"},
		val,
	)
}

func writeFile(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func expandHome(path string) string {
	if path == "" {
		return ""
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, _ := os.UserHomeDir()
		if path == "~" {
			return home
		}
		return filepath.Join(home, path[2:])
	}
	return path
}

func bytesTrim(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}
